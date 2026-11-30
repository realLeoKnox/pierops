package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari-agent/dnsresolver"
	"github.com/komari-monitor/komari-agent/monitoring"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
	"github.com/komari-monitor/komari-agent/terminal"
	"github.com/komari-monitor/komari-agent/utils"
	"github.com/komari-monitor/komari-agent/ws"
)

var (
	v2AckMu       sync.Mutex
	v2AckEventIDs []string
	v2SeenEvents  = make(map[string]time.Time)
)

const (
	v2SeenEventTTL   = 10 * time.Minute
	v2SeenEventLimit = 4096
)

func EstablishWebSocketConnection(onRestartRequired func()) {
	var conn *ws.SafeConn
	defer func() {
		if conn != nil {
			conn.Close()
		}
	}()
	var err error
	interval := math.Max(1, flags.Interval)

	// Connection recovery must not wait for the (possibly much longer) report
	// interval. Poll the connection frequently and gate reports separately.
	dataTicker := time.NewTicker(time.Second)
	defer dataTicker.Stop()
	var reportSchedule monitoringSchedule

	heartbeatTicker := time.NewTicker(30 * time.Second)
	defer heartbeatTicker.Stop()

	var readDone <-chan struct{}

	for {
		select {
		case <-dataTicker.C:
			if conn == nil {
				log.Println("Attempting to connect to WebSocket...")
				retry := 0
				for retry <= flags.MaxRetries {
					if retry > 0 {
						log.Println("Retrying websocket connection, attempt:", retry)
					}
					websocketEndpoint := buildWebSocketEndpoint()
					conn, err = connectWebSocket(websocketEndpoint)
					if err == nil {
						log.Println("WebSocket connected using v2 protocol")
						done := make(chan struct{})
						readDone = done
						go handleWebSocketMessages(conn, done, onRestartRequired)
						break
					} else {
						log.Println("Failed to connect to WebSocket:", err)
					}
					retry++
					time.Sleep(time.Duration(flags.ReconnectInterval) * time.Second)
				}

				if retry > flags.MaxRetries {
					log.Println("Max retries reached.")
					conn, err = runPostFallback(buildWebSocketEndpoint(), interval, onRestartRequired)
					if err != nil {
						log.Println("POST fallback stopped:", err)
						return
					}
					log.Println("WebSocket recovered from POST fallback")
					done := make(chan struct{})
					readDone = done
					go handleWebSocketMessages(conn, done, onRestartRequired)
				}
			}
			period, _ := monitoringPeriods()
			if conn == nil || !reportSchedule.due(time.Now(), period, true) {
				continue
			}

			data := v2.BuildReportPayload(localReport())
			err = conn.WriteMessage(websocket.TextMessage, data)
			if err != nil {
				log.Println("Failed to send WebSocket message:", err)
				conn.Close()
				conn = nil // Mark connection as dead
				readDone = nil
				continue
			}
		case <-heartbeatTicker.C:
			if conn != nil {
				err := conn.WriteMessage(websocket.PingMessage, nil)
				if err != nil {
					log.Println("Failed to send heartbeat:", err)
					conn.Close()
					conn = nil // Mark connection as dead
					readDone = nil
				}
			}
		case <-readDone:
			log.Println("WebSocket disconnected")
			if conn != nil {
				conn.Close()
				conn = nil
			}
			readDone = nil
		}
	}
}

func buildWebSocketEndpoint() string {
	websocketEndpoint := hubRPCURL()
	websocketEndpoint = "ws" + strings.TrimPrefix(websocketEndpoint, "http")
	if convertedEndpoint, err := utils.ConvertIDNToASCII(websocketEndpoint); err == nil {
		return convertedEndpoint
	} else {
		log.Printf("Warning: Failed to convert WebSocket IDN to ASCII: %v", err)
	}
	return websocketEndpoint
}

func runPostFallback(websocketEndpoint string, interval float64, onRestartRequired func()) (*ws.SafeConn, error) {
	log.Println("Entering v2 POST fallback mode")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runV2PullLoop(ctx, onRestartRequired)

	dynamicMonitoring := activeMonitoring.Load() != nil
	tickPeriod := time.Duration(interval * float64(time.Second))
	if dynamicMonitoring {
		tickPeriod = time.Second
	}
	reportTicker := time.NewTicker(tickPeriod)
	var schedule monitoringSchedule
	defer reportTicker.Stop()
	reconnectTicker := time.NewTicker(time.Duration(flags.ReconnectInterval) * time.Second)
	defer reconnectTicker.Stop()

	for {
		select {
		case now := <-reportTicker.C:
			period, _ := monitoringPeriods()
			if dynamicMonitoring && !schedule.due(now, period, false) {
				continue
			}
			reportID := fmt.Sprintf("report-%d", time.Now().UnixNano())
			ackIDs := snapshotV2AckEventIDs()
			resp, err := postV2Request(v2.BuildReportRequest(reportID, localReport(), ackIDs))
			if err != nil {
				log.Println("Failed to POST v2 report:", err)
				continue
			}
			clearV2AckEventIDs(ackIDs)
			processV2ResponseEvents(resp, onRestartRequired)
		case <-reconnectTicker.C:
			conn, err := connectWebSocket(websocketEndpoint)
			if err == nil {
				return conn, nil
			}
			log.Println("POST fallback WebSocket recovery failed:", err)
		}
	}
}

func runV2PullLoop(ctx context.Context, onRestartRequired func()) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		pullID := fmt.Sprintf("pull-%d", time.Now().UnixNano())
		ackIDs := snapshotV2AckEventIDs()
		capabilities := flags.Capabilities()
		payload := v2.NewRequest(pullID, v2.MethodAgentPull, map[string]interface{}{
			"capabilities":  capabilities,
			"ack_event_ids": ackIDs,
		})
		resp, err := postV2RequestContext(ctx, payload)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Println("Failed to POST v2 pull:", err)
			timer := time.NewTimer(time.Duration(flags.ReconnectInterval) * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		clearV2AckEventIDs(ackIDs)
		processV2ResponseEvents(resp, onRestartRequired)
	}
}

func postV2Request(payload []byte) (*v2.Response, error) {
	return postV2RequestContext(context.Background(), payload)
}

func postV2RequestContext(ctx context.Context, payload []byte) (*v2.Response, error) {
	endpoint := hubRPCURL()
	body := payload
	compressed := false
	if !flags.DisableCompression {
		if gz, err := gzipBytes(payload); err == nil {
			body = gz
			compressed = true
		}
	}
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if compressed {
		req.Header.Set("Content-Encoding", "gzip")
	}
	client := hubHTTPClient(35 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	bytesBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &httpStatusError{StatusCode: resp.StatusCode, Status: resp.Status, Body: string(bytesBody)}
	}
	rpcResp, err := parseV2Response(bytesBody)
	if err != nil {
		return nil, err
	}
	return rpcResp, nil
}

func processV2ResponseEvents(resp *v2.Response, onRestartRequired func()) {
	if resp == nil || resp.Result == nil {
		return
	}
	var result v2.EventResult
	if err := v2.BindResult(resp.Result, &result); err != nil {
		log.Println("Failed to bind v2 event result:", err)
		return
	}
	for _, event := range result.Events {
		if processV2Event(nil, event.Method, event.Params, event.ID, onRestartRequired) {
			addV2AckEventID(event.ID)
		}
	}
}

func snapshotV2AckEventIDs() []string {
	v2AckMu.Lock()
	defer v2AckMu.Unlock()
	return append([]string{}, v2AckEventIDs...)
}

func clearV2AckEventIDs(sent []string) {
	if len(sent) == 0 {
		return
	}
	sentSet := make(map[string]struct{}, len(sent))
	for _, id := range sent {
		sentSet[id] = struct{}{}
	}
	v2AckMu.Lock()
	defer v2AckMu.Unlock()
	remaining := v2AckEventIDs[:0]
	for _, id := range v2AckEventIDs {
		if _, ok := sentSet[id]; !ok {
			remaining = append(remaining, id)
		}
	}
	v2AckEventIDs = remaining
}

func addV2AckEventID(id string) {
	if id == "" {
		return
	}
	v2AckMu.Lock()
	defer v2AckMu.Unlock()
	v2AckEventIDs = append(v2AckEventIDs, id)
}

func markV2EventSeen(id string) bool {
	if id == "" {
		return true
	}
	v2AckMu.Lock()
	defer v2AckMu.Unlock()
	now := time.Now()
	for eventID, seenAt := range v2SeenEvents {
		if now.Sub(seenAt) > v2SeenEventTTL {
			delete(v2SeenEvents, eventID)
		}
	}
	if _, ok := v2SeenEvents[id]; ok {
		return false
	}
	if len(v2SeenEvents) >= v2SeenEventLimit {
		var oldestID string
		var oldest time.Time
		for eventID, seenAt := range v2SeenEvents {
			if oldestID == "" || seenAt.Before(oldest) {
				oldestID, oldest = eventID, seenAt
			}
		}
		if oldestID != "" {
			delete(v2SeenEvents, oldestID)
		}
	}
	v2SeenEvents[id] = now
	return true
}

func connectWebSocket(websocketEndpoint string) (*ws.SafeConn, error) {
	dialer := newWSDialer()

	conn, resp, err := dialer.Dial(websocketEndpoint, nil)
	if err != nil {
		if resp != nil && resp.StatusCode != 101 {
			return nil, &httpStatusError{StatusCode: resp.StatusCode, Status: resp.Status}
		}
		return nil, err
	}

	return ws.NewSafeConn(conn), nil
}

func handleWebSocketMessages(conn *ws.SafeConn, done chan<- struct{}, onRestartRequired func()) {
	defer close(done)
	for {
		_, message_raw, err := conn.ReadMessage()
		if err != nil {
			log.Println("WebSocket read error:", err)
			return
		}
		var message v2.Request
		err = json.Unmarshal(message_raw, &message)
		if err != nil {
			log.Println("Bad ws message:", err)
			continue
		}
		if message.JSONRPC != v2.Version {
			log.Printf("Bad v2 ws message version %q", message.JSONRPC)
			continue
		}
		processV2Event(conn, message.Method, message.Params, "", onRestartRequired)
	}
}

var (
	operationVerifier = v2.NewTicketVerifier(time.Now())
	hubPublicKeyMu    sync.RWMutex
	hubPublicKey      ed25519.PublicKey
)

// ConfigureHubPublicKey parses and pins the Hub Ed25519 public key used to
// verify operation tickets. Passing an empty string clears the pinned key.
func ConfigureHubPublicKey(encoded string) error {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		hubPublicKeyMu.Lock()
		hubPublicKey = nil
		hubPublicKeyMu.Unlock()
		return nil
	}
	pub, err := v2.ParsePublicKey(trimmed)
	if err != nil {
		return err
	}
	hubPublicKeyMu.Lock()
	hubPublicKey = pub
	hubPublicKeyMu.Unlock()
	return nil
}

func currentHubPublicKey() ed25519.PublicKey {
	hubPublicKeyMu.RLock()
	defer hubPublicKeyMu.RUnlock()
	if len(hubPublicKey) != ed25519.PublicKeySize {
		return nil
	}
	return hubPublicKey
}

func localReport() []byte {
	raw := monitoring.GenerateReport()
	var report map[string]json.RawMessage
	if json.Unmarshal(raw, &report) != nil {
		return raw
	}
	pub := currentHubPublicKey()
	policy, _ := json.Marshal(v2.ControlPolicy{
		Epoch:        operationVerifier.Epoch(),
		Version:      v2.ControlPolicyVersion,
		Node:         flags.NodeUUID,
		KeyID:        v2.PublicKeyID(pub),
		Capabilities: flags.Capabilities(),
	})
	report["control_policy"] = policy
	payload, err := json.Marshal(report)
	if err != nil {
		return raw
	}
	return payload
}

func processV2Event(conn *ws.SafeConn, method string, params interface{}, eventID string, onRestartRequired func()) bool {
	if !markV2EventSeen(eventID) {
		return true
	}
	if v2.IsControlledMethod(method) {
		if err := operationVerifier.Consume(flags.NodeUUID, currentHubPublicKey(), method, params, time.Now()); err != nil {
			if errors.Is(err, v2.ErrReplay) {
				return true
			}
			// Report a safe failure for correlated operations without running them.
			switch method {
			case v2.MethodAgentExec:
				var p v2.ExecParams
				if v2.BindParams(params, &p) == nil && p.TaskID != "" {
					go uploadTaskResult(p.TaskID, "Operation ticket rejected by local policy.", -1, time.Now())
				}
			case v2.MethodAgentFile:
				var p v2.FileOperation
				if v2.BindParams(params, &p) == nil && p.RequestID != "" {
					go postFileResult(v2.FileResult{UUID: flags.NodeUUID, RequestID: p.RequestID, Error: "Operation ticket rejected by local policy."})
				}
			case v2.MethodAgentDocker:
				var p v2.DockerOperation
				if v2.BindParams(params, &p) == nil && p.RequestID != "" {
					go postDockerResult(v2.DockerResult{UUID: flags.NodeUUID, RequestID: p.RequestID, Error: "Operation ticket rejected by local policy."})
				}
			case v2.MethodAgentFabric:
				var p v2.FabricOperation
				if v2.BindParams(params, &p) == nil && p.RequestID != "" {
					go postFabricResult(v2.FabricResult{UUID: flags.NodeUUID, RequestID: p.RequestID, Error: "Operation ticket rejected by local policy."})
				}
			}
			log.Print("controlled operation rejected: invalid or expired ticket")
			return true
		}
	}
	switch method {
	case v2.MethodAgentExec:
		var p struct {
			TaskID  string `json:"task_id"`
			Command string `json:"command"`
		}
		if err := v2.BindParams(params, &p); err == nil {
			go NewTask(p.TaskID, p.Command)
			return true
		} else {
			log.Printf("bad v2 exec params: %v", err)
		}
	case v2.MethodAgentPing:
		var p struct {
			TaskID uint   `json:"ping_task_id"`
			Type   string `json:"ping_type"`
			Target string `json:"ping_target"`
		}
		if err := v2.BindParams(params, &p); err == nil {
			go NewPingTask(conn, p.TaskID, p.Type, p.Target)
			return true
		} else {
			log.Printf("bad v2 ping params: %v", err)
		}
	case v2.MethodAgentTerminal:
		var p struct {
			RequestID string `json:"request_id"`
		}
		if err := v2.BindParams(params, &p); err == nil {
			go establishTerminalConnection(flags.Token, p.RequestID, flags.Endpoint)
			return true
		} else {
			log.Printf("bad v2 terminal params: %v", err)
		}
	case v2.MethodAgentMessage, v2.MethodAgentEvent:
		log.Printf("received v2 %s: %+v", method, params)
		return true
	case v2.MethodAgentFile:
		var operation v2.FileOperation
		if err := v2.BindParams(params, &operation); err == nil {
			go handleFileOperation(operation)
			return true
		} else {
			log.Printf("bad v2 file params: %v", err)
		}
	case v2.MethodAgentDocker:
		var operation v2.DockerOperation
		if err := v2.BindParams(params, &operation); err == nil {
			go HandleDockerOperation(operation)
			return true
		} else {
			log.Printf("bad v2 docker params: %v", err)
		}
	case v2.MethodAgentFabric:
		var operation v2.FabricOperation
		if err := v2.BindParams(params, &operation); err == nil {
			go HandleFabricOperation(operation)
			return true
		} else {
			log.Printf("bad v2 fabric params: %v", err)
		}
	case v2.MethodAgentStartupConfig:
		var p v2.StartupConfigParams
		if err := v2.BindParams(params, &p); err == nil && p.RequestID != "" {
			go handleStartupConfig(p)
			return true
		}
		log.Print("bad v2 startup configuration params")
	case v2.MethodAgentSwitchVersion:
		var p v2.SwitchVersionParams
		if err := v2.BindParams(params, &p); err != nil {
			log.Printf("bad v2 switch version params: %v", err)
		} else {
			go switchAgentVersion(p.Version, onRestartRequired)
			return true
		}
	default:
		log.Printf("unknown v2 event method %s", method)
	}
	return false
}

// connectWebSocket attempts to establish a WebSocket connection and upload basic info

// establishTerminalConnection 建立终端连接并使用terminal包处理终端操作
func establishTerminalConnection(token, id, endpoint string) {
	if !flags.Allows("terminal.open") {
		log.Print("terminal disabled by local policy")
		return
	}
	if flags.AuthMode == "mtls" {
		endpoint = strings.TrimSuffix(flags.Endpoint, "/") + "/api/clients/terminal?id=" + url.QueryEscape(id)
	} else {
		endpoint = strings.TrimSuffix(endpoint, "/") + "/api/clients/terminal?token=" + token + "&id=" + id
	}
	endpoint = "ws" + strings.TrimPrefix(endpoint, "http")

	// 转换中文域名为 ASCII 兼容编码
	if convertedEndpoint, err := utils.ConvertIDNToASCII(endpoint); err == nil {
		endpoint = convertedEndpoint
	} else {
		log.Printf("Warning: Failed to convert Terminal WebSocket IDN to ASCII: %v", err)
	}

	// 使用与主 WS 相同的拨号策略
	dialer := newWSDialer()

	conn, _, err := dialer.Dial(endpoint, nil)
	if err != nil {
		log.Println("Failed to establish terminal connection:", err)
		return
	}

	// 启动终端
	terminal.StartTerminal(conn, id)
	if conn != nil {
		conn.Close()
	}
}

// newWSDialer 构造统一的 WebSocket 拨号器（自定义解析、IPv4/IPv6 动态排序、可选 TLS 忽略）
func newWSDialer() *websocket.Dialer {
	if flags.AuthMode == "mtls" {
		return mtlsWSDialer()
	}
	d := &websocket.Dialer{
		HandshakeTimeout:  15 * time.Second,
		NetDialContext:    dnsresolver.GetDialContextWithPreference(15*time.Second, flags.PreferIPVersion),
		Proxy:             http.ProxyFromEnvironment,
		EnableCompression: !flags.DisableCompression,
	}
	if flags.IgnoreUnsafeCert {
		d.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return d
}

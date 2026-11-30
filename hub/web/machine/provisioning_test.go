package machine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/models"
	identity "github.com/komari-monitor/komari/internal/machine"
	store "github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/api"
	provisionweb "github.com/komari-monitor/komari/web/provisioning"
	management "github.com/komari-monitor/komari/web/router"
	"github.com/pquerna/otp/totp"
)

func (f *tlsFixture) configurationAdminAndPull(t *testing.T) {
	gin.SetMode(gin.TestMode)
	node := f.node(t, true)
	other := f.node(t, true)
	pending := f.node(t, false)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := store.NewSigner(key)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.NewStore(f.db, signer, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := provisionweb.NewHandler(s, f.s)
	r := gin.New()
	r.Use(api.IdentityMiddleware())
	management.RegisterWithProvisioning(r, h)
	for _, role := range []string{"owner", "viewer"} {
		user := "config-" + role
		if err = f.db.Create(&models.User{UUID: user, Username: user, Passwd: "test-unused", AccessRole: role}).Error; err != nil {
			t.Fatal(err)
		}
		if err = f.db.Create(&models.Session{UUID: user, Session: "session-" + user, Expires: time.Now().Add(time.Hour)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: node.result.NodeUUID, Revision: 1, IssuedAt: now.Add(-time.Second).Unix(), ExpiresAt: now.Add(time.Hour).Unix(), Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}, RequestedCapabilities: []string{"file.read"}}
	body, _ := json.Marshal(map[string]any{"confirm_uuid": p.NodeUUID, "proposal": p})
	path := "/api/admin/config/nodes/" + p.NodeUUID + "/publish"
	request := func(role, method, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "request-http-first")
		if role != "" {
			req.AddCookie(&http.Cookie{Name: "session_token", Value: "session-config-" + role})
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, role := range []string{"", "viewer"} {
		if w := request(role, "POST", path, body, nil); w.Code == 200 {
			t.Fatalf("non-owner published: %s", role)
		}
	}
	for name, headers := range map[string]map[string]string{
		"origin": {"Origin": "https://attacker.invalid"}, "fetch-site": {"Sec-Fetch-Site": "cross-site"}, "type": {"Content-Type": "text/plain"},
	} {
		if w := request("owner", "POST", path, body, headers); w.Code == 200 {
			t.Fatal("browser boundary bypass:", name)
		}
	}
	if err = f.db.Model(&models.User{}).Where("uuid = ?", "config-owner").Update("two_factor", "JBSWY3DPEHPK3PXP").Error; err != nil {
		t.Fatal(err)
	}
	if w := request("owner", "POST", path, body, nil); w.Code != 401 {
		t.Fatalf("missing step-up: %d %s", w.Code, w.Body)
	}
	code, err := totp.GenerateCode("JBSWY3DPEHPK3PXP", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stepup := map[string]string{"X-2FA-Code": code}
	for _, bad := range [][]byte{
		[]byte(`null`), []byte(`{} {}`), []byte(strings.Replace(string(body), `"revision":1`, `"revision":1,"revision":1`, 1)),
		[]byte(strings.Replace(string(body), `"proposal":`, `"actor":"forged","proposal":`, 1)),
		[]byte(strings.Replace(string(body), `"basic_info_minutes":5`, `"basic_info_minutes":5,"extra":true`, 1)),
		[]byte(strings.Repeat(" ", provisionweb.MaxPublishBytes+1)),
	} {
		if w := request("owner", "POST", path, bad, stepup); w.Code != 400 {
			t.Fatalf("bad body status=%d %s", w.Code, w.Body)
		}
	}
	if w := request("owner", "POST", path, body, stepup); w.Code != 200 {
		t.Fatalf("owner publication: %d %s", w.Code, w.Body)
	}
	if w := request("owner", "POST", path, body, stepup); w.Code != 200 {
		t.Fatalf("retry: %d", w.Code)
	}
	var audits []models.OperationAudit
	if err = f.db.Where("action = ?", "config.publish").Find(&audits).Error; err != nil {
		t.Fatal(err)
	}
	if len(audits) != 1 || audits[0].Actor != "config-owner" {
		t.Fatalf("publication audit: %+v", audits)
	}
	if w := request("viewer", "GET", "/api/admin/config/nodes/"+p.NodeUUID+"/current", nil, nil); w.Code != 403 {
		t.Fatal("viewer read config", w.Code)
	}
	if w := request("owner", "GET", "/api/admin/config/nodes/"+p.NodeUUID+"/current", nil, nil); w.Code != 200 {
		t.Fatal("owner current config", w.Code)
	}
	// A pending node cannot receive or become a publication target.
	q := p
	q.NodeUUID = pending.result.NodeUUID
	pendingBody, _ := json.Marshal(map[string]any{"confirm_uuid": q.NodeUUID, "proposal": q})
	if w := request("owner", "POST", "/api/admin/config/nodes/"+q.NodeUUID+"/publish", pendingBody, stepup); w.Code == 200 {
		t.Fatal("pending target published")
	}
	// The ordinary runtime router cannot accidentally activate an injected store.
	defaultClient := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: f.config(node), DisableKeepAlives: true}}
	defaultResponse, err := defaultClient.Get(f.server.URL + "/api/agent/config")
	if err != nil {
		t.Fatal(err)
	}
	_ = defaultResponse.Body.Close()
	defaultClient.CloseIdleConnections()
	if defaultResponse.StatusCode != 503 {
		t.Fatal("default machine config unexpectedly enabled", defaultResponse.StatusCode)
	}

	machineServer := httptest.NewUnstartedServer(ProtectIngress(NewRouterWithProvisioning(f.s, h)))
	machineServer.Config.ConnContext = f.s.ConnContext
	machineServer.Listener = f.s.TrackListener(machineServer.Listener)
	machineServer.TLS = f.server.TLS.Clone()
	machineServer.StartTLS()
	defer machineServer.Close()
	get := func(n *tlsNode, path string, headers map[string]string) (int, []byte, error) {
		t.Helper()
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: f.config(n), DisableKeepAlives: true}}
		defer client.CloseIdleConnections()
		req, err := http.NewRequest("GET", machineServer.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("missing cache boundary")
		}
		return resp.StatusCode, b, err
	}
	status, raw, err := get(node, "/api/agent/config", nil)
	if err != nil || status != 200 {
		t.Fatalf("real TLS config pull: %d %v %s", status, err, raw)
	}
	e, err := v2.DecodeSignedConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatal("noncanonical response:", err)
	}
	if _, err = v2.VerifyConfig(e, p.NodeUUID, 0, time.Now(), pub); err != nil {
		t.Fatal(err)
	}
	if status, _, err := get(other, "/api/agent/config", nil); err != nil || status != 404 {
		t.Fatalf("other node config isolation: %d %v", status, err)
	}
	for _, path := range []string{"/api/agent/config?node_uuid=" + p.NodeUUID, "/api/agent/config?token=fake"} {
		if status, _, _ := get(other, path, nil); status == 200 {
			t.Fatal("selector bypass")
		}
	}
	if status, _, _ := get(node, "/api/agent/config", map[string]string{"Authorization": "Bearer fake"}); status == 200 {
		t.Fatal("legacy credentials on machine endpoint")
	}
	if status, _, err := get(nil, "/api/agent/config", nil); err == nil && status == 200 {
		t.Fatal("no client certificate accepted")
	}
	if status, _, err := get(pending, "/api/agent/config", nil); err == nil && status == 200 {
		t.Fatal("pending certificate accepted")
	}

	// Recover a disconnected node using a bounded authenticated history.
	for revision := uint64(2); revision <= 3; revision++ {
		next := p
		next.BaseRevision = revision - 1
		next.Revision = revision
		if _, err := s.Publish(context.Background(), p.NodeUUID, "config-owner", fmt.Sprintf("sync-http-%d", revision), next); err != nil {
			t.Fatal(err)
		}
	}
	syncPath := "/api/agent/config/sync"
	for _, base := range []string{"0", "3"} {
		status, raw, err := get(node, syncPath, map[string]string{"X-PierOps-Config-Revision": base})
		if err != nil || status != 200 {
			t.Fatalf("TLS sync: %d %v %s", status, err, raw)
		}
		batch, err := v2.DecodeConfigSync(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		watermark := uint64(0)
		if base == "3" {
			watermark = 3
		}
		if _, err := v2.VerifyConfigSync(batch, p.NodeUUID, watermark, time.Now(), pub); err != nil {
			t.Fatal(err)
		}
	}
	for _, base := range []string{"", "01", "-1", "0, 1"} {
		status, _, _ := get(node, syncPath, map[string]string{"X-PierOps-Config-Revision": base})
		if status != 400 {
			t.Fatalf("invalid sync watermark %q: %d", base, status)
		}
	}
	if status, _, err := get(other, syncPath, map[string]string{"X-PierOps-Config-Revision": "0"}); err != nil || status != 404 {
		t.Fatal("sync node isolation", status, err)
	}
	if status, _, _ := get(node, syncPath+"?node_uuid="+other.result.NodeUUID, map[string]string{"X-PierOps-Config-Revision": "0"}); status != 400 {
		t.Fatal("sync selector accepted", status)
	}
	if status, _, _ := get(pending, syncPath, map[string]string{"X-PierOps-Config-Revision": "0"}); status == 200 {
		t.Fatal("pending node synced")
	}

	ackPath := "/api/agent/config/ack"
	postAck := func(n *tlsNode, body []byte) (int, []byte, error) {
		t.Helper()
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: f.config(n), DisableKeepAlives: true}}
		defer client.CloseIdleConnections()
		response, err := client.Post(machineServer.URL+ackPath, "application/json", bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		return response.StatusCode, raw, err
	}
	current, err := s.Current(context.Background(), p.NodeUUID)
	if err != nil {
		t.Fatal(err)
	}
	ack := v2.ConfigAck{Version: 1, Mode: v2.ConfigCandidateAccepted, Revision: current.Revision, Digest: current.Digest}
	ackBody, _ := json.Marshal(ack)
	var firstReceipt v2.ConfigReceipt
	for attempt := 0; attempt < 2; attempt++ {
		code, raw, err := postAck(node, ackBody)
		if err != nil || code != 200 {
			t.Fatalf("real TLS candidate ACK: %d %s %v", code, raw, err)
		}
		receipt, err := v2.DecodeConfigReceipt(bytes.NewReader(raw))
		if err != nil || receipt.ValidateFor(p.NodeUUID, ack) != nil {
			t.Fatal(receipt, err)
		}
		if attempt == 0 {
			firstReceipt = receipt
		} else if firstReceipt != receipt {
			t.Fatal("HTTP retry changed receipt")
		}
	}
	var ackAudits int64
	if err := f.db.Model(&models.OperationAudit{}).Where("action = ? AND client_uuid = ?", "config.ack", p.NodeUUID).Count(&ackAudits).Error; err != nil || ackAudits != 1 {
		t.Fatal("duplicate ACK audit", ackAudits, err)
	}
	for _, bad := range [][]byte{[]byte(strings.Replace(string(ackBody), v2.ConfigCandidateAccepted, "applied", 1)), append(append([]byte{}, ackBody...), '\n'), bytes.Repeat([]byte{'x'}, v2.MaxConfigAckBytes+1)} {
		if code, _, _ := postAck(node, bad); code != 400 {
			t.Fatal("invalid candidate ACK accepted", code)
		}
	}
	if code, _, _ := postAck(other, ackBody); code != 404 {
		t.Fatal("cross-node ACK", code)
	}
	if code, _, _ := postAck(pending, ackBody); code == 200 {
		t.Fatal("pending ACK")
	}
	receiptPath := "/api/admin/config/nodes/" + p.NodeUUID + "/receipt"
	if w := request("viewer", "GET", receiptPath, nil, nil); w.Code != 403 {
		t.Fatal("viewer receipt", w.Code)
	}
	if w := request("owner", "GET", receiptPath, nil, nil); w.Code != 200 {
		t.Fatal("owner receipt", w.Code, w.Body)
	} else {
		var envelope struct {
			Data store.ReceiptState `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || envelope.Data.PublishedRevision != 3 || envelope.Data.Receipt == nil || *envelope.Data.Receipt != firstReceipt {
			t.Fatal("receipt state mismatch", w.Body, err)
		}
	}
	if err = f.s.SetMode(context.Background(), p.NodeUUID, identity.ModeSuspended, "config-owner", "test freeze", time.Now()); err != nil {
		t.Fatal(err)
	}
	if status, _, err := get(node, "/api/agent/config", nil); err == nil && status == 200 {
		t.Fatal("frozen node received config")
	}

	if status, _, _ := get(node, syncPath, map[string]string{"X-PierOps-Config-Revision": "0"}); status == 200 {
		t.Fatal("frozen node synced")
	}

	if code, _, _ := postAck(node, ackBody); code == 200 {
		t.Fatal("frozen ACK")
	}
	p.BaseRevision = 1
	p.Revision = 2
	body, _ = json.Marshal(map[string]any{"confirm_uuid": p.NodeUUID, "proposal": p})
	if w := request("owner", "POST", path, body, stepup); w.Code == 200 {
		t.Fatal("publication to frozen node")
	}
}

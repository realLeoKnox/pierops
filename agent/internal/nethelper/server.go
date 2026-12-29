package nethelper

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

const (
	maxHelperRequestBytes = 64 * 1024
	connDeadline          = 10 * time.Second
	rejectDrainDeadline   = 2 * time.Second
	maxConcurrentConns    = 16
)

// Server listens on a restricted Unix domain socket, verifies peer UID via
// SO_PEERCRED, independently verifies Hub Ed25519 operation tickets and replay
// nonces (persisted across restarts), and dispatches allowlisted operations.
type Server struct {
	policy       Policy
	hubPublicKey ed25519.PublicKey
	manager      *Manager
	peerUIDFn    func(*net.UnixConn) (int, error)
	now          func() time.Time
	connSem      chan struct{}
	replayPath   string

	replayMu  sync.Mutex
	seenNonce map[string]int64
	lastNow   int64
}

func NewServer(policy Policy, manager *Manager) (*Server, error) {
	if err := policy.Normalize(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(policy.NodeUUID) == "" {
		return nil, errors.New("helper policy requires node_uuid")
	}
	pub, err := v2.ParsePublicKey(policy.HubPublicKey)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	s := &Server{
		policy:       policy,
		hubPublicKey: pub,
		manager:      manager,
		peerUIDFn:    peerCredUID,
		now:          func() time.Time { return time.Now().UTC() },
		connSem:      make(chan struct{}, maxConcurrentConns),
		replayPath:   filepath.Join(policy.StateDir, "replay.json"),
		seenNonce:    make(map[string]int64),
		lastNow:      now.UnixMilli(),
	}
	s.loadReplayCache()
	return s, nil
}

// Serve binds the Unix socket with 0660 permissions and handles requests until
// ctx is canceled. It also runs a periodic watchdog for expired pending applies.
func (s *Server) Serve(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(s.policy.SocketPath), 0o750); err != nil {
		return err
	}
	_ = os.Remove(s.policy.SocketPath)
	ln, err := net.Listen("unix", s.policy.SocketPath)
	if err != nil {
		return err
	}
	if err := os.Chmod(s.policy.SocketPath, 0o660); err != nil {
		_ = ln.Close()
		return err
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(s.policy.SocketPath)
	}()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	go s.runWatchdog(ctx)

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		select {
		case s.connSem <- struct{}{}:
			go func(c net.Conn) {
				defer func() { <-s.connSem }()
				s.handleConn(ctx, c)
			}(conn)
		default:
			_ = conn.SetDeadline(time.Now().Add(rejectDrainDeadline))
			writeResult(conn, v2.FabricResult{Error: "helper busy: too many concurrent connections"})
			_ = conn.Close()
		}
	}
}

func (s *Server) runWatchdog(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = s.manager.RecoverExpired(ctx)
		}
	}
}

func (s *Server) handleConn(ctx context.Context, rawConn net.Conn) {
	defer rawConn.Close()
	_ = rawConn.SetDeadline(time.Now().Add(connDeadline))

	uconn, ok := rawConn.(*net.UnixConn)
	if !ok {
		writeResult(rawConn, v2.FabricResult{Error: "unix socket required"})
		return
	}

	uid, err := s.peerUIDFn(uconn)
	if err != nil || !s.policy.AllowsPeerUID(uid) {
		_ = uconn.SetDeadline(time.Now().Add(rejectDrainDeadline))
		writeResult(uconn, v2.FabricResult{Error: "unauthorized unix socket peer"})
		_ = uconn.CloseWrite()
		// Drain buffered client bytes with a strict byte cap & short deadline
		// so Linux does not send ECONNRESET before the peer reads the response.
		_, _ = io.Copy(io.Discard, io.LimitReader(uconn, maxHelperRequestBytes+1))
		return
	}

	limited := io.LimitReader(rawConn, maxHelperRequestBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil || len(raw) == 0 || len(raw) > maxHelperRequestBytes {
		writeResult(rawConn, v2.FabricResult{Error: "invalid helper request payload"})
		return
	}

	var op v2.FabricOperation
	if err := json.Unmarshal(raw, &op); err != nil {
		writeResult(rawConn, v2.FabricResult{Error: "malformed fabric operation"})
		return
	}
	res := s.HandleOperation(ctx, op)
	writeResult(rawConn, res)
}

// HandleOperation independently verifies the Hub Ed25519 ticket, prevents
// replay, and executes the allowlisted P8 foundation operation.
func (s *Server) HandleOperation(ctx context.Context, op v2.FabricOperation) v2.FabricResult {
	res := v2.FabricResult{UUID: op.UUID, RequestID: op.RequestID}

	if err := s.verifyAndConsumeTicket(op); err != nil {
		res.Error = "helper ticket verification failed: " + err.Error()
		return res
	}

	var (
		payload any
		err     error
	)
	switch op.Op {
	case "inspect_managed":
		iface, _ := op.Args["interface"].(string)
		if len(op.Args) != 1 {
			err = errors.New("managed inspection disabled or invalid")
		} else {
			payload, err = s.manager.inspect(ctx, iface)
		}
	case "keygen":
		iface, _ := op.Args["interface"].(string)
		payload, err = s.manager.Keygen(iface)
	case "rotate_key":
		iface, _ := op.Args["interface"].(string)
		payload, err = s.manager.RotateKey(iface)
	case "stage":
		spec, parseErr := decodeInterfaceSpec(op.Args)
		if parseErr != nil {
			err = parseErr
		} else {
			payload, err = s.manager.Stage(ctx, spec)
		}
	case "apply":
		spec, parseErr := decodeInterfaceSpec(op.Args)
		if parseErr != nil {
			err = parseErr
		} else {
			payload, err = s.manager.Apply(ctx, spec)
		}
	case "commit":
		iface, _ := op.Args["interface"].(string)
		opID, _ := op.Args["operation_id"].(string)
		payload, err = s.manager.Commit(iface, opID)
	case "rollback":
		iface, _ := op.Args["interface"].(string)
		reason, _ := op.Args["reason"].(string)
		if reason == "" {
			reason = "explicit_rollback"
		}
		payload, err = s.manager.Rollback(ctx, iface, reason)
	default:
		err = errors.New("unsupported or forbidden helper operation")
	}
	if err != nil {
		res.Error = err.Error()
		return res
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		res.Error = "failed to encode helper response"
		return res
	}
	res.OK = true
	res.Result = encoded
	return res
}

func (s *Server) verifyAndConsumeTicket(op v2.FabricOperation) error {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()

	now := s.now()
	if now.UnixMilli() < s.lastNow {
		now = time.UnixMilli(s.lastNow)
	} else {
		s.lastNow = now.UnixMilli()
	}

	t, err := v2.VerifyOperation(s.policy.NodeUUID, s.hubPublicKey, v2.MethodAgentFabric, op, now, 0)
	if err != nil {
		return err
	}
	if t.Action == "network.read" {
		if op.Op != "inspect_managed" || !s.policy.AllowInspection {
			return errors.New("managed inspection disabled or invalid")
		}
	} else if t.Action != "network.interface.write" && t.Action != "network.key.rotate" {
		return errors.New("ticket action is not permitted by net-helper")
	}
	if op.Op == "rotate_key" && t.Action != "network.key.rotate" {
		return errors.New("rotate_key requires network.key.rotate ticket action")
	}
	for nonce, exp := range s.seenNonce {
		if exp <= now.UnixMilli() {
			delete(s.seenNonce, nonce)
		}
	}
	if _, replayed := s.seenNonce[t.Nonce]; replayed {
		return v2.ErrReplay
	}
	if len(s.seenNonce) >= 4096 {
		return errors.New("helper replay cache is full")
	}
	s.seenNonce[t.Nonce] = t.ExpiresAt
	if err := s.saveReplayCacheLocked(); err != nil {
		delete(s.seenNonce, t.Nonce)
		return errors.New("failed to persist replay cache")
	}
	return nil
}

type persistedReplayCache struct {
	LastNow int64            `json:"last_now"`
	Seen    map[string]int64 `json:"seen"`
}

func (s *Server) loadReplayCache() {
	if err := ensureNoSymlinkPath(s.replayPath); err != nil {
		return
	}
	raw, err := os.ReadFile(s.replayPath)
	if err != nil {
		return
	}
	var cache persistedReplayCache
	if err := json.Unmarshal(raw, &cache); err != nil {
		return
	}
	if cache.LastNow > s.lastNow {
		s.lastNow = cache.LastNow
	}
	for nonce, exp := range cache.Seen {
		if exp > s.lastNow {
			s.seenNonce[nonce] = exp
		}
	}
}

func (s *Server) saveReplayCacheLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.replayPath), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(persistedReplayCache{
		LastNow: s.lastNow,
		Seen:    s.seenNonce,
	})
	if err != nil {
		return err
	}
	return writeFileAtomic0600(s.replayPath, raw)
}

// AllowsPeerUID checks only the local UID gate. Runtime callers must obtain
// the UID via SO_PEERCRED and independently verify the signed operation.
func (p Policy) AllowsPeerUID(uid int) bool {
	if uid < 0 || uint64(uid) >= 1<<32-1 {
		return false
	}
	if len(p.AllowedUIDs) == 0 {
		return uid == 0 || uid == os.Getuid()
	}
	for _, allowed := range p.AllowedUIDs {
		if allowed == uid {
			return true
		}
	}
	return false
}

func decodeInterfaceSpec(args map[string]any) (InterfaceSpec, error) {
	if args == nil {
		return InterfaceSpec{}, errors.New("missing interface specification")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return InterfaceSpec{}, err
	}
	var spec InterfaceSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return InterfaceSpec{}, err
	}
	return spec, nil
}

func writeResult(conn net.Conn, res v2.FabricResult) {
	raw, err := json.Marshal(res)
	if err != nil {
		return
	}
	_, _ = conn.Write(raw)
}

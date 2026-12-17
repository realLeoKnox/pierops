package v2

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	TicketVersion         = 2
	ControlPolicyVersion  = 3
	TicketLifetime        = 90 * time.Second
	MaxTicketLifetime     = 120 * time.Second
	publicKeyPrefix       = "ed25519:"
	ticketDomainSeparator = "pierops-ticket-v2\x00"
)

var ErrReplay = errors.New("operation ticket already consumed")

// OperationTicket authenticates one exact operation. It contains no credentials
// or raw command/file contents. Hub signs tickets with its Ed25519 private key
// and Agent verifies them against its locally pinned Hub public key.
type OperationTicket struct {
	AgentEpoch string `json:"agent_epoch"`
	Version    int    `json:"version"`
	Node       string `json:"node"`
	Method     string `json:"method"`
	Action     string `json:"action"`
	RequestID  string `json:"request_id"`
	Actor      string `json:"actor"`
	Digest     string `json:"digest"`
	Nonce      string `json:"nonce"`
	IssuedAt   int64  `json:"issued_at"`
	ExpiresAt  int64  `json:"expires_at"`
	Signature  string `json:"signature"`
}

type ControlPolicy struct {
	Epoch        string   `json:"epoch"`
	Version      int      `json:"version"`
	Node         string   `json:"node"`
	KeyID        string   `json:"key_id,omitempty"`
	Capabilities []string `json:"capabilities"`
}

func FormatPublicKey(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", errors.New("invalid Ed25519 public key length")
	}
	return publicKeyPrefix + base64.RawStdEncoding.EncodeToString(pub), nil
}

func ParsePublicKey(encoded string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(encoded)
	if !strings.HasPrefix(trimmed, publicKeyPrefix) {
		return nil, errors.New("hub public key must start with ed25519:")
	}
	body := strings.TrimPrefix(trimmed, publicKeyPrefix)
	if body == "" {
		return nil, errors.New("empty Ed25519 public key")
	}
	var (
		raw []byte
		err error
	)
	if strings.ContainsRune(body, '=') {
		raw, err = base64.StdEncoding.DecodeString(body)
	} else {
		raw, err = base64.RawStdEncoding.DecodeString(body)
	}
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 public key encoding")
	}
	return ed25519.PublicKey(raw), nil
}

func PublicKeyID(pub ed25519.PublicKey) string {
	if len(pub) != ed25519.PublicKeySize {
		return ""
	}
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

func FileAction(op string) string {
	switch op {
	case "list", "list_roots", "stat", "search", "download_stream":
		return "file.read"
	case "create", "mkdir", "delete", "move", "copy", "chmod", "upload_stream", "upload_commit", "upload_cancel":
		return "file.write"
	}
	return ""
}

// DockerAction classifies supported Docker operations; destructive or unknown
// operations fail closed.
func DockerAction(op string) string {
	switch op {
	case "info", "containers", "inspect", "logs", "stats":
		return "docker.read"
	case "start", "stop", "restart":
		return "docker.write"
	}
	return ""
}

// FabricAction classifies supported PierOps Fabric operations.
// P7 permits read-only discovery; P8/P9 add interface/peer/ACL transaction
// operations gated by network.interface.write; P10 adds rotate_key gated by
// network.key.rotate. Unknown operations fail closed.
func FabricAction(op string) string {
	switch op {
	case "discover", "status", "inspect_managed":
		return "network.read"
	case "keygen", "stage", "apply", "commit", "rollback":
		return "network.interface.write"
	case "rotate_key":
		return "network.key.rotate"
	}
	return ""
}

func IsControlledMethod(method string) bool {
	return method == MethodAgentExec || method == MethodAgentTerminal || method == MethodAgentFile || method == MethodAgentDocker || method == MethodAgentFabric
}

// operationBody strips the ticket and normalizes the JSON field representation
// identically on Hub and Agent before hashing it.
func operationBody(method string, params any) (body any, ticket *OperationTicket, action, id string, err error) {
	raw, e := json.Marshal(params)
	if e != nil {
		err = e
		return
	}
	switch method {
	case MethodAgentExec:
		var p ExecParams
		if err = json.Unmarshal(raw, &p); err != nil {
			return
		}
		ticket = p.Ticket
		p.Ticket = nil
		body = p
		action = "command.exec"
		id = p.TaskID
	case MethodAgentTerminal:
		var p TerminalRequestParams
		if err = json.Unmarshal(raw, &p); err != nil {
			return
		}
		ticket = p.Ticket
		p.Ticket = nil
		body = p
		action = "terminal.open"
		id = p.RequestID
	case MethodAgentFile:
		var p FileOperation
		if err = json.Unmarshal(raw, &p); err != nil {
			return
		}
		ticket = p.Ticket
		p.Ticket = nil
		body = p
		action = FileAction(p.Op)
		id = p.RequestID
	case MethodAgentDocker:
		var p DockerOperation
		if err = json.Unmarshal(raw, &p); err != nil {
			return
		}
		ticket = p.Ticket
		p.Ticket = nil
		body = p
		action = DockerAction(p.Op)
		id = p.RequestID
	case MethodAgentFabric:
		var p FabricOperation
		if err = json.Unmarshal(raw, &p); err != nil {
			return
		}
		ticket = p.Ticket
		p.Ticket = nil
		body = p
		action = FabricAction(p.Op)
		id = p.RequestID
	default:
		err = errors.New("method is not a controlled operation")
		return
	}
	if action == "" || id == "" {
		err = errors.New("invalid controlled operation")
	}
	return
}

func ticketSigningPayload(t OperationTicket) ([]byte, error) {
	t.Signature = ""
	raw, e := json.Marshal(t)
	if e != nil {
		return nil, e
	}
	payload := make([]byte, 0, len(ticketDomainSeparator)+len(raw))
	payload = append(payload, ticketDomainSeparator...)
	payload = append(payload, raw...)
	return payload, nil
}

func signTicket(t OperationTicket, privateKey ed25519.PrivateKey) (string, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return "", errors.New("invalid Ed25519 private key")
	}
	payload, e := ticketSigningPayload(t)
	if e != nil {
		return "", e
	}
	sig := ed25519.Sign(privateKey, payload)
	return hex.EncodeToString(sig), nil
}

func digestBody(body any) (string, error) {
	raw, e := json.Marshal(body)
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func SignOperation(node, epoch, actor string, privateKey ed25519.PrivateKey, method string, params any, now time.Time) (any, error) {
	body, _, action, id, e := operationBody(method, params)
	if e != nil {
		return nil, e
	}
	if node == "" || len(epoch) != 32 || actor == "" || len(privateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("operation ticket identity or signing key unavailable")
	}
	if p, ok := body.(FileOperation); ok && p.UUID != node {
		return nil, errors.New("file target differs from ticket node")
	}
	if p, ok := body.(DockerOperation); ok && p.UUID != node {
		return nil, errors.New("docker target differs from ticket node")
	}
	if p, ok := body.(FabricOperation); ok && p.UUID != node {
		return nil, errors.New("fabric target differs from ticket node")
	}
	digest, e := digestBody(body)
	if e != nil {
		return nil, e
	}
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	t := &OperationTicket{
		AgentEpoch: epoch,
		Version:    TicketVersion,
		Node:       node,
		Method:     method,
		Action:     action,
		RequestID:  id,
		Actor:      actor,
		Digest:     digest,
		Nonce:      hex.EncodeToString(nonce[:]),
		IssuedAt:   now.UnixMilli(),
		ExpiresAt:  now.Add(TicketLifetime).UnixMilli(),
	}
	t.Signature, e = signTicket(*t, privateKey)
	if e != nil {
		return nil, e
	}
	switch p := body.(type) {
	case ExecParams:
		p.Ticket = t
		return p, nil
	case TerminalRequestParams:
		p.Ticket = t
		return p, nil
	case FileOperation:
		p.Ticket = t
		return p, nil
	case DockerOperation:
		p.Ticket = t
		return p, nil
	case FabricOperation:
		p.Ticket = t
		return p, nil
	}
	return nil, errors.New("unknown operation body")
}

func TicketFromOperation(method string, params any) (*OperationTicket, error) {
	_, t, _, _, e := operationBody(method, params)
	if e != nil {
		return nil, e
	}
	if t == nil {
		return nil, errors.New("operation ticket required")
	}
	return t, nil
}

func VerifyOperation(node string, publicKey ed25519.PublicKey, method string, params any, now time.Time, minIssued int64) (*OperationTicket, error) {
	body, t, action, id, e := operationBody(method, params)
	if e != nil {
		return nil, e
	}
	if len(publicKey) != ed25519.PublicKeySize {
		return nil, errors.New("invalid operation ticket verification key")
	}
	if t == nil || len(t.AgentEpoch) != 32 || t.Version != TicketVersion || t.Node != node || t.Method != method || t.Action != action || t.RequestID != id || t.Actor == "" || len(t.Nonce) != 32 {
		return nil, errors.New("invalid operation ticket")
	}
	if p, ok := body.(FileOperation); ok && p.UUID != node {
		return nil, errors.New("file target differs from local node")
	}
	if p, ok := body.(DockerOperation); ok && p.UUID != node {
		return nil, errors.New("docker target differs from local node")
	}
	if p, ok := body.(FabricOperation); ok && p.UUID != node {
		return nil, errors.New("fabric target differs from local node")
	}
	if t.IssuedAt <= minIssued || t.IssuedAt > now.Add(5*time.Second).UnixMilli() || t.ExpiresAt <= now.UnixMilli() || t.ExpiresAt <= t.IssuedAt || t.ExpiresAt-t.IssuedAt > MaxTicketLifetime.Milliseconds() {
		return nil, errors.New("expired or invalid operation ticket time")
	}
	digest, e := digestBody(body)
	if e != nil || digest != t.Digest {
		return nil, errors.New("operation payload does not match ticket")
	}
	sig, e := hex.DecodeString(t.Signature)
	if e != nil || len(sig) != ed25519.SignatureSize {
		return nil, errors.New("invalid operation ticket signature")
	}
	payload, e := ticketSigningPayload(*t)
	if e != nil || !ed25519.Verify(publicKey, payload, sig) {
		return nil, errors.New("invalid operation ticket signature")
	}
	return t, nil
}

// TicketVerifier serializes consumption across WS/pull deliveries. Expired
// entries are pruned; unexpired entries are never evicted to make space.
// A random process epoch rejects tickets from previous runs, even if the
// system clock moves backwards. The startup time check is an additional bound.
type TicketVerifier struct {
	mu        sync.Mutex
	seen      map[string]int64
	startedAt int64
	lastNow   int64
	epoch     string
}

func NewTicketVerifier(start time.Time) *TicketVerifier {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		panic("cannot initialize operation epoch")
	}
	return &TicketVerifier{epoch: hex.EncodeToString(random[:]), seen: make(map[string]int64), startedAt: start.UnixMilli(), lastNow: start.UnixMilli()}
}

func (v *TicketVerifier) Epoch() string { return v.epoch }

func (v *TicketVerifier) Consume(node string, publicKey ed25519.PublicKey, method string, params any, now time.Time) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	// Expired entries must not become reusable if the wall clock later rewinds.
	// Once a time has been observed, verification/pruning never moves backwards.
	if now.UnixMilli() < v.lastNow {
		now = time.UnixMilli(v.lastNow)
	} else {
		v.lastNow = now.UnixMilli()
	}
	t, e := VerifyOperation(node, publicKey, method, params, now, v.startedAt)
	if e != nil {
		return e
	}
	if t.AgentEpoch != v.epoch {
		return errors.New("operation ticket belongs to a previous Agent process")
	}

	for nonce, expires := range v.seen {
		if expires <= now.UnixMilli() {
			delete(v.seen, nonce)
		}
	}
	if _, ok := v.seen[t.Nonce]; ok {
		return ErrReplay
	}
	if len(v.seen) >= 8192 {
		return errors.New("operation replay cache is full")
	}
	v.seen[t.Nonce] = t.ExpiresAt
	return nil
}

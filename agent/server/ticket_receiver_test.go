package server

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	pkg_flags "github.com/komari-monitor/komari-agent/cmd/flags"
	"github.com/komari-monitor/komari-agent/internal/localpolicy"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

func receiverTestKeyPair(seedByte byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	var seed [ed25519.SeedSize]byte
	for i := range seed {
		seed[i] = seedByte + byte(i)
	}
	priv := ed25519.NewKeyFromSeed(seed[:])
	return priv.Public().(ed25519.PublicKey), priv
}

func TestLocalReceiverRequiresTicketBeforeFileOperation(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	oldFS := fileFS
	f, err := localpolicy.NewFiles([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	fileFS = f
	defer func() { fileFS = oldFS; f.Close() }()
	oldConfig := *pkg_flags.GlobalConfig
	defer func() { *pkg_flags.GlobalConfig = oldConfig }()

	pub, priv := receiverTestKeyPair(7)
	_, wrongPriv := receiverTestKeyPair(8)
	pubEncoded, err := v2.FormatPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := ConfigureHubPublicKey(pubEncoded); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ConfigureHubPublicKey("") }()

	flags.NodeUUID = "receiver-node"
	flags.Token = "receiver-test-only-token-00000"
	flags.HubPublicKey = pubEncoded
	flags.DisableWebSsh = false
	flags.EnableFileWrite = true
	flags.DisableCompression = true
	previousVerifier := operationVerifier
	operationVerifier = v2.NewTicketVerifier(time.Now().Add(-time.Second))
	defer func() { operationVerifier = previousVerifier }()
	results := make(chan v2.FileResult, 8)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req v2.Request
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid result request")
		}
		var result v2.FileResult
		if v2.BindParams(req.Params, &result) != nil {
			t.Error("invalid result")
		}
		results <- result
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","result":{"status":"success"}}`))
	}))
	defer sink.Close()
	flags.Endpoint = sink.URL
	receive := func() v2.FileResult {
		select {
		case result := <-results:
			return result
		case <-time.After(3 * time.Second):
			t.Fatal("file result missing")
			return v2.FileResult{}
		}
	}
	signWith := func(key ed25519.PrivateKey, id, path string) any {
		p, e := v2.SignOperation(flags.NodeUUID, operationVerifier.Epoch(), "owner", key, v2.MethodAgentFile, v2.FileOperation{UUID: flags.NodeUUID, RequestID: id, Op: "create", Args: map[string]any{"path": path}}, time.Now())
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := json.Marshal(p)
		var wire any
		json.Unmarshal(raw, &wire)
		return wire
	}
	target := filepath.Join(root, "allowed.txt")
	signed := signWith(priv, "allowed", target)
	if !processV2Event(nil, v2.MethodAgentFile, signed, "", nil) || !receive().OK {
		t.Fatal("valid operation rejected")
	}
	if e := os.WriteFile(target, []byte("preserved"), 0600); e != nil {
		t.Fatal(e)
	}
	processV2Event(nil, v2.MethodAgentFile, signed, "", nil)
	if content, e := os.ReadFile(target); e != nil || string(content) != "preserved" {
		t.Fatal("replayed create executed")
	}
	missing := filepath.Join(root, "unsigned.txt")
	processV2Event(nil, v2.MethodAgentFile, v2.FileOperation{UUID: flags.NodeUUID, RequestID: "unsigned", Op: "create", Args: map[string]any{"path": missing}}, "", nil)
	if receive().OK {
		t.Fatal("unsigned operation succeeded")
	}
	if _, e := os.Stat(missing); !os.IsNotExist(e) {
		t.Fatal("unsigned operation created file")
	}
	// Wrong Ed25519 key must be rejected.
	wrongKeyTarget := filepath.Join(root, "wrong-key.txt")
	processV2Event(nil, v2.MethodAgentFile, signWith(wrongPriv, "wrong-key", wrongKeyTarget), "", nil)
	if receive().OK {
		t.Fatal("operation signed by wrong Ed25519 key succeeded")
	}
	if _, e := os.Stat(wrongKeyTarget); !os.IsNotExist(e) {
		t.Fatal("wrong-key operation created file")
	}
	// Forged legacy v1 HMAC ticket using the node token must be rejected.
	forgedTarget := filepath.Join(root, "forged-v1.txt")
	forgedOp := v2.FileOperation{UUID: flags.NodeUUID, RequestID: "forged-v1", Op: "create", Args: map[string]any{"path": forgedTarget}}
	bodyRaw, _ := json.Marshal(forgedOp)
	sum := sha256.Sum256(bodyRaw)
	now := time.Now()
	forgedTicket := &v2.OperationTicket{
		AgentEpoch: operationVerifier.Epoch(),
		Version:    1,
		Node:       flags.NodeUUID,
		Method:     v2.MethodAgentFile,
		Action:     "file.write",
		RequestID:  "forged-v1",
		Actor:      "attacker-with-leaked-token",
		Digest:     hex.EncodeToString(sum[:]),
		Nonce:      "00112233445566778899aabbccddeeff",
		IssuedAt:   now.UnixMilli(),
		ExpiresAt:  now.Add(v2.TicketLifetime).UnixMilli(),
	}
	ticketRaw, _ := json.Marshal(forgedTicket)
	mac := hmac.New(sha256.New, []byte(flags.Token))
	mac.Write(ticketRaw)
	forgedTicket.Signature = hex.EncodeToString(mac.Sum(nil))
	forgedOp.Ticket = forgedTicket
	processV2Event(nil, v2.MethodAgentFile, forgedOp, "", nil)
	if receive().OK {
		t.Fatal("legacy v1 HMAC ticket forged with node token succeeded")
	}
	if _, e := os.Stat(forgedTarget); !os.IsNotExist(e) {
		t.Fatal("forged v1 operation created file")
	}

	escape := filepath.Join(outside, "forbidden.txt")
	processV2Event(nil, v2.MethodAgentFile, signWith(priv, "escape", escape), "", nil)
	if receive().OK {
		t.Fatal("signed outside path succeeded")
	}
	if _, e := os.Stat(escape); !os.IsNotExist(e) {
		t.Fatal("outside file created")
	}
	flags.EnableFileWrite = false
	processV2Event(nil, v2.MethodAgentFile, signWith(priv, "disabled", filepath.Join(root, "disabled.txt")), "", nil)
	if receive().OK {
		t.Fatal("disabled local capability succeeded")
	}
}

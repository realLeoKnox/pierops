package v2

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const fixtureEpoch = "00112233445566778899aabbccddeeff"

func fixtureKeyPair(seedByte byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	var seed [ed25519.SeedSize]byte
	for i := range seed {
		seed[i] = seedByte + byte(i)
	}
	priv := ed25519.NewKeyFromSeed(seed[:])
	return priv.Public().(ed25519.PublicKey), priv
}

func TestPublicKeyEncodingAndID(t *testing.T) {
	pub, _ := fixtureKeyPair(1)
	encoded, err := FormatPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParsePublicKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.Equal(pub) {
		t.Fatal("parsed public key differs from original")
	}
	if len(PublicKeyID(pub)) != 16 {
		t.Fatalf("unexpected key id length: %q", PublicKeyID(pub))
	}
	for _, bad := range []string{"", "ssh-ed25519 AAAA", "ed25519:", "ed25519:not-valid-base64!!!", "ed25519:AAAA"} {
		if _, err := ParsePublicKey(bad); err == nil {
			t.Fatalf("invalid key accepted: %q", bad)
		}
	}
}

func TestTicketBindingExpiryKeyAndVersionMismatch(t *testing.T) {
	now := time.UnixMilli(1800000000000)
	pub, priv := fixtureKeyPair(10)
	otherPub, _ := fixtureKeyPair(20)

	params, err := SignOperation("node-a", fixtureEpoch, "operator-a", priv, MethodAgentFile, FileOperation{UUID: "node-a", RequestID: "request-a", Op: "download_stream", Args: map[string]any{"path": "/srv/work/example.txt", "offset": int64(0), "length": int64(5)}}, now)
	if err != nil {
		t.Fatal(err)
	}
	// The generic JSON maps used by both transports preserve the signature.
	raw, _ := json.Marshal(params)
	var received any
	if err := json.Unmarshal(raw, &received); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyOperation("node-a", pub, MethodAgentFile, received, now, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyOperation("node-b", pub, MethodAgentFile, received, now, 0); err == nil {
		t.Fatal("wrong node accepted")
	}
	if _, err := VerifyOperation("node-a", otherPub, MethodAgentFile, received, now, 0); err == nil {
		t.Fatal("wrong Ed25519 public key accepted")
	}
	if _, err := VerifyOperation("node-a", nil, MethodAgentFile, received, now, 0); err == nil {
		t.Fatal("missing public key accepted")
	}
	if _, err := VerifyOperation("node-a", pub, MethodAgentFile, received, now.Add(91*time.Second), 0); err == nil {
		t.Fatal("expired ticket accepted")
	}
	if _, err := VerifyOperation("node-a", pub, MethodAgentFile, received, now.Add(-6*time.Second), 0); err == nil {
		t.Fatal("future ticket accepted")
	}
	restarted := NewTicketVerifier(now.Add(time.Millisecond))
	if err := restarted.Consume("node-a", pub, MethodAgentFile, received, now.Add(time.Second)); err == nil {
		t.Fatal("pre-restart ticket accepted")
	}

	// Reject old v1 (HMAC-SHA256) ticket format even if forged with a leaked node token.
	leakedToken := "leaked-node-token-from-hub-db"
	var forged FileOperation
	if err := json.Unmarshal(raw, &forged); err != nil {
		t.Fatal(err)
	}
	forged.Ticket.Version = 1
	forged.Ticket.Signature = ""
	unsignedV1, _ := json.Marshal(forged.Ticket)
	mac := hmac.New(sha256.New, []byte(leakedToken))
	mac.Write(unsignedV1)
	forged.Ticket.Signature = hex.EncodeToString(mac.Sum(nil))
	if _, err := VerifyOperation("node-a", pub, MethodAgentFile, forged, now, 0); err == nil {
		t.Fatal("legacy v1 HMAC ticket accepted")
	}

	// Reject unknown future ticket version even if re-signed with the valid key.
	var wrongVersion FileOperation
	if err := json.Unmarshal(raw, &wrongVersion); err != nil {
		t.Fatal(err)
	}
	wrongVersion.Ticket.Version = TicketVersion + 1
	sig, err := signTicket(*wrongVersion.Ticket, priv)
	if err != nil {
		t.Fatal(err)
	}
	wrongVersion.Ticket.Signature = sig
	if _, err := VerifyOperation("node-a", pub, MethodAgentFile, wrongVersion, now, 0); err == nil {
		t.Fatal("unsupported ticket version accepted")
	}

	received.(map[string]any)["args"].(map[string]any)["path"] = "/srv/work/other.txt"
	if _, err := VerifyOperation("node-a", pub, MethodAgentFile, received, now, 0); err == nil {
		t.Fatal("payload substitution accepted")
	}
}

func TestTicketConcurrentReplayAndUnsigned(t *testing.T) {
	now := time.UnixMilli(1800000000000)
	pub, priv := fixtureKeyPair(30)
	v := NewTicketVerifier(now.Add(-time.Second))
	p, e := SignOperation("node-a", v.Epoch(), "owner-a", priv, MethodAgentExec, ExecParams{TaskID: "task-a", Command: "printf ok"}, now)
	if e != nil {
		t.Fatal(e)
	}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := v.Consume("node-a", pub, MethodAgentExec, p, now)
			if err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, ErrReplay) {
				t.Errorf("unexpected error %v", err)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("consumed %d times", accepted.Load())
	}
	if _, e := VerifyOperation("node-a", pub, MethodAgentExec, ExecParams{TaskID: "unsigned", Command: "printf ok"}, now, 0); e == nil {
		t.Fatal("unsigned operation accepted")
	}
}

func TestTicketBindsAllControlledMethods(t *testing.T) {
	now := time.UnixMilli(1800000000000)
	pub, priv := fixtureKeyPair(40)
	for _, entry := range []struct {
		method string
		params any
	}{
		{MethodAgentExec, ExecParams{TaskID: "t", Command: "printf ok"}},
		{MethodAgentTerminal, TerminalRequestParams{RequestID: "terminal-a"}},
		{MethodAgentFile, FileOperation{UUID: "node-a", RequestID: "f", Op: "mkdir", Args: map[string]any{"path": "/srv/work/a", "mode": "0755"}}},
		{MethodAgentDocker, DockerOperation{UUID: "node-a", RequestID: "d", Op: "containers", Args: map[string]any{"all": true}}},
		{MethodAgentDocker, DockerOperation{UUID: "node-a", RequestID: "d-w", Op: "restart", Args: map[string]any{"id": "abcdef123456"}}},
		{MethodAgentFabric, FabricOperation{UUID: "node-a", RequestID: "fab-1", Op: "discover"}},
		{MethodAgentFabric, FabricOperation{UUID: "node-a", RequestID: "fab-2", Op: "status"}},
		{MethodAgentFabric, FabricOperation{UUID: "node-a", RequestID: "fab-3", Op: "keygen", Args: map[string]any{"interface": "pf0"}}},
		{MethodAgentFabric, FabricOperation{UUID: "node-a", RequestID: "fab-4", Op: "apply", Args: map[string]any{"interface": "pf0", "revision": 1}}},
		{MethodAgentFabric, FabricOperation{UUID: "node-a", RequestID: "fab-5", Op: "commit", Args: map[string]any{"interface": "pf0", "operation_id": "op-1"}}},
		{MethodAgentFabric, FabricOperation{UUID: "node-a", RequestID: "fab-6", Op: "rollback", Args: map[string]any{"interface": "pf0"}}},
		{MethodAgentFabric, FabricOperation{UUID: "node-a", RequestID: "fab-7", Op: "rotate_key", Args: map[string]any{"interface": "pf0"}}},
	} {
		p, e := SignOperation("node-a", fixtureEpoch, "actor", priv, entry.method, entry.params, now)
		if e != nil {
			t.Fatal(e)
		}
		if _, e := VerifyOperation("node-a", pub, entry.method, p, now, 0); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := SignOperation("node-a", fixtureEpoch, "actor", priv, MethodAgentFile, FileOperation{UUID: "node-a", RequestID: "f", Op: "chown"}, now); e == nil {
		t.Fatal("disabled action signed")
	}
	for _, forbiddenOp := range []string{"rm", "exec", "pull", "kill", "create", "prune"} {
		if _, e := SignOperation("node-a", fixtureEpoch, "actor", priv, MethodAgentDocker, DockerOperation{UUID: "node-a", RequestID: "d", Op: forbiddenOp}, now); e == nil {
			t.Fatalf("forbidden docker op %q signed", forbiddenOp)
		}
	}
	for _, forbiddenFabricOp := range []string{"set_peer", "flush_firewall", "delete", "exec", "shell", ""} {
		if _, e := SignOperation("node-a", fixtureEpoch, "actor", priv, MethodAgentFabric, FabricOperation{UUID: "node-a", RequestID: "fab-bad", Op: forbiddenFabricOp}, now); e == nil {
			t.Fatalf("forbidden fabric op %q signed", forbiddenFabricOp)
		}
	}
	if _, e := SignOperation("node-a", fixtureEpoch, "actor", priv, MethodAgentFabric, FabricOperation{UUID: "node-b", RequestID: "fab-cross", Op: "discover"}, now); e == nil {
		t.Fatal("cross-node fabric operation signed")
	}
}

func TestTicketRestartWithClockRewind(t *testing.T) {
	now := time.UnixMilli(1800000000000)
	pub, priv := fixtureKeyPair(50)
	original := NewTicketVerifier(now.Add(-time.Second))
	p, err := SignOperation("node-a", original.Epoch(), "actor", priv, MethodAgentExec, ExecParams{TaskID: "task", Command: "printf ok"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := original.Consume("node-a", pub, MethodAgentExec, p, now); err != nil {
		t.Fatal(err)
	}
	restarted := NewTicketVerifier(now.Add(-2 * time.Second))
	if err := restarted.Consume("node-a", pub, MethodAgentExec, p, now); err == nil {
		t.Fatal("old epoch replayed after clock rewind")
	}
}

func TestTicketExpiredReplayAfterClockRewind(t *testing.T) {
	now := time.UnixMilli(1800000000000)
	pub, priv := fixtureKeyPair(60)
	v := NewTicketVerifier(now.Add(-time.Second))
	sign := func(id string, at time.Time) any {
		p, e := SignOperation("node-a", v.Epoch(), "actor", priv, MethodAgentExec, ExecParams{TaskID: id, Command: "printf ok"}, at)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	old := sign("old", now)
	if e := v.Consume("node-a", pub, MethodAgentExec, old, now); e != nil {
		t.Fatal(e)
	}
	future := now.Add(2 * time.Minute)
	if e := v.Consume("node-a", pub, MethodAgentExec, sign("new", future), future); e != nil {
		t.Fatal(e)
	}
	if e := v.Consume("node-a", pub, MethodAgentExec, old, now); e == nil {
		t.Fatal("expired nonce reused after cache pruning and clock rewind")
	}
}

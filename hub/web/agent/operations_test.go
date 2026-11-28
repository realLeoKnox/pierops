package agent

import (
	"context"
	"crypto/ed25519"
	"testing"
	"time"

	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

func testSigningKeyPair(seedByte byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	var seed [ed25519.SeedSize]byte
	for i := range seed {
		seed[i] = seedByte + byte(i)
	}
	priv := ed25519.NewKeyFromSeed(seed[:])
	return priv.Public().(ed25519.PublicKey), priv
}

func TestControlPolicyRefusesOlderWrongKeyAndWrongNode(t *testing.T) {
	t.Cleanup(ConfigureMachineAuthorization(unitMachineAuthorization{}))
	pub, priv := testSigningKeyPair(1)
	if err := SetSigningKey(priv); err != nil {
		t.Fatal(err)
	}
	keyID := v2.PublicKeyID(pub)
	otherPub, _ := testSigningKeyPair(2)

	node := "policy-test-node"
	KeepAlivePresence(node, 1, time.Minute)
	defer DeleteLatestReport(node)
	RecordReport(v2.Report{UUID: node, UpdatedAt: time.Now()})
	if CanControl(node, access.FileRead) {
		t.Fatal("old Agent without ControlPolicy allowed")
	}
	// Legacy M2 HMAC Agent (policy version 2) must be rejected.
	RecordReport(v2.Report{UUID: node, UpdatedAt: time.Now(), ControlPolicy: &v2.ControlPolicy{Epoch: "00112233445566778899aabbccddeeff", Version: 2, Node: node, Capabilities: []string{access.FileRead}}})
	if CanControl(node, access.FileRead) {
		t.Fatal("legacy policy v2 Agent allowed")
	}
	// Wrong node UUID must be rejected.
	RecordReport(v2.Report{UUID: node, UpdatedAt: time.Now(), ControlPolicy: &v2.ControlPolicy{Epoch: "00112233445566778899aabbccddeeff", Version: v2.ControlPolicyVersion, Node: "wrong-node", KeyID: keyID, Capabilities: []string{access.FileRead}}})
	if CanControl(node, access.FileRead) {
		t.Fatal("wrong node allowed")
	}
	// Mismatched pinned Hub public key ID must be rejected.
	RecordReport(v2.Report{UUID: node, UpdatedAt: time.Now(), ControlPolicy: &v2.ControlPolicy{Epoch: "00112233445566778899aabbccddeeff", Version: v2.ControlPolicyVersion, Node: node, KeyID: v2.PublicKeyID(otherPub), Capabilities: []string{access.FileRead}}})
	if CanControl(node, access.FileRead) {
		t.Fatal("wrong Hub key ID allowed")
	}
	RecordReport(v2.Report{UUID: node, UpdatedAt: time.Now(), ControlPolicy: &v2.ControlPolicy{Epoch: "00112233445566778899aabbccddeeff", Version: v2.ControlPolicyVersion, Node: node, KeyID: keyID, Capabilities: []string{access.FileRead}}})
	if !CanControl(node, access.FileRead) || CanControl(node, access.FileWrite) {
		t.Fatal("local read/write capability not enforced")
	}
	ClearControlPolicy(node)
	if CanControl(node, access.FileRead) {
		t.Fatal("reconnect retained old policy")
	}
	if DispatchV2Event(node, v2.MethodAgentExec, v2.ExecParams{TaskID: "unsigned", Command: "printf ok"}) {
		t.Fatal("generic unsigned dispatch allowed")
	}
}

func TestControlQueueRechecksRevocationCancellationAndKeyRotation(t *testing.T) {
	t.Cleanup(ConfigureMachineAuthorization(unitMachineAuthorization{}))
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:control-ticket-test?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()

	pub, priv := testSigningKeyPair(11)
	if err := SetSigningKey(priv); err != nil {
		t.Fatal(err)
	}
	keyID := v2.PublicKeyID(pub)

	node := "queued-test-node"
	token := "test-only-node-token-000000000"
	db.Create(&models.Client{UUID: node, Token: token})
	db.Create(&models.User{UUID: "queued-user", Username: "queue-operator", AccessRole: access.Operator, Passwd: "unused"})
	db.Create(&models.Session{UUID: "queued-user", Session: "queue-test-session", Expires: time.Now().Add(time.Hour)})
	grant := models.AccessGrant{UserUUID: "queued-user", ClientUUID: node, Action: access.FileRead}
	db.Create(&grant)
	MarkV2Client(node)
	KeepAlivePresence(node, 1, time.Minute)
	RecordReport(v2.Report{UUID: node, UpdatedAt: time.Now(), ControlPolicy: &v2.ControlPolicy{Epoch: "00112233445566778899aabbccddeeff", Version: v2.ControlPolicyVersion, Node: node, KeyID: keyID, Capabilities: []string{access.FileRead}}})
	defer func() { DeleteLatestReport(node); v2EventMu.Lock(); delete(v2EventQueues, node); v2EventMu.Unlock() }()
	ctx := rpc.NewContextWithMeta(context.Background(), &rpc.ContextMeta{Principal: rpc.NewUserPrincipal("queued-user"), SessionToken: "queue-test-session"})
	prepare := func(id string) *PreparedOperation {
		p, e := PrepareOperation(ctx, node, v2.MethodAgentFile, v2.FileOperation{UUID: node, RequestID: id, Op: "stat", Args: map[string]any{"path": "/srv/work/file"}})
		if e != nil {
			t.Fatal(e)
		}
		if !p.Dispatch() {
			t.Fatal("queue dispatch failed")
		}
		return p
	}
	first := prepare("file-a")
	events := TakeV2Events(node, nil, 0)
	if len(events) != 1 {
		t.Fatalf("queued events %d", len(events))
	}
	if _, err := v2.VerifyOperation(node, pub, events[0].Method, events[0].Params, time.Now(), 0); err != nil {
		t.Fatal(err)
	}
	first.CancelQueued()
	if len(TakeV2Events(node, nil, 0)) != 0 {
		t.Fatal("canceled queue entry delivered")
	}
	prepare("file-b")
	db.Delete(&grant)
	if len(TakeV2Events(node, nil, 0)) != 0 {
		t.Fatal("revoked queued operation delivered")
	}
	db.Create(&grant)
	if len(TakeV2Events(node, nil, 0)) != 0 {
		t.Fatal("revoked queue entry returned after regrant")
	}
	prepare("file-c")
	_, rotatedPriv := testSigningKeyPair(22)
	if err := SetSigningKey(rotatedPriv); err != nil {
		t.Fatal(err)
	}
	if len(TakeV2Events(node, nil, 0)) != 0 {
		t.Fatal("old-key ticket delivered after signing key rotation")
	}
}

type unitMachineAuthorization struct{}

func (unitMachineAuthorization) CanControl(string) bool { return true }
func (unitMachineAuthorization) WithControl(_ context.Context, _ string, fn func() error) error {
	return fn()
}

func TestControlFailsClosedWithoutMachineAuthorization(t *testing.T) {
	t.Cleanup(ConfigureMachineAuthorization(nil))
	pub, key := testSigningKeyPair(99)
	if err := SetSigningKey(key); err != nil {
		t.Fatal(err)
	}
	node := "no-machine-transport"
	KeepAlivePresence(node, 1, time.Minute)
	defer DeleteLatestReport(node)
	RecordReport(v2.Report{UUID: node, UpdatedAt: time.Now(), ControlPolicy: &v2.ControlPolicy{Version: v2.ControlPolicyVersion, Node: node, Epoch: "00112233445566778899aabbccddeeff", KeyID: v2.PublicKeyID(pub), Capabilities: []string{access.FileRead}}})
	if CanControl(node, access.FileRead) {
		t.Fatal("capability report alone bypassed machine transport authentication")
	}
}

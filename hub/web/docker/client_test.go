package docker

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
)

func TestDockerReadCallAuthorizedAndRejectsWriteOps(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:pierops_docker_relay_test?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()

	var seed [ed25519.SeedSize]byte
	for i := range seed {
		seed[i] = byte(33 + i)
	}
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)
	if err := agent_runtime.SetSigningKey(priv); err != nil {
		t.Fatal(err)
	}

	node := "docker-test-node"
	db.Where("1 = 1").Delete(&models.AccessGrant{})
	db.Where("uuid = ?", node).Delete(&models.Client{})
	db.Where("uuid IN ?", []string{"docker-viewer", "docker-denied"}).Delete(&models.User{})
	db.Where("uuid IN ?", []string{"docker-viewer", "docker-denied"}).Delete(&models.Session{})

	db.Create(&models.Client{UUID: node, Token: "docker-node-token-00000000"})
	db.Create(&models.User{UUID: "docker-viewer", Username: "docker-viewer", AccessRole: access.Viewer, Passwd: "unused"})
	db.Create(&models.Session{UUID: "docker-viewer", Session: "docker-viewer-sess", Expires: time.Now().Add(time.Hour)})
	db.Create(&models.AccessGrant{UserUUID: "docker-viewer", ClientUUID: node, Action: access.DockerRead})

	db.Create(&models.User{UUID: "docker-denied", Username: "docker-denied", AccessRole: access.Viewer, Passwd: "unused"})
	db.Create(&models.Session{UUID: "docker-denied", Session: "docker-denied-sess", Expires: time.Now().Add(time.Hour)})

	agent_runtime.MarkV2Client(node)
	agent_runtime.KeepAlivePresence(node, 1, time.Minute)
	agent_runtime.RecordReport(v2.Report{
		UUID:      node,
		UpdatedAt: time.Now(),
		ControlPolicy: &v2.ControlPolicy{
			Epoch:        "00112233445566778899aabbccddeeff",
			Version:      v2.ControlPolicyVersion,
			Node:         node,
			KeyID:        v2.PublicKeyID(pub),
			Capabilities: []string{access.DockerRead},
		},
	})
	defer agent_runtime.DeleteLatestReport(node)

	viewerCtx := rpc.NewContextWithMeta(context.Background(), &rpc.ContextMeta{
		Principal:    rpc.NewUserPrincipal("docker-viewer"),
		SessionToken: "docker-viewer-sess",
	})
	deniedCtx := rpc.NewContextWithMeta(context.Background(), &rpc.ContextMeta{
		Principal:    rpc.NewUserPrincipal("docker-denied"),
		SessionToken: "docker-denied-sess",
	})

	// Write operations must be rejected before dispatch.
	if _, err := Call(viewerCtx, node, "stop", map[string]any{"id": "abc"}); err == nil {
		t.Fatal("write docker operation was allowed")
	}

	// Unauthorized user without docker.read grant must be rejected.
	if _, err := Call(deniedCtx, node, "info", nil); err == nil {
		t.Fatal("unauthorized user allowed to call docker.read")
	}

	// Authorized viewer round-trip with Ed25519 ticket verification.
	done := make(chan error, 1)
	var got json.RawMessage
	go func() {
		var err error
		got, err = Call(viewerCtx, node, "info", nil)
		done <- err
	}()

	var dispatched v2.Event
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		events := agent_runtime.TakeV2Events(node, nil, 1)
		if len(events) > 0 {
			dispatched = events[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if dispatched.Method != v2.MethodAgentDocker {
		t.Fatalf("expected %s event, got %q", v2.MethodAgentDocker, dispatched.Method)
	}
	if _, err := v2.VerifyOperation(node, pub, dispatched.Method, dispatched.Params, time.Now(), 0); err != nil {
		t.Fatalf("dispatched docker operation failed Ed25519 ticket verification: %v", err)
	}
	op, ok := dispatched.Params.(v2.DockerOperation)
	if !ok {
		t.Fatalf("unexpected params type %T", dispatched.Params)
	}
	if !Resolve(v2.DockerResult{
		UUID:      node,
		RequestID: op.RequestID,
		OK:        true,
		Result:    json.RawMessage(`{"engine_version":"29.9.3"}`),
	}) {
		t.Fatal("Resolve returned false")
	}
	if err := <-done; err != nil {
		t.Fatalf("Call failed: %v", err)
	}
	if string(got) != `{"engine_version":"29.9.3"}` {
		t.Fatalf("unexpected result: %s", string(got))
	}
}

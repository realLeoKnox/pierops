package agent_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/docker"
	"github.com/komari-monitor/komari/web/fabric"
	"github.com/komari-monitor/komari/web/filemanager"
)

type relayMachine struct{}

func (relayMachine) CanControl(string) bool                                         { return true }
func (relayMachine) WithControl(_ context.Context, _ string, fn func() error) error { return fn() }

func TestRelayAuditsAndCancellation(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:relay-audit?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	t.Cleanup(agent.ConfigureMachineAuthorization(relayMachine{}))
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.SetSigningKey(key); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, action, op, outcome, state string }{
		{"file", access.FileWrite, "mkdir", "ok", "agent_ok"},
		{"docker", access.DockerRead, "inspect", "error", "negative_reply"},
		{"fabric", access.NetworkRead, "discover", "error", "negative_reply"},
		{"invalid", access.FileWrite, "mkdir", "error", "invalid_reply"},
		{"cancel", access.FileWrite, "mkdir", "error", "unconfirmed"},
		{"revoked", access.FileWrite, "mkdir", "error", "unconfirmed"},
		{"timeout", access.FileWrite, "mkdir", "timeout", "unconfirmed"},
		{"before", access.FileWrite, "mkdir", "error", "not_dispatched"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := "relay-" + tc.name
			if err := db.Create(&models.Client{UUID: node, Token: "test-only-relay-" + node}).Error; err != nil {
				t.Fatal(err)
			}
			defer db.Where("uuid = ?", node).Delete(&models.Client{})
			defer db.Where("client_uuid = ?", node).Delete(&models.OperationAudit{})
			agent.MarkV2Client(node)
			agent.KeepAlivePresence(node, 1, time.Minute)
			agent.RecordReport(v2.Report{UUID: node, UpdatedAt: time.Now(), ControlPolicy: &v2.ControlPolicy{
				Version: v2.ControlPolicyVersion, Epoch: "00112233445566778899aabbccddeeff", Node: node, KeyID: v2.PublicKeyID(pub), Capabilities: []string{tc.action},
			}})
			defer agent.DeleteLatestReport(node)
			base, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ctx := rpc.NewContextWithMeta(base, &rpc.ContextMeta{Principal: &rpc.Principal{Type: rpc.PrincipalInternal}})
			if tc.name == "before" {
				cancel()
			}
			done := make(chan error, 1)
			const marker = "private-fixture"
			go func() {
				var callErr error
				switch tc.action {
				case access.DockerRead:
					_, callErr = docker.Call(ctx, node, tc.op, map[string]any{"id": marker})
				case access.NetworkRead:
					_, callErr = fabric.Call(ctx, node, tc.op, nil)
				default:
					timeout := 4 * time.Second
					if tc.name == "timeout" {
						timeout = 20 * time.Millisecond
					}
					_, callErr = filemanager.Call(ctx, node, tc.op, map[string]any{"path": "/" + marker}, filemanager.CallOptions{Timeout: timeout})
				}
				done <- callErr
			}()
			if tc.name != "before" && tc.name != "timeout" {
				var events []v2.Event
				for len(events) == 0 && ctx.Err() == nil {
					events = agent.TakeV2Events(node, nil, 1)
					if len(events) == 0 {
						time.Sleep(time.Millisecond)
					}
				}
				if len(events) != 1 {
					t.Fatal("missing dispatch")
				}
				ev := events[0]
				if _, err := v2.VerifyOperation(node, pub, ev.Method, ev.Params, time.Now(), 0); err != nil {
					t.Fatal(err)
				}
				switch op := ev.Params.(type) {
				case v2.DockerOperation:
					if !docker.Resolve(v2.DockerResult{UUID: node, RequestID: op.RequestID, Error: marker}) {
						t.Fatal("docker reply")
					}
				case v2.FabricOperation:
					if !fabric.Resolve(v2.FabricResult{UUID: node, RequestID: op.RequestID, Error: marker}) {
						t.Fatal("fabric reply")
					}
				case v2.FileOperation:
					result := v2.FileResult{UUID: node, RequestID: op.RequestID, OK: true, Result: json.RawMessage(`{"created":true}`)}
					switch tc.name {
					case "cancel":
						cancel()
					case "revoked":
						filemanager.CancelNode(node)
						if filemanager.Resolve(result) {
							t.Fatal("late reply accepted")
						}
					default:
						if tc.name == "invalid" {
							result.Result = nil
						}
						if !filemanager.Resolve(result) {
							t.Fatal("file reply")
						}
					}
				default:
					t.Fatal("unexpected operation")
				}
			}
			err := <-done
			if (err == nil) != (tc.outcome == "ok") {
				t.Fatalf("unexpected result %v", err)
			}
			if (tc.name == "before" || tc.name == "cancel") && !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation: %v", err)
			}
			if tc.name == "timeout" && !errors.Is(err, filemanager.ErrTimeout) {
				t.Fatalf("lost timeout: %v", err)
			}
			if len(agent.TakeV2Events(node, nil, 1)) != 0 {
				t.Fatal("stale dispatch")
			}
			var rows []models.OperationAudit
			if err := db.Where("client_uuid = ? AND action = ?", node, tc.action).Order("id").Find(&rows).Error; err != nil {
				t.Fatal(err)
			}
			if len(rows) != 2 || rows[0].Outcome != "allowed" || rows[1].Actor != "internal" || rows[1].Outcome != tc.outcome ||
				!strings.HasPrefix(rows[1].Reason, "op="+tc.op+" state="+tc.state+" duration_ms=") ||
				strings.Contains(rows[1].Reason+rows[1].Details, marker) {
				t.Fatal("missing, incorrect or unsanitized audit")
			}
		})
	}
}

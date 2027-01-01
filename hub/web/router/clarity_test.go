//go:build claritybrowser

package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/internal/config"
	fabric "github.com/komari-monitor/komari/internal/fabric"
	"github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/internal/metricstore"
	"github.com/komari-monitor/komari/internal/pki"
)

// Replay actual handler responses in the browser without a listener, cookies or disk fixtures.
// Run alone in a fresh test process for deterministic in-memory state.
func TestClarityBrowserContract(t *testing.T) {
	r := operationRouter(t)
	old, _ := config.GetAs[string](metricstore.MetricDBDSNKey, "")
	if err := config.Set(metricstore.MetricDBDSNKey, filepath.Join(t.TempDir(), "metrics.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = metricstore.CloseStoreContext(context.Background())
		_ = config.Set(metricstore.MetricDBDSNKey, old)
	})
	if err := metricstore.InitializeStore(); err != nil {
		t.Fatal(err)
	}
	db := dbcore.GetDBInstance()
	pk, err := pki.NewService(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := machine.New(db, pk, filepath.Join(t.TempDir(), "identity"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { machine.SetDefault(nil); svc.Close() })
	if err = svc.ConfigureEnrollment(nil); err != nil {
		t.Fatal(err)
	}
	machine.SetDefault(svc)
	store, err := fabric.Default()
	if err != nil {
		t.Fatal(err)
	}
	network, err := store.CreateNetwork("clarity", "10.93.0.0/24", "pf93", 51893)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.AllocateNodeIP(network.ID, "node-a", ""); err != nil {
		t.Fatal(err)
	}
	network, err = store.GetNetwork(network.ID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.SaveSnapshot(t.Context(), network.ID, network.Revision, "owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	const base = "/api/admin/"
	prefix := fmt.Sprintf("fabric/networks/%d/", network.ID)
	paths := []string{"/api/me", "/api/public", "/api/version"}
	for _, path := range []string{
		"dashboard/summary", "2fa/status", "session/get", "access/users", "access/users/operator",
		"fabric/networks", "fabric/overview", "identity/nodes?page=0", "enrollment/grants",
		"audit/events?limit=30&offset=0&", "audit/recordings?limit=30&offset=0&",
	} {
		paths = append(paths, base+path)
	}
	for _, path := range []string{"allocations", "acls", "plan", "alerts", "patrol", "snapshots", fmt.Sprintf("snapshots/%d", snap.ID)} {
		paths = append(paths, base+prefix+path)
	}
	responses := map[string]json.RawMessage{}
	for _, path := range paths {
		w := roleRequest(r, "owner", "GET", path, nil)
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) || bytes.Contains(w.Body.Bytes(), []byte("test-session-")) || bytes.Contains(w.Body.Bytes(), []byte("test-only")) {
			t.Fatalf("invalid contract %s (%d)", path, w.Code)
		}
		responses[path] = w.Body.Bytes()
	}
	input, err := json.Marshal(responses)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../../scripts/test-clarity-contract.mjs")
	cmd.Stdin = bytes.NewReader(input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser contract: %v, %s", err, out)
	}
}

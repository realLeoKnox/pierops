package nethelper

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

type inspectMock struct {
	mockBackend
	reads int
}

func (b *inspectMock) inspectInterface(context.Context, string) (v2.ManagedInspection, error) {
	b.reads++
	return v2.ManagedInspection{}, nil
}

func TestSignedManagedInspection(t *testing.T) {
	_, priv, pub := fixtureHubKeys(91)
	p := Policy{NodeUUID: "node-a", HubPublicKey: pub, StateDir: t.TempDir(), AllowedCIDRs: []string{"10.66.0.0/16"}, AllowedInterfaces: []string{"pf0"}}
	b := &inspectMock{}
	m, err := NewManager(p, b)
	if err != nil {
		t.Fatal(err)
	}
	server, err := NewServer(p, m)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(op, iface string) v2.FabricOperation {
		signed, err := v2.SignOperation("node-a", "00112233445566778899aabbccddeeff", "owner", priv, v2.MethodAgentFabric, v2.FabricOperation{UUID: "node-a", RequestID: "inspection-1", Op: op, Args: map[string]any{"interface": iface}}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return signed.(v2.FabricOperation)
	}
	run := func(op v2.FabricOperation) bool { return server.HandleOperation(context.Background(), op).OK }
	if run(sign("inspect_managed", "pf0")) {
		t.Fatal("enabled by default")
	}
	m.policy.AllowInspection = true
	server.policy.AllowInspection = true
	if run(sign("status", "pf0")) || run(sign("inspect_managed", "pf0")) {
		t.Fatal("unmanaged interface or general read permitted")
	}
	st := InterfaceState{Interface: "pf0", Managed: true, Status: StateCommitted, Committed: &InterfaceSpec{Interface: "pf0", Revision: 3}}
	if err := m.saveStateLocked(st); err != nil {
		t.Fatal(err)
	}
	tampered := sign("inspect_managed", "pf1")
	tampered.Args["interface"] = "pf0"
	if run(tampered) || run(sign("inspect_managed", "pf1")) || b.reads != 0 {
		t.Fatal("ticket or allowlist bypass")
	}
	op := sign("inspect_managed", "pf0")
	if !run(op) || run(op) || b.reads != 1 || len(b.calls) != 0 {
		t.Fatal("expected one read and no writes")
	}
	st.Status = StateQuarantined
	if err := m.saveStateLocked(st); err != nil {
		t.Fatal(err)
	}
	if run(sign("inspect_managed", "pf0")) {
		t.Fatal("quarantined state")
	}
}

func TestInspectionSanitization(t *testing.T) {
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	row := key + "\t10.66.0.1/32 10.66.0.2/32"
	peers, err := parseInspectionPeers(row)
	if err != nil || len(peers) != 1 || len(peers[0].AllowedIPs) != 2 || peers[0].Fingerprint == key {
		t.Fatal("invalid projection")
	}
	for _, bad := range []string{row + "\n" + row, key, key + " bad", "invalid (none)"} {
		if _, err := parseInspectionPeers(bad); err == nil {
			t.Fatal("invalid row accepted")
		}
	}
	if forwardPolicy(`{"nftables":[{"chain":{"family":"ip","table":"filter","name":"FORWARD","hook":"forward","policy":"drop"}}]}`) != "drop" || forwardPolicy("{}") != "unknown" {
		t.Fatal("forward policy")
	}
}

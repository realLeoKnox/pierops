package server

import (
	"encoding/json"
	"testing"

	pkg_flags "github.com/komari-monitor/komari-agent/cmd/flags"
	"github.com/komari-monitor/komari-agent/internal/wireguard"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

func TestExecuteFabricOperationPolicyAndFailClosed(t *testing.T) {
	orig := *pkg_flags.GlobalConfig
	defer func() { *pkg_flags.GlobalConfig = orig }()

	pkg_flags.GlobalConfig.DisableWebSsh = false
	pkg_flags.GlobalConfig.EnableNetworkRead = false
	pkg_flags.GlobalConfig.EnableNetworkWrite = false
	pkg_flags.GlobalConfig.EnableNetworkKeyRotate = false

	res := executeFabricOperation(v2.FabricOperation{UUID: "node-a", RequestID: "fab-1", Op: "discover"})
	if res.OK || res.Error == "" {
		t.Fatalf("expected disabled policy rejection, got %+v", res)
	}

	pkg_flags.GlobalConfig.EnableNetworkRead = true
	// Write and rotate_key ops must still be rejected when their switches are false.
	for _, writeOp := range []string{"keygen", "stage", "apply", "commit", "rollback", "rotate_key"} {
		res = executeFabricOperation(v2.FabricOperation{UUID: "node-a", RequestID: "fab-w", Op: writeOp})
		if res.OK || res.Error == "" {
			t.Fatalf("expected op %q rejected when local write/rotate switch is false, got %+v", writeOp, res)
		}
	}
	for _, badOp := range []string{"set_peer", "flush_firewall", "shell", ""} {
		res = executeFabricOperation(v2.FabricOperation{UUID: "node-a", RequestID: "fab-bad", Op: badOp})
		if res.OK || res.Error == "" {
			t.Fatalf("expected forbidden op %q rejected, got %+v", badOp, res)
		}
	}

	pkg_flags.GlobalConfig.DisableWebSsh = true
	pkg_flags.GlobalConfig.EnableNetworkWrite = true
	for _, op := range []string{"discover", "inspect_managed", "keygen", "apply"} {
		res = executeFabricOperation(v2.FabricOperation{UUID: "node-a", RequestID: "fab-kill", Op: op})
		if res.OK || res.Error == "" {
			t.Fatalf("expected DisableWebSsh kill switch to reject %q, got %+v", op, res)
		}
	}

	pkg_flags.GlobalConfig.DisableWebSsh = false
	res = executeFabricOperation(v2.FabricOperation{UUID: "node-a", RequestID: "fab-ok", Op: "discover"})
	if !res.OK {
		t.Fatalf("expected read-only discovery to succeed, got error: %s", res.Error)
	}
	var report wireguard.DiscoveryReport
	if err := json.Unmarshal(res.Result, &report); err != nil {
		t.Fatalf("failed to decode DiscoveryReport: %v", err)
	}
	if !report.ReadOnly || report.Managed {
		t.Fatalf("expected read_only=true and managed=false, got %+v", report)
	}
}

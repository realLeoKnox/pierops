//go:build linux && integration

package nethelper

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

type netnsNode struct {
	name       string
	ns         string
	underlayIP string
	fabricIP   string
	sockPath   string
	stateDir   string
	cfgPath    string
	pubKey     string
	cmd        *exec.Cmd
	cancel     context.CancelFunc
}

func mustRun(t *testing.T, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("command failed: %s %v\noutput:\n%s\nerr: %v", name, args, out.String(), err)
	}
	return out.String()
}

func runNoFail(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

func startHelperInNetns(t *testing.T, helperBin string, n *netnsNode) {
	t.Helper()
	// Remove any stale socket left by a hard-killed previous helper so waiting
	// on os.Stat(n.sockPath) genuinely waits until the restarted helper has
	// finished RecoverExpired() + RestoreCommitted() and bound its new socket.
	_ = os.Remove(n.sockPath)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "ip", "netns", "exec", n.ns, helperBin, "--config", n.cfgPath)
	var logBuf bytes.Buffer
	cmd.Stdout = &logBuf
	cmd.Stderr = &logBuf
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("failed to start net-helper in %s: %v", n.ns, err)
	}
	n.cmd = cmd
	n.cancel = cancel
	for i := 0; i < 60; i++ {
		if _, err := os.Stat(n.sockPath); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("net-helper socket %s did not appear; logs:\n%s", n.sockPath, logBuf.String())
}

func stopHelper(n *netnsNode) {
	if n.cancel != nil {
		n.cancel()
	}
	if n.cmd != nil {
		_ = n.cmd.Wait()
	}
	n.cmd = nil
	n.cancel = nil
}

func sendSignedOp(t *testing.T, priv ed25519.PrivateKey, n *netnsNode, reqID, op string, args map[string]any) v2.FabricResult {
	t.Helper()
	signedAny, err := v2.SignOperation(n.name, "00112233445566778899aabbccddeeff", "p101-test", priv, v2.MethodAgentFabric, v2.FabricOperation{
		UUID:      n.name,
		RequestID: reqID,
		Op:        op,
		Args:      args,
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("SignOperation %s/%s failed: %v", n.name, op, err)
	}
	res, err := ForwardToHelper(context.Background(), n.sockPath, signedAny.(v2.FabricOperation))
	if err != nil {
		t.Fatalf("ForwardToHelper %s/%s failed: %v", n.name, op, err)
	}
	return res
}

func specArgs(t *testing.T, spec InterfaceSpec) map[string]any {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLinuxNetnsThreeNodeStarFabric(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires root (CAP_NET_ADMIN + ip netns)")
	}
	for _, bin := range []string{"ip", "wg", "nft", "ping"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("missing required binary %s: %v", bin, err)
		}
	}

	tmpDir, err := os.MkdirTemp("/tmp", "p101-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	// Build standalone pierops-net-helper binary.
	helperBin := filepath.Join(tmpDir, "pierops-net-helper")
	mustRun(t, "go", "build", "-o", helperBin, "../../cmd/net-helper")

	// Prepare isolated 3-node network namespaces + underlay bridge 198.18.250.0/24.
	const bridge = "br-p101"
	nodes := []*netnsNode{
		{name: "hub-1", ns: "p101-hub", underlayIP: "198.18.250.1", fabricIP: "10.66.0.1"},
		{name: "sp-1", ns: "p101-sp1", underlayIP: "198.18.250.2", fabricIP: "10.66.0.2"},
		{name: "sp-2", ns: "p101-sp2", underlayIP: "198.18.250.3", fabricIP: "10.66.0.3"},
	}

	cleanupNetns := func() {
		for _, n := range nodes {
			stopHelper(n)
			_, _ = runNoFail("ip", "netns", "del", n.ns)
			_, _ = runNoFail("ip", "link", "del", "veth-"+n.name)
		}
		_, _ = runNoFail("ip", "link", "del", bridge)
	}
	cleanupNetns()
	t.Cleanup(cleanupNetns)

	mustRun(t, "ip", "link", "add", bridge, "type", "bridge")
	mustRun(t, "ip", "link", "set", bridge, "up")

	_, priv, pubEncoded := fixtureHubKeys(91)
	for _, n := range nodes {
		mustRun(t, "ip", "netns", "add", n.ns)
		mustRun(t, "ip", "netns", "exec", n.ns, "ip", "link", "set", "lo", "up")
		vethHost := "veth-" + n.name
		vethPeer := "eth0"
		mustRun(t, "ip", "link", "add", vethHost, "type", "veth", "peer", "name", vethPeer, "netns", n.ns)
		mustRun(t, "ip", "link", "set", vethHost, "master", bridge)
		mustRun(t, "ip", "link", "set", vethHost, "up")
		mustRun(t, "ip", "netns", "exec", n.ns, "ip", "addr", "add", n.underlayIP+"/24", "dev", vethPeer)
		mustRun(t, "ip", "netns", "exec", n.ns, "ip", "link", "set", vethPeer, "up")

		n.sockPath = filepath.Join(tmpDir, n.name+".sock")
		n.stateDir = filepath.Join(tmpDir, "state-"+n.name)
		n.cfgPath = filepath.Join(tmpDir, n.name+".json")
		pol := Policy{
			AllowInspection:   true,
			NodeUUID:          n.name,
			HubPublicKey:      pubEncoded,
			SocketPath:        n.sockPath,
			StateDir:          n.stateDir,
			AllowedInterfaces: []string{"pf0", "pf1"},
			AllowedCIDRs:      []string{"10.66.0.0/16"},
			MinRouteTable:     51800,
			MaxRouteTable:     51899,
			ConfirmTimeoutSec: 10,
			AllowedUIDs:       []int{0},
		}
		raw, _ := json.Marshal(pol)
		if err := os.WriteFile(n.cfgPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		startHelperInNetns(t, helperBin, n)
	}

	// Verify underlay connectivity before Fabric setup.
	mustRun(t, "ip", "netns", "exec", nodes[1].ns, "ping", "-c", "1", "-W", "2", nodes[0].underlayIP)

	// 1. Local X25519 keygen on all 3 nodes (0600 permissions, public key only).
	for i, n := range nodes {
		res := sendSignedOp(t, priv, n, fmt.Sprintf("kg-%d", i), "keygen", map[string]any{"interface": "pf0"})
		if !res.OK {
			t.Fatalf("keygen failed on %s: %s", n.name, res.Error)
		}
		var ki KeyInfo
		if err := json.Unmarshal(res.Result, &ki); err != nil || ki.PublicKey == "" {
			t.Fatalf("invalid keygen result on %s: %s", n.name, string(res.Result))
		}
		n.pubKey = ki.PublicKey
		stat, err := os.Stat(filepath.Join(n.stateDir, "keys", "pf0.key"))
		if err != nil || stat.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 key on %s, got err=%v", n.name, err)
		}
	}

	hub, sp1, sp2 := nodes[0], nodes[1], nodes[2]

	// 1b. Ownership protection: pre-existing WireGuard interface `pf1` (without PierOps
	//     ownership alias) MUST NOT be adopted, overwritten, or deleted by stage/apply/rollback.
	mustRun(t, "ip", "netns", "exec", sp2.ns, "ip", "link", "add", "dev", "pf1", "type", "wireguard")
	unmanagedSpec := InterfaceSpec{
		Interface:     "pf1",
		AddressCIDR:   "10.66.9.1/24",
		ListenPort:    51821,
		RouteTable:    51821,
		AllowedRoutes: []string{"10.66.9.0/24"},
		Revision:      1,
		OperationID:   "op-unmanaged-pf1",
	}
	if r := sendSignedOp(t, priv, sp2, "st-unmanaged", "stage", specArgs(t, unmanagedSpec)); r.OK {
		t.Fatal("stage unexpectedly succeeded on pre-existing unmanaged wireguard interface pf1")
	}
	if r := sendSignedOp(t, priv, sp2, "ap-unmanaged", "apply", specArgs(t, unmanagedSpec)); r.OK {
		t.Fatal("apply unexpectedly took over pre-existing unmanaged wireguard interface pf1")
	}
	if r := sendSignedOp(t, priv, sp2, "rb-unmanaged", "rollback", map[string]any{"interface": "pf1", "reason": "probe"}); r.OK {
		t.Fatal("rollback unexpectedly succeeded on unowned interface pf1")
	}
	// Verify pre-existing pf1 still exists in sp2 kernel untouched, then clean it up.
	mustRun(t, "ip", "netns", "exec", sp2.ns, "ip", "link", "show", "dev", "pf1")
	mustRun(t, "ip", "netns", "exec", sp2.ns, "ip", "link", "del", "dev", "pf1")

	applyAll := func(rev int64, hubACLs, sp1ACLs, sp2ACLs []ACLRuleSpec, includeSp2 bool) {
		hubPeers := []PeerSpec{{PublicKey: sp1.pubKey, AllowedIPs: []string{sp1.fabricIP + "/32"}}}
		if includeSp2 {
			hubPeers = append(hubPeers, PeerSpec{PublicKey: sp2.pubKey, AllowedIPs: []string{sp2.fabricIP + "/32"}})
		}
		specs := map[*netnsNode]InterfaceSpec{
			hub: {
				Interface:        "pf0",
				AddressCIDR:      hub.fabricIP + "/24",
				ListenPort:       51820,
				RouteTable:       51820,
				AllowedRoutes:    []string{"10.66.0.0/24"},
				Peers:            hubPeers,
				ACLRules:         hubACLs,
				EnableForwarding: true,
				Revision:         rev,
				OperationID:      fmt.Sprintf("op-r%d-hub", rev),
			},
			sp1: {
				Interface:     "pf0",
				AddressCIDR:   sp1.fabricIP + "/24",
				ListenPort:    51820,
				RouteTable:    51820,
				AllowedRoutes: []string{"10.66.0.0/24"},
				Peers: []PeerSpec{{
					PublicKey:              hub.pubKey,
					Endpoint:               hub.underlayIP + ":51820",
					AllowedIPs:             []string{"10.66.0.0/24"},
					PersistentKeepaliveSec: 25,
				}},
				ACLRules:    sp1ACLs,
				Revision:    rev,
				OperationID: fmt.Sprintf("op-r%d-sp1", rev),
			},
			sp2: {
				Interface:     "pf0",
				AddressCIDR:   sp2.fabricIP + "/24",
				ListenPort:    51820,
				RouteTable:    51820,
				AllowedRoutes: []string{"10.66.0.0/24"},
				Peers: []PeerSpec{{
					PublicKey:              hub.pubKey,
					Endpoint:               hub.underlayIP + ":51820",
					AllowedIPs:             []string{"10.66.0.0/24"},
					PersistentKeepaliveSec: 25,
				}},
				ACLRules:    sp2ACLs,
				Revision:    rev,
				OperationID: fmt.Sprintf("op-r%d-sp2", rev),
			},
		}
		for _, n := range nodes {
			s := specs[n]
			if r := sendSignedOp(t, priv, n, fmt.Sprintf("st-%d-%s", rev, n.name), "stage", specArgs(t, s)); !r.OK {
				t.Fatalf("stage r%d failed on %s: %s", rev, n.name, r.Error)
			}
		}
		for _, n := range nodes {
			s := specs[n]
			if r := sendSignedOp(t, priv, n, fmt.Sprintf("ap-%d-%s", rev, n.name), "apply", specArgs(t, s)); !r.OK {
				t.Fatalf("apply r%d failed on %s: %s", rev, n.name, r.Error)
			}
		}
		for _, n := range nodes {
			s := specs[n]
			if r := sendSignedOp(t, priv, n, fmt.Sprintf("cm-%d-%s", rev, n.name), "commit", map[string]any{"interface": "pf0", "operation_id": s.OperationID}); !r.OK {
				t.Fatalf("commit r%d failed on %s: %s", rev, n.name, r.Error)
			}
		}
	}

	// 2. Apply rev=1 with empty ACLs (default deny) and verify policy routing + no main-table pollution.
	applyAll(1, nil, nil, nil, true)

	checkInspection := func(rev int64, count int) {
		t.Helper()
		r := sendSignedOp(t, priv, hub, fmt.Sprintf("inspect-%d", rev), "inspect_managed", map[string]any{"interface": "pf0"})
		var obs v2.ManagedInspection
		if !r.OK || json.Unmarshal(r.Result, &obs) != nil || obs.CommittedRevision != rev || obs.Fingerprint != v2.WireGuardFingerprint(hub.pubKey) || len(obs.Peers) != count || obs.Forwarding == nil || !*obs.Forwarding {
			t.Fatalf("managed inspection rev %d failed: %s", rev, r.Error)
		}
		if count == 1 && (obs.Peers[0].Fingerprint != v2.WireGuardFingerprint(sp1.pubKey) || len(obs.Peers[0].AllowedIPs) != 1 || obs.Peers[0].AllowedIPs[0] != sp1.fabricIP+"/32") {
			t.Fatal("unexpected remaining peer after revocation")
		}
	}
	checkInspection(1, 2)
	mainRoutes := mustRun(t, "ip", "netns", "exec", hub.ns, "ip", "route", "show", "table", "main")
	if strings.Contains(mainRoutes, "10.66.0.0/24") {
		t.Fatalf("main routing table was polluted by Fabric subnet:\n%s", mainRoutes)
	}
	rulesOut := mustRun(t, "ip", "netns", "exec", hub.ns, "ip", "rule", "show")
	if !strings.Contains(rulesOut, "51820") {
		t.Fatalf("dedicated policy rule for table 51820 missing:\n%s", rulesOut)
	}
	tblOut := mustRun(t, "ip", "netns", "exec", hub.ns, "ip", "route", "show", "table", "51820")
	if !strings.Contains(tblOut, "10.66.0.0/24 dev pf0") {
		t.Fatalf("table 51820 missing Fabric route:\n%s", tblOut)
	}
	// Default-deny MUST block ICMP when no ACL is present.
	if _, err := runNoFail("ip", "netns", "exec", sp1.ns, "ping", "-c", "1", "-W", "1", hub.fabricIP); err == nil {
		t.Fatal("default-deny failed: ICMP sp1->hub succeeded with empty ACL")
	}

	// 3. Apply rev=2 with explicit ICMP + TCP 18080 + UDP 18081 ACLs; verify real WG handshake + forwarding.
	allowAll := []ACLRuleSpec{
		{SrcCIDR: sp1.fabricIP + "/32", DstCIDR: hub.fabricIP + "/32", Protocol: "icmp"},
		{SrcCIDR: sp1.fabricIP + "/32", DstCIDR: sp2.fabricIP + "/32", Protocol: "icmp"},
		{SrcCIDR: sp1.fabricIP + "/32", DstCIDR: sp2.fabricIP + "/32", Protocol: "tcp", Ports: []int{18080}},
		{SrcCIDR: sp1.fabricIP + "/32", DstCIDR: sp2.fabricIP + "/32", Protocol: "udp", Ports: []int{18081}},
	}
	applyAll(2, allowAll, nil, allowAll[1:], true)

	mustRun(t, "ip", "netns", "exec", sp1.ns, "ping", "-c", "2", "-W", "2", hub.fabricIP)
	mustRun(t, "ip", "netns", "exec", sp1.ns, "ping", "-c", "2", "-W", "2", sp2.fabricIP)

	// Confirm real WireGuard handshakes occurred on hub.
	hsOut := mustRun(t, "ip", "netns", "exec", hub.ns, "wg", "show", "pf0", "latest-handshakes")
	t.Logf("Hub WireGuard handshakes:\n%s", hsOut)
	if !strings.Contains(hsOut, sp1.pubKey) || !strings.Contains(hsOut, sp2.pubKey) {
		t.Fatalf("expected both spokes in hub wg handshakes:\n%s", hsOut)
	}

	// Verify TCP 18080 allowed vs TCP 18082 blocked between sp1 and sp2 via hub.
	tcpAllowedCmd := exec.Command("ip", "netns", "exec", sp2.ns, "python3", "-c",
		"import socket; s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind(('10.66.0.3',18080)); s.listen(1); c,_=s.accept(); c.sendall(b'ok'); c.close(); s.close()")
	if err := tcpAllowedCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tcpAllowedCmd.Process.Kill() }()
	time.Sleep(250 * time.Millisecond)
	tcpClientOut := mustRun(t, "ip", "netns", "exec", sp1.ns, "python3", "-c",
		"import socket; s=socket.create_connection(('10.66.0.3',18080), timeout=3); print(s.recv(8).decode()); s.close()")
	if strings.TrimSpace(tcpClientOut) != "ok" {
		t.Fatalf("expected TCP 18080 ok, got %q", tcpClientOut)
	}
	_ = tcpAllowedCmd.Wait()

	// Start a persistent live TCP listener on 10.66.0.3:18082 inside sp2 to eliminate
	// false-positive ECONNREFUSED and test ACL deny -> allow -> revoke -> re-authorize.
	tcp18082Cmd := exec.Command("ip", "netns", "exec", sp2.ns, "python3", "-c",
		"import socket; s=socket.socket(); s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1); s.bind(('10.66.0.3',18082)); s.listen(8)\nwhile True:\n c,_=s.accept(); c.sendall(b'ok-18082'); c.close()")
	if err := tcp18082Cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tcp18082Cmd.Process.Kill() }()
	time.Sleep(250 * time.Millisecond)
	// Confirm locally inside sp2 (via loopback, not pf0) that 10.66.0.3:18082 is actively listening.
	localCheck := mustRun(t, "ip", "netns", "exec", sp2.ns, "python3", "-c",
		"import socket; s=socket.create_connection(('10.66.0.3',18082), timeout=2); print(s.recv(16).decode()); s.close()")
	if strings.TrimSpace(localCheck) != "ok-18082" {
		t.Fatalf("expected live local TCP 18082 listener on sp2, got %q", localCheck)
	}

	// (a) Unauthorized port: TCP 18082 is actively listening, yet sp1->sp2 MUST be dropped by ACL!
	if _, err := runNoFail("ip", "netns", "exec", sp1.ns, "python3", "-c",
		"import socket; socket.create_connection(('10.66.0.3',18082), timeout=1.5)"); err == nil {
		t.Fatal("blocked TCP port 18082 unexpectedly connected despite missing ACL")
	}

	// Verify UDP 18081 allowed between sp1 and sp2 via hub.
	udpSrvCmd := exec.Command("ip", "netns", "exec", sp2.ns, "python3", "-c",
		"import socket; s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); s.bind(('10.66.0.3',18081)); data,addr=s.recvfrom(64); s.sendto(b'pong',addr); s.close()")
	if err := udpSrvCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = udpSrvCmd.Process.Kill() }()
	time.Sleep(250 * time.Millisecond)
	udpOut := mustRun(t, "ip", "netns", "exec", sp1.ns, "python3", "-c",
		"import socket; s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); s.settimeout(3); s.sendto(b'ping',('10.66.0.3',18081)); print(s.recvfrom(64)[0].decode()); s.close()")
	if strings.TrimSpace(udpOut) != "pong" {
		t.Fatalf("expected UDP 18081 pong, got %q", udpOut)
	}
	_ = udpSrvCmd.Wait()

	// (b) Authorize TCP 18082 (rev=3) -> live listener MUST now be reachable.
	allowWith18082 := append([]ACLRuleSpec{}, allowAll...)
	allowWith18082 = append(allowWith18082, ACLRuleSpec{
		SrcCIDR: sp1.fabricIP + "/32", DstCIDR: sp2.fabricIP + "/32", Protocol: "tcp", Ports: []int{18082},
	})
	applyAll(3, allowWith18082, nil, allowWith18082[1:], true)
	tcp18082Allow1 := mustRun(t, "ip", "netns", "exec", sp1.ns, "python3", "-c",
		"import socket; s=socket.create_connection(('10.66.0.3',18082), timeout=3); print(s.recv(16).decode()); s.close()")
	if strings.TrimSpace(tcp18082Allow1) != "ok-18082" {
		t.Fatalf("expected TCP 18082 ok-18082 after ACL allow, got %q", tcp18082Allow1)
	}

	// (c) Revoke TCP 18082 from ACL (rev=4) while listener stays up -> new connections MUST be dropped again.
	applyAll(4, allowAll, nil, allowAll[1:], true)
	if _, err := runNoFail("ip", "netns", "exec", sp1.ns, "python3", "-c",
		"import socket; socket.create_connection(('10.66.0.3',18082), timeout=1.5)"); err == nil {
		t.Fatal("revoked TCP port 18082 unexpectedly remained reachable")
	}

	// (d) Re-authorize TCP 18082 (rev=5) -> live listener MUST be reachable again.
	applyAll(5, allowWith18082, nil, allowWith18082[1:], true)
	tcp18082Allow2 := mustRun(t, "ip", "netns", "exec", sp1.ns, "python3", "-c",
		"import socket; s=socket.create_connection(('10.66.0.3',18082), timeout=3); print(s.recv(16).decode()); s.close()")
	if strings.TrimSpace(tcp18082Allow2) != "ok-18082" {
		t.Fatalf("expected TCP 18082 ok-18082 after ACL re-authorization, got %q", tcp18082Allow2)
	}

	// 4. Peer revocation: remove sp2 from hub (rev=6) -> verify sp2 removed and sp1->sp2 ICMP blocked.
	applyAll(6, allowAll, nil, allowAll[1:], false)
	checkInspection(6, 1)
	hubPeersAfterRevoke := mustRun(t, "ip", "netns", "exec", hub.ns, "wg", "show", "pf0", "peers")
	if strings.Contains(hubPeersAfterRevoke, sp2.pubKey) {
		t.Fatalf("revoked peer sp2 still present on hub:\n%s", hubPeersAfterRevoke)
	}
	if _, err := runNoFail("ip", "netns", "exec", sp1.ns, "ping", "-c", "1", "-W", "1", sp2.fabricIP); err == nil {
		t.Fatal("revoked peer sp2 remained reachable after revocation")
	}

	// 5. Key rotation on sp1 + re-apply rev=7 -> verify new handshake & ICMP pass.
	rotRes := sendSignedOp(t, priv, sp1, "rot-sp1", "rotate_key", map[string]any{"interface": "pf0"})
	if !rotRes.OK {
		t.Fatalf("rotate_key failed on sp1: %s", rotRes.Error)
	}
	var rot RotateKeyResult
	if err := json.Unmarshal(rotRes.Result, &rot); err != nil || rot.PublicKey == "" || rot.PublicKey == sp1.pubKey {
		t.Fatalf("unexpected rotation result: %s", string(rotRes.Result))
	}
	sp1.pubKey = rot.PublicKey
	applyAll(7, allowAll, nil, nil, false)
	mustRun(t, "ip", "netns", "exec", sp1.ns, "ping", "-c", "2", "-W", "2", hub.fabricIP)

	// 6. Confirm-timeout auto-rollback across helper crash/restart (Hub offline).
	unconfirmedSpec := InterfaceSpec{
		Interface:         "pf0",
		AddressCIDR:       "10.66.0.99/24",
		ListenPort:        51820,
		RouteTable:        51820,
		AllowedRoutes:     []string{"10.66.0.0/24"},
		Peers:             []PeerSpec{{PublicKey: hub.pubKey, Endpoint: hub.underlayIP + ":51820", AllowedIPs: []string{"10.66.0.0/24"}, PersistentKeepaliveSec: 25}},
		Revision:          8,
		OperationID:       "op-r8-timeout",
		ConfirmTimeoutSec: 10,
	}
	if r := sendSignedOp(t, priv, sp1, "ap-r8-sp1", "apply", specArgs(t, unconfirmedSpec)); !r.OK {
		t.Fatalf("unconfirmed apply r8 failed: %s", r.Error)
	}
	// Simulate helper crash right after unconfirmed apply, wait past 10s deadline, then restart helper.
	stopHelper(sp1)
	time.Sleep(11 * time.Second)
	startHelperInNetns(t, helperBin, sp1)

	addrAfterRecovery := mustRun(t, "ip", "netns", "exec", sp1.ns, "ip", "-4", "addr", "show", "dev", "pf0")
	if !strings.Contains(addrAfterRecovery, "10.66.0.2/24") || strings.Contains(addrAfterRecovery, "10.66.0.99") {
		t.Fatalf("expected automatic rollback to 10.66.0.2/24 after crash+timeout, got:\n%s", addrAfterRecovery)
	}
	// Connectivity restored after local rollback without Hub re-applying!
	mustRun(t, "ip", "netns", "exec", sp1.ns, "ping", "-c", "2", "-W", "2", hub.fabricIP)

	// Log final nftables rules for CI audit evidence.
	nftOut := mustRun(t, "ip", "netns", "exec", hub.ns, "nft", "list", "table", "inet", "pierops_fabric_pf0")
	t.Logf("Hub nftables table:\n%s", nftOut)
	_ = net.IP{}
}

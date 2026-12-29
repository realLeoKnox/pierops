package nethelper

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

type mockBackend struct {
	mu               sync.Mutex
	precheckCalls    []string
	calls            []string
	failPreexisting  error
	failApplyIface   error
	failRollback     bool
	lastAppliedSpecs []InterfaceSpec
}

func (m *mockBackend) CheckPreexistingResources(_ context.Context, spec InterfaceSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.precheckCalls = append(m.precheckCalls, spec.Interface)
	if m.failPreexisting != nil {
		return m.failPreexisting
	}
	return nil
}

func (m *mockBackend) ApplyFirewall(_ context.Context, spec InterfaceSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "apply_fw:"+spec.Interface)
	return nil
}

func (m *mockBackend) ApplyInterface(_ context.Context, spec InterfaceSpec, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "apply_iface:"+spec.Interface)
	if m.failApplyIface != nil {
		err := m.failApplyIface
		m.failApplyIface = nil
		return err
	}
	m.lastAppliedSpecs = append(m.lastAppliedSpecs, spec)
	return nil
}

func (m *mockBackend) RemoveInterface(_ context.Context, iface string, _ int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "remove_iface:"+iface)
	if m.failRollback {
		return errors.New("simulated kernel remove failure")
	}
	return nil
}

func (m *mockBackend) RemoveFirewall(_ context.Context, iface string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "remove_fw:"+iface)
	return nil
}

func fixtureHubKeys(seed byte) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	var raw [ed25519.SeedSize]byte
	for i := range raw {
		raw[i] = seed + byte(i)
	}
	priv := ed25519.NewKeyFromSeed(raw[:])
	pub := priv.Public().(ed25519.PublicKey)
	encoded, _ := v2.FormatPublicKey(pub)
	return pub, priv, encoded
}

func TestPolicyRejectsUnsafeInterfacesRoutesAndTables(t *testing.T) {
	p := Policy{
		NodeUUID:     "node-a",
		StateDir:     t.TempDir(),
		AllowedCIDRs: []string{"10.66.0.0/16"},
	}
	if err := p.Normalize(); err != nil {
		t.Fatal(err)
	}

	valid := InterfaceSpec{
		Interface:     "pf0",
		AddressCIDR:   "10.66.0.1/24",
		ListenPort:    51820,
		RouteTable:    51820,
		AllowedRoutes: []string{"10.66.0.0/24"},
		Revision:      1,
		OperationID:   "op-0001",
	}
	if err := p.ValidateSpec(valid); err != nil {
		t.Fatalf("expected valid spec accepted, got %v", err)
	}

	// Reject existing unmanaged WG interface name.
	badIface := valid
	badIface.Interface = "wg0"
	if err := p.ValidateSpec(badIface); err == nil {
		t.Fatal("wg0 should be rejected")
	}

	// Reject default route 0.0.0.0/0.
	badRoute := valid
	badRoute.AllowedRoutes = []string{"0.0.0.0/0"}
	if err := p.ValidateSpec(badRoute); err == nil {
		t.Fatal("default route 0.0.0.0/0 should be rejected")
	}

	// Reject route outside local allowed_cidrs.
	outsideRoute := valid
	outsideRoute.AllowedRoutes = []string{"10.99.0.0/24"}
	if err := p.ValidateSpec(outsideRoute); err == nil {
		t.Fatal("route outside allowed_cidrs should be rejected")
	}

	// Reject host main routing table.
	badTable := valid
	badTable.RouteTable = 254
	if err := p.ValidateSpec(badTable); err == nil {
		t.Fatal("main routing table 254 should be rejected")
	}

	// Valid peer inside allowed_cidrs succeeds.
	validPub := base64.StdEncoding.EncodeToString(make([]byte, 32))
	withPeer := valid
	withPeer.Peers = []PeerSpec{{
		PublicKey:              validPub,
		Endpoint:               "203.0.113.1:51820",
		AllowedIPs:             []string{"10.66.0.2/32"},
		PersistentKeepaliveSec: 25,
	}}
	if err := p.ValidateSpec(withPeer); err != nil {
		t.Fatalf("expected valid peer accepted, got %v", err)
	}

	// Reject peer with 0.0.0.0/0 or out-of-range allowed_ips or duplicate key.
	badPeerDefault := valid
	badPeerDefault.Peers = []PeerSpec{{PublicKey: validPub, AllowedIPs: []string{"0.0.0.0/0"}}}
	if err := p.ValidateSpec(badPeerDefault); err == nil {
		t.Fatal("peer with 0.0.0.0/0 allowed_ips should be rejected")
	}
	badPeerOut := valid
	badPeerOut.Peers = []PeerSpec{{PublicKey: validPub, AllowedIPs: []string{"10.99.0.2/32"}}}
	if err := p.ValidateSpec(badPeerOut); err == nil {
		t.Fatal("peer with out-of-range allowed_ips should be rejected")
	}
	dupPeer := valid
	dupPeer.Peers = []PeerSpec{
		{PublicKey: validPub, AllowedIPs: []string{"10.66.0.2/32"}},
		{PublicKey: validPub, AllowedIPs: []string{"10.66.0.3/32"}},
	}
	if err := p.ValidateSpec(dupPeer); err == nil {
		t.Fatal("duplicate peer public keys should be rejected")
	}
}

func TestLocalKeygenPermissionsAndNoPrivateKeyLeak(t *testing.T) {
	stateDir := t.TempDir()
	info, err := EnsureKeypair(stateDir, "pf0")
	if err != nil {
		t.Fatalf("EnsureKeypair failed: %v", err)
	}
	if !info.Created || info.Interface != "pf0" || len(info.KeyID) != 16 {
		t.Fatalf("unexpected KeyInfo: %+v", info)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(info.PublicKey)
	if err != nil || len(pubRaw) != 32 {
		t.Fatalf("invalid WireGuard public key: %q", info.PublicKey)
	}

	keyPath := filepath.Join(stateDir, "keys", "pf0.key")
	stat, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if stat.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on private key file, got %o", stat.Mode().Perm())
	}
	privText, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	privStr := strings.TrimSpace(string(privText))

	// JSON output must never contain private key.
	encoded, _ := json.Marshal(info)
	if strings.Contains(string(encoded), privStr) {
		t.Fatal("private key leaked into KeyInfo JSON")
	}

	// Repeat call is idempotent and returns same public key.
	again, err := EnsureKeypair(stateDir, "pf0")
	if err != nil || again.Created || again.PublicKey != info.PublicKey {
		t.Fatalf("expected idempotent keygen, got %+v (%v)", again, err)
	}
}

func TestApplyOrderCrashRestartRecoveryAndQuarantine(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Unix(1800000000, 0).UTC()
	policy := Policy{
		NodeUUID:          "node-a",
		StateDir:          stateDir,
		AllowedCIDRs:      []string{"10.66.0.0/16"},
		ConfirmTimeoutSec: 30,
	}
	backend := &mockBackend{}
	mgr, err := NewManager(policy, backend)
	if err != nil {
		t.Fatal(err)
	}
	mgr.now = func() time.Time { return now }

	specV1 := InterfaceSpec{
		Interface:     "pf0",
		AddressCIDR:   "10.66.0.1/24",
		ListenPort:    51820,
		RouteTable:    51820,
		AllowedRoutes: []string{"10.66.0.0/24"},
		Revision:      1,
		OperationID:   "op-rev1",
	}

	// Apply v1 -> verify firewall applied BEFORE interface.
	st, err := mgr.Apply(context.Background(), specV1)
	if err != nil {
		t.Fatalf("Apply v1 failed: %v", err)
	}
	if st.Status != StatePendingConfirm || st.Pending == nil {
		t.Fatalf("expected pending_confirm, got %+v", st)
	}
	if len(backend.calls) < 2 || backend.calls[0] != "apply_fw:pf0" || backend.calls[1] != "apply_iface:pf0" {
		t.Fatalf("expected firewall before interface, got %v", backend.calls)
	}

	// Commit v1 before deadline.
	st, err = mgr.Commit("pf0", "op-rev1")
	if err != nil || st.Status != StateCommitted || st.Committed.Revision != 1 {
		t.Fatalf("Commit v1 failed: %+v (%v)", st, err)
	}

	// Apply v2, then simulate helper crash/restart past confirm deadline.
	specV2 := specV1
	specV2.AddressCIDR = "10.66.0.2/24"
	specV2.Revision = 2
	specV2.OperationID = "op-rev2"
	if _, err := mgr.Apply(context.Background(), specV2); err != nil {
		t.Fatalf("Apply v2 failed: %v", err)
	}

	// Simulate fresh helper process after restart + timeout expiry.
	restartedMgr, err := NewManager(policy, backend)
	if err != nil {
		t.Fatal(err)
	}
	restartedMgr.now = func() time.Time { return now.Add(35 * time.Second) }
	rolled, err := restartedMgr.RecoverExpired(context.Background())
	if err != nil || rolled != 1 {
		t.Fatalf("expected 1 expired tx rolled back after restart, got rolled=%d err=%v", rolled, err)
	}
	// Verify v1 committed snapshot was restored.
	after, err := restartedMgr.loadStateLocked("pf0")
	if err != nil || after.Status != StateRolledBack || after.Committed == nil || after.Committed.Revision != 1 {
		t.Fatalf("expected rollback to v1 committed state, got %+v (%v)", after, err)
	}

	// Simulate rollback failure on fresh interface -> must enter quarantine.
	backend.failApplyIface = errors.New("kernel error")
	backend.failRollback = true
	specQ := specV1
	specQ.Interface = "pf1"
	specQ.OperationID = "op-quarantine"
	stQ, err := restartedMgr.Apply(context.Background(), specQ)
	if err == nil || stQ.Status != StateQuarantined {
		t.Fatalf("expected quarantine after rollback failure, got status=%s err=%v", stQ.Status, err)
	}
	// Quarantined interface refuses subsequent automated applies.
	backend.failRollback = false
	if _, err := restartedMgr.Apply(context.Background(), specQ); err == nil {
		t.Fatal("quarantined interface should refuse automated retries")
	}
}

func TestUnixSocketPeerCredTicketAndReplayProtection(t *testing.T) {
	sockDir, err := os.MkdirTemp("/tmp", "nh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "h.sock")

	_, priv, pubEncoded := fixtureHubKeys(77)
	policy := Policy{
		NodeUUID:     "node-a",
		HubPublicKey: pubEncoded,
		SocketPath:   sockPath,
		StateDir:     t.TempDir(),
		AllowedCIDRs: []string{"10.66.0.0/16"},
		AllowedUIDs:  []int{os.Getuid()},
	}
	mgr, err := NewManager(policy, &mockBackend{})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(policy, mgr)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx) }()

	// Wait briefly for socket to appear.
	for i := 0; i < 40; i++ {
		if _, err := os.Stat(sockPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	now := time.Now().UTC()
	signedAny, err := v2.SignOperation("node-a", "00112233445566778899aabbccddeeff", "owner-1", priv, v2.MethodAgentFabric, v2.FabricOperation{
		UUID:      "node-a",
		RequestID: "fab-kg-1",
		Op:        "keygen",
		Args:      map[string]any{"interface": "pf0"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	signedOp := signedAny.(v2.FabricOperation)

	// 1. Valid signed keygen over Unix socket succeeds.
	res, err := ForwardToHelper(ctx, sockPath, signedOp)
	if err != nil || !res.OK {
		t.Fatalf("expected valid helper keygen to succeed, got res=%+v err=%v", res, err)
	}

	// 2. Replaying the exact same ticket must be rejected.
	replayRes, err := ForwardToHelper(ctx, sockPath, signedOp)
	if err != nil || replayRes.OK {
		t.Fatalf("expected replayed ticket rejected, got res=%+v err=%v", replayRes, err)
	}

	// 3. Unsigned request must be rejected.
	unsignedRes, err := ForwardToHelper(ctx, sockPath, v2.FabricOperation{
		UUID:      "node-a",
		RequestID: "fab-unsigned",
		Op:        "keygen",
		Args:      map[string]any{"interface": "pf0"},
	})
	if err != nil || unsignedRes.OK {
		t.Fatalf("expected unsigned operation rejected, got res=%+v err=%v", unsignedRes, err)
	}

	// 4. Unauthorized peer UID must be rejected before parsing JSON (use a
	// dedicated server configured before Serve to avoid any data race).
	unauthSockPath := filepath.Join(sockDir, "u.sock")
	unauthPolicy := policy
	unauthPolicy.SocketPath = unauthSockPath
	unauthSrv, err := NewServer(unauthPolicy, mgr)
	if err != nil {
		t.Fatal(err)
	}
	// The runner itself can be nobody (65534). Pick a different non-root
	// identity from the single permitted UID, and keep the real policy intact.
	deniedUID := 65534
	if deniedUID == policy.AllowedUIDs[0] {
		deniedUID = 65533
	}
	unauthSrv.peerUIDFn = func(_ *net.UnixConn) (int, error) { return deniedUID, nil }
	go func() { _ = unauthSrv.Serve(ctx) }()
	for i := 0; i < 40; i++ {
		if _, err := os.Stat(unauthSockPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	unauthRes, err := ForwardToHelper(ctx, unauthSockPath, signedOp)
	if err != nil || unauthRes.OK || !strings.Contains(unauthRes.Error, "unauthorized") {
		t.Fatalf("expected unauthorized peer UID rejected, got res=%+v err=%v", unauthRes, err)
	}
}

func TestP10AntiSpoofingACLValidationNftRendererAndRotateKey(t *testing.T) {
	p := Policy{
		NodeUUID:     "node-a",
		StateDir:     t.TempDir(),
		AllowedCIDRs: []string{"10.66.0.0/16"},
	}
	if err := p.Normalize(); err != nil {
		t.Fatal(err)
	}
	pub1 := base64.StdEncoding.EncodeToString(make([]byte, 32))
	raw2 := make([]byte, 32)
	raw2[0] = 2
	pub2 := base64.StdEncoding.EncodeToString(raw2)

	baseSpec := InterfaceSpec{
		Interface:     "pf0",
		AddressCIDR:   "10.66.0.1/24",
		ListenPort:    51820,
		RouteTable:    51820,
		AllowedRoutes: []string{"10.66.0.0/24"},
		Revision:      1,
		OperationID:   "op-p10-1",
	}

	// Self-IP spoofing by a peer must be rejected.
	spoofSelf := baseSpec
	spoofSelf.Peers = []PeerSpec{{PublicKey: pub1, AllowedIPs: []string{"10.66.0.1/32"}}}
	if err := p.ValidateSpec(spoofSelf); err == nil {
		t.Fatal("peer spoofing local interface IP should be rejected")
	}

	// Overlapping peer AllowedIPs must be rejected.
	overlapPeers := baseSpec
	overlapPeers.Peers = []PeerSpec{
		{PublicKey: pub1, AllowedIPs: []string{"10.66.0.0/25"}},
		{PublicKey: pub2, AllowedIPs: []string{"10.66.0.2/32"}},
	}
	if err := p.ValidateSpec(overlapPeers); err == nil {
		t.Fatal("overlapping peer AllowedIPs should be rejected")
	}

	// Valid ACL rules pass and render default-deny isolated nftables script.
	validACL := baseSpec
	validACL.EnableForwarding = true
	validACL.ACLRules = []ACLRuleSpec{
		{SrcCIDR: "10.66.0.2/32", DstCIDR: "10.66.0.1/32", Protocol: "tcp", Ports: []int{443, 8443}},
		{SrcCIDR: "10.66.0.2/32", DstCIDR: "10.66.0.1/32", Protocol: "icmp"},
	}
	if err := p.ValidateSpec(validACL); err != nil {
		t.Fatalf("expected valid ACL spec accepted, got %v", err)
	}
	script := RenderNftablesScript(validACL)
	if strings.Contains(script, "flush ruleset") {
		t.Fatal("nftables script must NEVER flush host ruleset")
	}
	for _, mustContain := range []string{
		"table inet pierops_fabric_pf0",
		`iifname "pf0" ip saddr 10.66.0.2/32 ip daddr 10.66.0.1/32 tcp dport { 443, 8443 } accept`,
		`iifname "pf0" oifname "pf0" ip saddr 10.66.0.2/32 ip daddr 10.66.0.1/32 tcp dport { 443, 8443 } accept`,
		`iifname "pf0" ip saddr 10.66.0.2/32 ip daddr 10.66.0.1/32 icmp type { echo-request, echo-reply } accept`,
		`oifname "pf0" ip daddr 10.66.0.0/24 accept`,
		`iifname "pf0" drop`,
		`oifname "pf0" drop`,
	} {
		if !strings.Contains(script, mustContain) {
			t.Fatalf("nftables script missing %q:\n%s", mustContain, script)
		}
	}

	// Spoke (EnableForwarding=false) must NOT emit forward allow rules.
	spokeACL := validACL
	spokeACL.EnableForwarding = false
	spokeScript := RenderNftablesScript(spokeACL)
	if strings.Contains(spokeScript, `iifname "pf0" oifname "pf0" ip saddr`) {
		t.Fatalf("spoke nftables script must not allow forwarding:\n%s", spokeScript)
	}

	// Invalid ACL rules must fail closed.
	for _, badRule := range []ACLRuleSpec{
		{SrcCIDR: "0.0.0.0/0", DstCIDR: "10.66.0.1/32", Protocol: "tcp", Ports: []int{443}},
		{SrcCIDR: "10.99.0.2/32", DstCIDR: "10.66.0.1/32", Protocol: "tcp", Ports: []int{443}},
		{SrcCIDR: "10.66.0.2/32", DstCIDR: "10.66.0.1/32", Protocol: "any", Ports: []int{443}},
		{SrcCIDR: "10.66.0.2/32", DstCIDR: "10.66.0.1/32", Protocol: "tcp"},
		{SrcCIDR: "10.66.0.2/32", DstCIDR: "10.66.0.1/32", Protocol: "icmp", Ports: []int{80}},
	} {
		badSpec := baseSpec
		badSpec.ACLRules = []ACLRuleSpec{badRule}
		if err := p.ValidateSpec(badSpec); err == nil {
			t.Fatalf("expected invalid ACL rule %+v rejected", badRule)
		}
	}

	// Key rotation replaces key atomically with 0600 permissions, keeps 0600 .prev backup, never leaks private keys.
	origInfo, err := EnsureKeypair(p.StateDir, "pf0")
	if err != nil {
		t.Fatal(err)
	}
	origPriv, _ := os.ReadFile(filepath.Join(p.StateDir, "keys", "pf0.key"))
	rot, err := RotateKeypair(p.StateDir, "pf0")
	if err != nil {
		t.Fatalf("RotateKeypair failed: %v", err)
	}
	if rot.PublicKey == origInfo.PublicKey || rot.PreviousKeyID != origInfo.KeyID {
		t.Fatalf("unexpected rotation result: orig=%+v rot=%+v", origInfo, rot)
	}
	newPriv, _ := os.ReadFile(filepath.Join(p.StateDir, "keys", "pf0.key"))
	prevBackup, err := os.Stat(filepath.Join(p.StateDir, "keys", "pf0.key.prev"))
	if err != nil || prevBackup.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 .prev backup, got err=%v", err)
	}
	rotJSON, _ := json.Marshal(rot)
	if strings.Contains(string(rotJSON), strings.TrimSpace(string(origPriv))) ||
		strings.Contains(string(rotJSON), strings.TrimSpace(string(newPriv))) {
		t.Fatal("private key leaked into RotateKeyResult JSON")
	}
}

func TestP101SymlinkDefensePersistentReplayAndCommittedRestore(t *testing.T) {
	// 1. Symlink defense on key file.
	symState := t.TempDir()
	keysDir := filepath.Join(symState, "keys")
	if err := os.MkdirAll(keysDir, 0o700); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(t.TempDir(), "decoy.txt")
	_ = os.WriteFile(decoy, []byte("decoy"), 0o600)
	if err := os.Symlink(decoy, filepath.Join(keysDir, "pf0.key")); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureKeypair(symState, "pf0"); err == nil {
		t.Fatal("EnsureKeypair must reject symlinked key file")
	}
	if _, err := RotateKeypair(symState, "pf0"); err == nil {
		t.Fatal("RotateKeypair must reject symlinked key file")
	}

	// 2. Persistent replay cache survives net-helper restart.
	stateDir := t.TempDir()
	_, priv, pubEncoded := fixtureHubKeys(88)
	policy := Policy{
		NodeUUID:     "node-a",
		HubPublicKey: pubEncoded,
		StateDir:     stateDir,
		AllowedCIDRs: []string{"10.66.0.0/16"},
	}
	backend := &mockBackend{}
	mgr, err := NewManager(policy, backend)
	if err != nil {
		t.Fatal(err)
	}
	srv1, err := NewServer(policy, mgr)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	signedAny, err := v2.SignOperation("node-a", "00112233445566778899aabbccddeeff", "owner", priv, v2.MethodAgentFabric, v2.FabricOperation{
		UUID:      "node-a",
		RequestID: "fab-persist-1",
		Op:        "keygen",
		Args:      map[string]any{"interface": "pf0"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	signedOp := signedAny.(v2.FabricOperation)
	res1 := srv1.HandleOperation(context.Background(), signedOp)
	if !res1.OK {
		t.Fatalf("initial keygen failed: %+v", res1)
	}

	// Simulate helper restart: brand new Server instance reading the same stateDir.
	srv2, err := NewServer(policy, mgr)
	if err != nil {
		t.Fatal(err)
	}
	res2 := srv2.HandleOperation(context.Background(), signedOp)
	if res2.OK {
		t.Fatal("consumed ticket was replayed after net-helper restart")
	}

	// 3. Committed interface restore after host/helper reboot.
	spec := InterfaceSpec{
		Interface:        "pf0",
		AddressCIDR:      "10.66.0.1/24",
		ListenPort:       51820,
		RouteTable:       51820,
		AllowedRoutes:    []string{"10.66.0.0/24"},
		EnableForwarding: true,
		Revision:         1,
		OperationID:      "op-restore-1",
	}
	if _, err := mgr.Apply(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Commit("pf0", "op-restore-1"); err != nil {
		t.Fatal(err)
	}
	freshBackend := &mockBackend{}
	rebootedMgr, err := NewManager(policy, freshBackend)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := rebootedMgr.RestoreCommitted(context.Background())
	if err != nil || restored != 1 {
		t.Fatalf("expected 1 committed interface restored, got restored=%d err=%v", restored, err)
	}
	if len(freshBackend.calls) != 2 || freshBackend.calls[0] != "apply_fw:pf0" || freshBackend.calls[1] != "apply_iface:pf0" {
		t.Fatalf("unexpected restore call order: %v", freshBackend.calls)
	}
}

func TestP101PreexistingResourceOwnershipAndKernelVerification(t *testing.T) {
	// 1. Manager must refuse to stage, apply, or rollback over pre-existing unmanaged resources,
	//    and must NEVER call RemoveInterface or RemoveFirewall on unowned kernel state.
	policy := Policy{
		NodeUUID:     "node-own",
		StateDir:     t.TempDir(),
		AllowedCIDRs: []string{"10.66.0.0/16"},
	}
	backend := &mockBackend{
		failPreexisting: errors.New("refusing to take over pre-existing unmanaged interface pf0"),
	}
	mgr, err := NewManager(policy, backend)
	if err != nil {
		t.Fatal(err)
	}
	spec := InterfaceSpec{
		Interface:        "pf0",
		AddressCIDR:      "10.66.0.1/24",
		ListenPort:       51820,
		RouteTable:       51820,
		AllowedRoutes:    []string{"10.66.0.0/24"},
		EnableForwarding: true,
		ACLRules: []ACLRuleSpec{
			{SrcCIDR: "10.66.0.2/32", DstCIDR: "10.66.0.3/32", Protocol: "tcp", Ports: []int{18080}},
			{SrcCIDR: "10.66.0.2/32", DstCIDR: "10.66.0.1/32", Protocol: "icmp"},
		},
		Revision:    1,
		OperationID: "op-own-1",
	}
	if _, err := mgr.Stage(context.Background(), spec); err == nil {
		t.Fatal("Stage must reject pre-existing unmanaged interface")
	}
	if _, err := mgr.Apply(context.Background(), spec); err == nil {
		t.Fatal("Apply must reject pre-existing unmanaged interface")
	}
	if _, err := mgr.Rollback(context.Background(), "pf0", "manual"); err == nil {
		t.Fatal("Rollback must refuse to delete resources for an interface PierOps never owned")
	}
	if len(backend.calls) != 0 {
		t.Fatalf("expected zero kernel mutation/delete calls on unowned interface, got %v", backend.calls)
	}

	// 2. Ownership helpers: `pf*` + `wireguard` without PierOps alias must be rejected.
	unmanagedWGLink := "4: pf0: <POINTOPOINT,NOARP,UP,LOWER_UP> mtu 1420 state UNKNOWN\n    link/none \n    wireguard\n"
	if HasLinkOwnershipMarker(unmanagedWGLink, "pf0") {
		t.Fatal("unmanaged wireguard pf0 without alias must not pass ownership check")
	}
	if err := VerifyLinkState(unmanagedWGLink, "pf0"); err == nil {
		t.Fatal("VerifyLinkState must reject wireguard interface lacking PierOps alias")
	}
	managedWGLink := unmanagedWGLink + "    alias pierops-fabric:pf0\n"
	if err := VerifyLinkState(managedWGLink, "pf0"); err != nil {
		t.Fatalf("expected managed UP wireguard link accepted, got %v", err)
	}
	downLink := "4: pf0: <POINTOPOINT,NOARP> mtu 1420 state DOWN\n    wireguard\n    alias pierops-fabric:pf0\n"
	if err := VerifyLinkState(downLink, "pf0"); err == nil {
		t.Fatal("VerifyLinkState must reject link that is not UP")
	}

	// 3. Policy rule & route table ownership conflict checks.
	rulesWithConflict := "0:\tfrom all lookup local\n10020:\tfrom all to 10.99.0.0/24 lookup 200\n32766:\tfrom all lookup main\n"
	if err := CheckNoConflictingPolicyRules(rulesWithConflict, 51820, 10020); err == nil {
		t.Fatal("expected pre-existing priority conflict rejected")
	}
	if err := VerifyRulesOwnedByTableAndPriority(rulesWithConflict, 51820, 10020); err == nil {
		t.Fatal("expected foreign table at PierOps priority rejected")
	}
	if err := VerifyTableOwnedByInterface("10.66.0.0/24 dev eth0 scope link\n", "pf0"); err == nil {
		t.Fatal("expected route bound to foreign device eth0 rejected")
	}

	// 4. WG Peer + AllowedIPs convergence verification.
	pubA := base64.StdEncoding.EncodeToString(make([]byte, 32))
	specWithPeers := spec
	specWithPeers.Peers = []PeerSpec{{PublicKey: pubA, AllowedIPs: []string{"10.66.0.2/32", "10.66.2.0/24"}}}
	if err := VerifyWGPeersAndPort("51820\n", pubA+"\t10.66.0.2/32 10.66.2.0/24\n", specWithPeers); err != nil {
		t.Fatalf("expected matching wg peers+allowed-ips accepted, got %v", err)
	}
	if err := VerifyWGPeersAndPort("51820\n", pubA+"\t10.66.0.2/32\n", specWithPeers); err == nil {
		t.Fatal("missing peer AllowedIP prefix must fail verification")
	}
	if err := VerifyWGPeersAndPort("51821\n", pubA+"\t10.66.0.2/32 10.66.2.0/24\n", specWithPeers); err == nil {
		t.Fatal("mismatched listen-port must fail verification")
	}

	// 5. Interface CIDR + noprefixroute + main-table non-pollution verification.
	goodAddr := "4: pf0    inet 10.66.0.1/24 scope global noprefixroute pf0\\ valid_lft forever\n"
	if err := VerifyInterfaceAddressAndMainTable(goodAddr, "default via 198.18.250.1 dev eth0\n", spec); err != nil {
		t.Fatalf("expected valid address+noprefixroute accepted, got %v", err)
	}
	if err := VerifyInterfaceAddressAndMainTable("4: pf0    inet 10.66.0.1/16 scope global noprefixroute pf0\n", "", spec); err == nil {
		t.Fatal("wrong prefix length /16 vs /24 must fail verification")
	}
	if err := VerifyInterfaceAddressAndMainTable("4: pf0    inet 10.66.0.1/24 scope global pf0\n", "", spec); err == nil {
		t.Fatal("missing noprefixroute must fail verification")
	}
	if err := VerifyInterfaceAddressAndMainTable(goodAddr, "10.66.0.0/24 dev pf0 proto kernel scope link\n", spec); err == nil {
		t.Fatal("main routing table route leak on pf0 must fail verification")
	}

	// 6. Dedicated route table + ip rule + forwarding sysctl + nftables readback verification.
	if err := VerifyDedicatedRoutesAndRules(
		"10.66.0.0/24 dev pf0 scope link\n",
		"0:\tfrom all lookup local\n10020:\tfrom all to 10.66.0.0/24 lookup 51820\n32766:\tfrom all lookup main\n",
		spec, 10020,
	); err != nil {
		t.Fatalf("expected valid route+rule accepted, got %v", err)
	}
	if err := VerifyDedicatedRoutesAndRules("10.66.0.0/24 dev pf0 scope link\n", "0:\tfrom all lookup local\n", spec, 10020); err == nil {
		t.Fatal("missing ip rule must fail verification")
	}
	if err := VerifyForwardingSysctl("1\n", true); err != nil || VerifyForwardingSysctl("0\n", true) == nil {
		t.Fatal("forwarding sysctl verification failed")
	}

	// Simulate kernel nftables readback where /32 is printed as bare IP and single port has no braces.
	kernelNftReadback := `table inet pierops_fabric_pf0 {
	chain input {
		type filter hook input priority filter; policy accept;
		iifname "pf0" ct state established,related accept
		iifname "pf0" ip saddr 10.66.0.2 ip daddr 10.66.0.3 tcp dport 18080 accept
		iifname "pf0" ip saddr 10.66.0.2 ip daddr 10.66.0.1 icmp type { echo-reply, echo-request } accept
		iifname "pf0" drop comment "pierops-fabric:pf0"
	}
	chain forward {
		type filter hook forward priority filter; policy accept;
		iifname "pf0" oifname "pf0" ct state established,related accept
		iifname "pf0" oifname "pf0" ip saddr 10.66.0.2 ip daddr 10.66.0.3 tcp dport 18080 accept
		iifname "pf0" oifname "pf0" ip saddr 10.66.0.2 ip daddr 10.66.0.1 icmp type { echo-reply, echo-request } accept
		iifname "pf0" drop comment "pierops-fabric:pf0"
		oifname "pf0" drop comment "pierops-fabric:pf0"
	}
	chain output {
		type filter hook output priority filter; policy accept;
		oifname "pf0" ip daddr 10.66.0.0/24 accept
		oifname "pf0" drop comment "pierops-fabric:pf0"
	}
}`
	if err := VerifyNftablesState(kernelNftReadback, spec); err != nil {
		t.Fatalf("expected canonical kernel nftables readback accepted, got %v", err)
	}
	spokeSpec := spec
	spokeSpec.EnableForwarding = false
	if err := VerifyNftablesState(kernelNftReadback, spokeSpec); err == nil {
		t.Fatal("spoke with forward allow rules in kernel nftables must fail verification")
	}
}

func TestPeerUIDPolicyMatchesRuntime(t *testing.T) {
	p := Policy{AllowedUIDs: []int{1234}}
	if !p.AllowsPeerUID(1234) || p.AllowsPeerUID(0) || p.AllowsPeerUID(1235) {
		t.Fatal("explicit UID policy mismatch")
	}
	p.AllowedUIDs = []int{-1}
	if p.AllowsPeerUID(-1) {
		t.Fatal("invalid peer UID accepted")
	}
	if os.Getuid() >= 0 {
		p.AllowedUIDs = nil
		if !p.AllowsPeerUID(0) || !p.AllowsPeerUID(os.Getuid()) || p.AllowsPeerUID(os.Getuid()+1) {
			t.Fatal("implicit UID policy changed")
		}
	}
}

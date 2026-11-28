//go:build linux

package nethelper

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// LinuxBackend applies managed Fabric interface, dedicated policy routing table,
// per-interface IPv4 forwarding (hub only), and isolated nftables rules using
// fixed binaries with bounded timeouts and zero shell invocation.
//
// Ownership & convergence guarantees:
//   - Never adopts, modifies, or deletes pre-existing interfaces, route tables,
//     policy rules, or nftables tables lacking explicit PierOps ownership markers.
//   - Never flushes host nftables, never touches default routes, and never
//     modifies global ip_forward.
//   - Re-reads and verifies actual kernel state (link UP + alias, listen port,
//     peers + AllowedIPs, IPv4 CIDR + noprefixroute + clean main table,
//     dedicated routes, ip rules, per-interface forwarding sysctl, and nftables
//     chains/rules) after every apply.
type LinuxBackend struct{}

func NewPlatformBackend() Backend { return &LinuxBackend{} }

// policyRulePriority maps dedicated routing table 51800..51899 to a stable,
// non-conflicting ip rule priority in 10000..10099 (higher priority than main 32766).
func policyRulePriority(routeTable int) int {
	return 10000 + (routeTable - DefaultMinRouteTable)
}

func (b *LinuxBackend) CheckPreexistingResources(ctx context.Context, spec InterfaceSpec) error {
	ipPath, err := findBin("ip", "/usr/sbin/ip", "/sbin/ip", "/usr/bin/ip")
	if err != nil {
		return fmt.Errorf("ip binary not found: %w", err)
	}
	nftPath, err := findBin("nft", "/usr/sbin/nft", "/sbin/nft", "/usr/bin/nft")
	if err != nil {
		return fmt.Errorf("nft binary not found: %w", err)
	}

	// 1. Pre-existing interface check (`pf*` name + wireguard type alone is NOT proof of ownership).
	if _, showErr := runCmdOutput(ctx, ipPath, "-d", "link", "show", "dev", spec.Interface); showErr == nil {
		return fmt.Errorf("refusing to take over pre-existing unmanaged interface %s", spec.Interface)
	} else if !isNotFoundErr(showErr) {
		return fmt.Errorf("failed to inspect interface %s: %w", spec.Interface, showErr)
	}

	// 2. Pre-existing dedicated routing table check.
	tableStr := strconv.Itoa(spec.RouteTable)
	if routeOut, rErr := runCmdOutput(ctx, ipPath, "-4", "route", "show", "table", tableStr); rErr == nil {
		if strings.TrimSpace(routeOut) != "" {
			return fmt.Errorf("refusing to take over pre-existing routes in table %d", spec.RouteTable)
		}
	} else if !isNotFoundErr(rErr) {
		return fmt.Errorf("failed to inspect route table %d: %w", spec.RouteTable, rErr)
	}

	// 3. Pre-existing policy routing rule check.
	ruleOut, ruleErr := runCmdOutput(ctx, ipPath, "-4", "rule", "show")
	if ruleErr != nil {
		return fmt.Errorf("failed to inspect ip rules: %w", ruleErr)
	}
	if err := CheckNoConflictingPolicyRules(ruleOut, spec.RouteTable, policyRulePriority(spec.RouteTable)); err != nil {
		return err
	}

	// 4. Pre-existing nftables table check.
	tableName := NftTableName(spec.Interface)
	if _, nftErr := runCmdOutput(ctx, nftPath, "list", "table", "inet", tableName); nftErr == nil {
		return fmt.Errorf("refusing to take over pre-existing unmanaged nftables table inet %s", tableName)
	} else if !isNotFoundErr(nftErr) {
		return fmt.Errorf("failed to inspect nftables table inet %s: %w", tableName, nftErr)
	}

	return nil
}

func (b *LinuxBackend) ApplyFirewall(ctx context.Context, spec InterfaceSpec) error {
	nftPath, err := findBin("nft", "/usr/sbin/nft", "/sbin/nft", "/usr/bin/nft")
	if err != nil {
		return fmt.Errorf("nft binary not found: %w", err)
	}
	tableName := NftTableName(spec.Interface)

	// Verify ownership before replacing an already-present nftables table.
	if existing, showErr := runCmdOutput(ctx, nftPath, "list", "table", "inet", tableName); showErr == nil {
		if !HasNftOwnershipMarker(existing, spec.Interface) {
			return fmt.Errorf("refusing to overwrite unmanaged nftables table inet %s", tableName)
		}
	} else if !isNotFoundErr(showErr) {
		return fmt.Errorf("failed to inspect nftables table inet %s: %w", tableName, showErr)
	}

	if err := runWithInput(ctx, nftPath, []string{"-f", "-"}, RenderNftablesScript(spec)); err != nil {
		return err
	}

	// Re-read and verify actual nftables chains, ACL rules, output routes, and drop policies.
	actualNFT, err := runCmdOutput(ctx, nftPath, "list", "table", "inet", tableName)
	if err != nil {
		return fmt.Errorf("post-apply nftables readback failed: %w", err)
	}
	if err := VerifyNftablesState(actualNFT, spec); err != nil {
		return err
	}
	return nil
}

func (b *LinuxBackend) ApplyInterface(ctx context.Context, spec InterfaceSpec, privateKeyPath string) error {
	ipPath, err := findBin("ip", "/usr/sbin/ip", "/sbin/ip", "/usr/bin/ip")
	if err != nil {
		return fmt.Errorf("ip binary not found: %w", err)
	}
	wgPath, err := findBin("wg", "/usr/bin/wg", "/usr/sbin/wg", "/sbin/wg")
	if err != nil {
		return fmt.Errorf("wg binary not found: %w", err)
	}

	// 1. Check existing interface ownership or create fresh WireGuard link with PierOps alias.
	if details, showErr := runCmdOutput(ctx, ipPath, "-d", "link", "show", "dev", spec.Interface); showErr == nil {
		if !HasLinkOwnershipMarker(details, spec.Interface) {
			return fmt.Errorf("refusing to modify unmanaged interface %s (missing PierOps ownership alias)", spec.Interface)
		}
	} else if !isNotFoundErr(showErr) {
		return fmt.Errorf("failed to inspect interface %s: %w", spec.Interface, showErr)
	} else {
		if addErr := runCmd(ctx, ipPath, "link", "add", "dev", spec.Interface, "type", "wireguard"); addErr != nil {
			return fmt.Errorf("ip link add %s failed: %w", spec.Interface, addErr)
		}
		if aliasErr := runCmd(ctx, ipPath, "link", "set", "dev", spec.Interface, "alias", InterfaceOwnershipMarker(spec.Interface)); aliasErr != nil {
			_ = runCmd(ctx, ipPath, "link", "del", "dev", spec.Interface)
			return fmt.Errorf("ip link set alias on %s failed: %w", spec.Interface, aliasErr)
		}
	}

	// 2. Configure local private key & listen port.
	if err := runCmd(ctx, wgPath, "set", spec.Interface, "private-key", privateKeyPath, "listen-port", strconv.Itoa(spec.ListenPort)); err != nil {
		return fmt.Errorf("wg set failed: %w", err)
	}

	// 3. Reconcile peers strictly: querying existing peers MUST succeed; removing
	//    stale/revoked peers MUST succeed so revoked keys never retain access.
	desiredPeers := make(map[string]struct{}, len(spec.Peers))
	for _, peer := range spec.Peers {
		desiredPeers[strings.TrimSpace(peer.PublicKey)] = struct{}{}
	}
	curPeersOut, err := runCmdOutput(ctx, wgPath, "show", spec.Interface, "peers")
	if err != nil {
		return fmt.Errorf("failed to query current WireGuard peers on %s: %w", spec.Interface, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(curPeersOut), "\n") {
		existingKey := strings.TrimSpace(line)
		if existingKey == "" {
			continue
		}
		if _, keep := desiredPeers[existingKey]; !keep {
			if rmErr := runCmd(ctx, wgPath, "set", spec.Interface, "peer", existingKey, "remove"); rmErr != nil {
				return fmt.Errorf("failed to remove revoked peer on %s: %w", spec.Interface, rmErr)
			}
		}
	}
	for _, peer := range spec.Peers {
		args := []string{"set", spec.Interface, "peer", strings.TrimSpace(peer.PublicKey), "allowed-ips", strings.Join(peer.AllowedIPs, ",")}
		if ep := strings.TrimSpace(peer.Endpoint); ep != "" {
			args = append(args, "endpoint", ep)
		}
		if peer.PersistentKeepaliveSec > 0 {
			args = append(args, "persistent-keepalive", strconv.Itoa(peer.PersistentKeepaliveSec))
		} else {
			args = append(args, "persistent-keepalive", "0")
		}
		if err := runCmd(ctx, wgPath, args...); err != nil {
			return fmt.Errorf("wg set peer failed: %w", err)
		}
	}

	// 4. Configure IPv4 address with `noprefixroute` so the kernel does NOT
	//    pollute the host's `main` routing table; all Fabric routing goes via
	//    policy rule -> dedicated table (51800..51899).
	if err := runCmd(ctx, ipPath, "address", "flush", "dev", spec.Interface, "scope", "global"); err != nil && !isNotFoundErr(err) {
		return fmt.Errorf("ip address flush failed: %w", err)
	}
	if err := runCmd(ctx, ipPath, "address", "replace", spec.AddressCIDR, "dev", spec.Interface, "noprefixroute"); err != nil {
		return fmt.Errorf("ip address replace failed: %w", err)
	}
	if err := runCmd(ctx, ipPath, "link", "set", "up", "dev", spec.Interface); err != nil {
		return fmt.Errorf("ip link set up failed: %w", err)
	}

	// 5. Scoped per-interface IPv4 forwarding (hub only; never touches eth0 or global ip_forward).
	fwdVal := "0\n"
	if spec.EnableForwarding {
		fwdVal = "1\n"
	}
	fwdSysctl := fmt.Sprintf("/proc/sys/net/ipv4/conf/%s/forwarding", spec.Interface)
	if err := os.WriteFile(fwdSysctl, []byte(fwdVal), 0o644); err != nil {
		return fmt.Errorf("failed to set per-interface IPv4 forwarding on %s: %w", spec.Interface, err)
	}

	// 6. Verify table/rule ownership, then configure dedicated routing table + scoped `ip rule` entries.
	tableStr := strconv.Itoa(spec.RouteTable)
	if err := flushOwnedTableAndRules(ctx, ipPath, spec.Interface, spec.RouteTable); err != nil {
		return err
	}
	prioStr := strconv.Itoa(policyRulePriority(spec.RouteTable))
	for _, route := range spec.AllowedRoutes {
		if err := runCmd(ctx, ipPath, "route", "replace", route, "dev", spec.Interface, "table", tableStr); err != nil {
			return fmt.Errorf("ip route replace %s table %s failed: %w", route, tableStr, err)
		}
		if err := runCmd(ctx, ipPath, "rule", "add", "to", route, "lookup", tableStr, "priority", prioStr); err != nil && !isFileExistsErr(err) {
			return fmt.Errorf("ip rule add to %s lookup %s failed: %w", route, tableStr, err)
		}
	}

	// 7. Comprehensive post-apply kernel state convergence verification.
	return verifyAppliedKernelState(ctx, ipPath, wgPath, spec)
}

func verifyAppliedKernelState(ctx context.Context, ipPath, wgPath string, spec InterfaceSpec) error {
	linkOut, err := runCmdOutput(ctx, ipPath, "-d", "link", "show", "dev", spec.Interface)
	if err != nil {
		return fmt.Errorf("post-apply link verification failed: %w", err)
	}
	if err := VerifyLinkState(linkOut, spec.Interface); err != nil {
		return err
	}

	portOut, err := runCmdOutput(ctx, wgPath, "show", spec.Interface, "listen-port")
	if err != nil {
		return fmt.Errorf("post-apply wg listen-port verification failed: %w", err)
	}
	allowedOut, err := runCmdOutput(ctx, wgPath, "show", spec.Interface, "allowed-ips")
	if err != nil {
		return fmt.Errorf("post-apply wg allowed-ips verification failed: %w", err)
	}
	if err := VerifyWGPeersAndPort(portOut, allowedOut, spec); err != nil {
		return err
	}

	addrOut, err := runCmdOutput(ctx, ipPath, "-4", "-o", "addr", "show", "dev", spec.Interface)
	if err != nil {
		return fmt.Errorf("post-apply addr verification failed: %w", err)
	}
	mainOut, err := runCmdOutput(ctx, ipPath, "-4", "route", "show", "table", "main")
	if err != nil {
		return fmt.Errorf("post-apply main route table verification failed: %w", err)
	}
	if err := VerifyInterfaceAddressAndMainTable(addrOut, mainOut, spec); err != nil {
		return err
	}

	tableStr := strconv.Itoa(spec.RouteTable)
	tableOut, err := runCmdOutput(ctx, ipPath, "-4", "route", "show", "table", tableStr)
	if err != nil {
		return fmt.Errorf("post-apply route table %s verification failed: %w", tableStr, err)
	}
	ruleOut, err := runCmdOutput(ctx, ipPath, "-4", "rule", "show")
	if err != nil {
		return fmt.Errorf("post-apply ip rule verification failed: %w", err)
	}
	if err := VerifyDedicatedRoutesAndRules(tableOut, ruleOut, spec, policyRulePriority(spec.RouteTable)); err != nil {
		return err
	}

	fwdBytes, err := os.ReadFile(fmt.Sprintf("/proc/sys/net/ipv4/conf/%s/forwarding", spec.Interface))
	if err != nil {
		return fmt.Errorf("post-apply forwarding sysctl readback failed: %w", err)
	}
	if err := VerifyForwardingSysctl(string(fwdBytes), spec.EnableForwarding); err != nil {
		return err
	}
	return nil
}

func (b *LinuxBackend) RemoveInterface(ctx context.Context, iface string, routeTable int) error {
	ipPath, err := findBin("ip", "/usr/sbin/ip", "/sbin/ip", "/usr/bin/ip")
	if err != nil {
		return fmt.Errorf("ip binary not found: %w", err)
	}
	linkExists := false
	if details, showErr := runCmdOutput(ctx, ipPath, "-d", "link", "show", "dev", iface); showErr == nil {
		if !HasLinkOwnershipMarker(details, iface) {
			return fmt.Errorf("refusing to remove unmanaged interface %s (missing PierOps ownership alias)", iface)
		}
		linkExists = true
	} else if !isNotFoundErr(showErr) {
		return fmt.Errorf("failed to inspect interface %s before removal: %w", iface, showErr)
	}

	if routeTable >= DefaultMinRouteTable && routeTable <= DefaultMaxRouteTable {
		if err := flushOwnedTableAndRules(ctx, ipPath, iface, routeTable); err != nil {
			return err
		}
	}
	if linkExists {
		if err := runCmd(ctx, ipPath, "link", "del", "dev", iface); err != nil && !isNotFoundErr(err) {
			return fmt.Errorf("ip link del %s failed: %w", iface, err)
		}
	}
	return nil
}

func (b *LinuxBackend) RemoveFirewall(ctx context.Context, iface string) error {
	nftPath, err := findBin("nft", "/usr/sbin/nft", "/sbin/nft", "/usr/bin/nft")
	if err != nil {
		return fmt.Errorf("nft binary not found: %w", err)
	}
	tableName := NftTableName(iface)
	existing, showErr := runCmdOutput(ctx, nftPath, "list", "table", "inet", tableName)
	if showErr != nil {
		if isNotFoundErr(showErr) {
			return nil
		}
		return fmt.Errorf("failed to inspect nftables table inet %s before removal: %w", tableName, showErr)
	}
	if !HasNftOwnershipMarker(existing, iface) {
		return fmt.Errorf("refusing to remove unmanaged nftables table inet %s", tableName)
	}
	if err := runCmd(ctx, nftPath, "delete", "table", "inet", tableName); err != nil && !isNotFoundErr(err) {
		return fmt.Errorf("nft delete table failed: %w", err)
	}
	return nil
}

func flushOwnedTableAndRules(ctx context.Context, ipPath, iface string, routeTable int) error {
	tableStr := strconv.Itoa(routeTable)
	prio := policyRulePriority(routeTable)
	prioStr := strconv.Itoa(prio)

	if routeOut, rErr := runCmdOutput(ctx, ipPath, "-4", "route", "show", "table", tableStr); rErr == nil {
		if err := VerifyTableOwnedByInterface(routeOut, iface); err != nil {
			return err
		}
	} else if !isNotFoundErr(rErr) {
		return fmt.Errorf("failed to inspect route table %s: %w", tableStr, rErr)
	}

	ruleOut, ruleErr := runCmdOutput(ctx, ipPath, "-4", "rule", "show")
	if ruleErr != nil {
		return fmt.Errorf("failed to inspect ip rules: %w", ruleErr)
	}
	if err := VerifyRulesOwnedByTableAndPriority(ruleOut, routeTable, prio); err != nil {
		return err
	}

	// Remove all rules referencing this exact priority + table (bounded loop).
	for i := 0; i < 64; i++ {
		err := runCmd(ctx, ipPath, "rule", "del", "priority", prioStr, "lookup", tableStr)
		if err != nil {
			if isNotFoundErr(err) {
				break
			}
			return fmt.Errorf("ip rule del priority %s table %s failed: %w", prioStr, tableStr, err)
		}
	}
	if err := runCmd(ctx, ipPath, "route", "flush", "table", tableStr); err != nil && !isNotFoundErr(err) {
		return fmt.Errorf("ip route flush table %s failed: %w", tableStr, err)
	}
	return nil
}

func isNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "cannot find device") ||
		strings.Contains(msg, "no such file or directory") ||
		strings.Contains(msg, "no such process") ||
		strings.Contains(msg, "not found") ||
		strings.Contains(msg, "enoent") ||
		strings.Contains(msg, "esrch")
}

func isFileExistsErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "file exists") || strings.Contains(msg, "eexist")
}

func findBin(name string, fallbacks ...string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, cand := range fallbacks {
		if _, err := exec.LookPath(cand); err == nil {
			return cand, nil
		}
	}
	return "", exec.ErrNotFound
}

func runCmd(ctx context.Context, bin string, args ...string) error {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %s", bin, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func runCmdOutput(ctx context.Context, bin string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s failed: %s", bin, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func runWithInput(ctx context.Context, bin string, args []string, stdin string) error {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %s", bin, strings.TrimSpace(stderr.String()))
	}
	return nil
}

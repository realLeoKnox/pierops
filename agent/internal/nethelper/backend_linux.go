//go:build linux

package nethelper

import (
	"bytes"
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// LinuxBackend applies managed Fabric interface, dedicated policy routing table,
// per-interface IPv4 forwarding (hub only), and isolated nftables rules using
// fixed binaries with bounded timeouts and zero shell invocation.
// It never flushes host nftables, never touches default routes, and verifies
// actual kernel state after apply.
type LinuxBackend struct{}

func NewPlatformBackend() Backend { return &LinuxBackend{} }

// policyRulePriority maps dedicated routing table 51800..51899 to a stable,
// non-conflicting ip rule priority in 10000..10099 (higher priority than main 32766).
func policyRulePriority(routeTable int) int {
	return 10000 + (routeTable - DefaultMinRouteTable)
}

func (b *LinuxBackend) ApplyFirewall(ctx context.Context, spec InterfaceSpec) error {
	nftPath, err := findBin("nft", "/usr/sbin/nft", "/sbin/nft", "/usr/bin/nft")
	if err != nil {
		return fmt.Errorf("nft binary not found: %w", err)
	}
	if err := runWithInput(ctx, nftPath, []string{"-f", "-"}, RenderNftablesScript(spec)); err != nil {
		return err
	}
	// Verify the isolated table actually exists in kernel after apply.
	if _, err := runCmdOutput(ctx, nftPath, "list", "table", "inet", NftTableName(spec.Interface)); err != nil {
		return fmt.Errorf("post-apply nftables verification failed: %w", err)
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

	// 1. Check existing interface: refuse to take over a non-WireGuard interface!
	if details, showErr := runCmdOutput(ctx, ipPath, "-d", "link", "show", "dev", spec.Interface); showErr == nil {
		if !strings.Contains(details, "wireguard") {
			return fmt.Errorf("refusing to take over existing non-wireguard interface %s", spec.Interface)
		}
	} else if !isNotFoundErr(showErr) {
		return fmt.Errorf("failed to inspect interface %s: %w", spec.Interface, showErr)
	} else {
		if addErr := runCmd(ctx, ipPath, "link", "add", "dev", spec.Interface, "type", "wireguard"); addErr != nil && !isFileExistsErr(addErr) {
			return fmt.Errorf("ip link add %s failed: %w", spec.Interface, addErr)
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

	// 6. Configure dedicated routing table + scoped `ip rule` entries.
	tableStr := strconv.Itoa(spec.RouteTable)
	if err := flushTableAndRules(ctx, ipPath, spec.RouteTable); err != nil {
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

	// 7. Post-apply kernel state convergence verification.
	return verifyAppliedKernelState(ctx, ipPath, wgPath, spec)
}

func verifyAppliedKernelState(ctx context.Context, ipPath, wgPath string, spec InterfaceSpec) error {
	// Verify peer set in kernel matches desired peers exactly.
	actualPeersOut, err := runCmdOutput(ctx, wgPath, "show", spec.Interface, "peers")
	if err != nil {
		return fmt.Errorf("post-apply wg peer verification failed: %w", err)
	}
	actualSet := make(map[string]struct{})
	for _, line := range strings.Split(strings.TrimSpace(actualPeersOut), "\n") {
		if k := strings.TrimSpace(line); k != "" {
			actualSet[k] = struct{}{}
		}
	}
	if len(actualSet) != len(spec.Peers) {
		return fmt.Errorf("post-apply peer count mismatch: kernel=%d desired=%d", len(actualSet), len(spec.Peers))
	}
	for _, p := range spec.Peers {
		if _, ok := actualSet[strings.TrimSpace(p.PublicKey)]; !ok {
			return fmt.Errorf("post-apply missing desired peer in kernel")
		}
	}

	// Verify expected IPv4 address is present on the interface.
	addrPrefix, parseErr := netip.ParsePrefix(strings.TrimSpace(spec.AddressCIDR))
	if parseErr == nil {
		addrOut, err := runCmdOutput(ctx, ipPath, "-4", "addr", "show", "dev", spec.Interface)
		if err != nil {
			return fmt.Errorf("post-apply addr verification failed: %w", err)
		}
		if !strings.Contains(addrOut, addrPrefix.Addr().String()) {
			return fmt.Errorf("post-apply address %s not found on %s", addrPrefix.Addr().String(), spec.Interface)
		}
	}
	return nil
}

func (b *LinuxBackend) RemoveInterface(ctx context.Context, iface string, routeTable int) error {
	ipPath, err := findBin("ip", "/usr/sbin/ip", "/sbin/ip", "/usr/bin/ip")
	if err != nil {
		return fmt.Errorf("ip binary not found: %w", err)
	}
	if routeTable >= DefaultMinRouteTable && routeTable <= DefaultMaxRouteTable {
		if err := flushTableAndRules(ctx, ipPath, routeTable); err != nil {
			return err
		}
	}
	if err := runCmd(ctx, ipPath, "link", "del", "dev", iface); err != nil && !isNotFoundErr(err) {
		return fmt.Errorf("ip link del %s failed: %w", iface, err)
	}
	return nil
}

func (b *LinuxBackend) RemoveFirewall(ctx context.Context, iface string) error {
	nftPath, err := findBin("nft", "/usr/sbin/nft", "/sbin/nft", "/usr/bin/nft")
	if err != nil {
		return fmt.Errorf("nft binary not found: %w", err)
	}
	if err := runCmd(ctx, nftPath, "delete", "table", "inet", NftTableName(iface)); err != nil && !isNotFoundErr(err) {
		return fmt.Errorf("nft delete table failed: %w", err)
	}
	return nil
}

func flushTableAndRules(ctx context.Context, ipPath string, routeTable int) error {
	tableStr := strconv.Itoa(routeTable)
	prioStr := strconv.Itoa(policyRulePriority(routeTable))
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

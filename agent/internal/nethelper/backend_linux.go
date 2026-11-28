//go:build linux

package nethelper

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// LinuxBackend applies managed Fabric interface, dedicated routing table, and
// isolated nftables rules using fixed binaries with bounded timeouts and zero
// shell invocation. It never flushes host nftables or touches default routes.
type LinuxBackend struct{}

func NewPlatformBackend() Backend { return &LinuxBackend{} }

func (b *LinuxBackend) ApplyFirewall(ctx context.Context, spec InterfaceSpec) error {
	nftPath, err := findBin("nft", "/usr/sbin/nft", "/sbin/nft", "/usr/bin/nft")
	if err != nil {
		return fmt.Errorf("nft binary not found: %w", err)
	}
	// Minimal fail-closed isolation table scoped strictly to ManagedNftTable
	// and the dedicated pf* interface. Host firewall tables are untouched.
	script := fmt.Sprintf(`add table inet %s
delete table inet %s
table inet %s {
  chain forward {
    type filter hook forward priority 0; policy accept;
    iifname "%s" drop
    oifname "%s" drop
  }
}
`, ManagedNftTable, ManagedNftTable, ManagedNftTable, spec.Interface, spec.Interface)
	return runWithInput(ctx, nftPath, []string{"-f", "-"}, script)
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
	// Create interface if absent (idempotent).
	_ = runCmd(ctx, ipPath, "link", "add", "dev", spec.Interface, "type", "wireguard")
	if err := runCmd(ctx, wgPath, "set", spec.Interface, "private-key", privateKeyPath, "listen-port", strconv.Itoa(spec.ListenPort)); err != nil {
		return fmt.Errorf("wg set failed: %w", err)
	}
	// Idempotent peer reconciliation: remove stale peers not present in spec,
	// then upsert every desired peer with exact allowed-ips/endpoint/keepalive.
	desiredPeers := make(map[string]struct{}, len(spec.Peers))
	for _, peer := range spec.Peers {
		desiredPeers[strings.TrimSpace(peer.PublicKey)] = struct{}{}
	}
	if curPeersOut, err := runCmdOutput(ctx, wgPath, "show", spec.Interface, "peers"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(curPeersOut), "\n") {
			existingKey := strings.TrimSpace(line)
			if existingKey == "" {
				continue
			}
			if _, keep := desiredPeers[existingKey]; !keep {
				_ = runCmd(ctx, wgPath, "set", spec.Interface, "peer", existingKey, "remove")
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
	if err := runCmd(ctx, ipPath, "address", "replace", spec.AddressCIDR, "dev", spec.Interface); err != nil {
		return fmt.Errorf("ip address replace failed: %w", err)
	}
	if err := runCmd(ctx, ipPath, "link", "set", "up", "dev", spec.Interface); err != nil {
		return fmt.Errorf("ip link set up failed: %w", err)
	}
	tableStr := strconv.Itoa(spec.RouteTable)
	_ = runCmd(ctx, ipPath, "route", "flush", "table", tableStr)
	for _, route := range spec.AllowedRoutes {
		if err := runCmd(ctx, ipPath, "route", "replace", route, "dev", spec.Interface, "table", tableStr); err != nil {
			return fmt.Errorf("ip route replace %s failed: %w", route, err)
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
		_ = runCmd(ctx, ipPath, "route", "flush", "table", strconv.Itoa(routeTable))
	}
	_ = runCmd(ctx, ipPath, "link", "del", "dev", iface)
	return nil
}

func (b *LinuxBackend) RemoveFirewall(ctx context.Context, iface string) error {
	nftPath, err := findBin("nft", "/usr/sbin/nft", "/sbin/nft", "/usr/bin/nft")
	if err != nil {
		return nil
	}
	_ = runCmd(ctx, nftPath, "delete", "table", "inet", ManagedNftTable)
	return nil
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

package nethelper

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

type inspectionOutput struct{ buf bytes.Buffer }

func (o *inspectionOutput) Write(p []byte) (int, error) {
	if o.buf.Len()+len(p) > maxHelperRequestBytes {
		return 0, errInspection
	}
	return o.buf.Write(p)
}

func inspectOutput(ctx context.Context, bin string, args ...string) (string, error) {
	var out inspectionOutput
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = &out
	if cmd.Run() != nil {
		return "", errInspection
	}
	return out.buf.String(), nil
}

func (*LinuxBackend) inspectInterface(ctx context.Context, iface string) (v2.ManagedInspection, error) {
	var report v2.ManagedInspection
	ip, err := findBin("ip", "/usr/sbin/ip", "/sbin/ip", "/usr/bin/ip")
	if err != nil {
		return report, errInspection
	}
	link, err := inspectOutput(ctx, ip, "-d", "link", "show", "dev", iface)
	if err != nil || VerifyLinkState(link, iface) != nil {
		return report, errInspection
	}
	wg, err := findBin("wg", "/usr/bin/wg", "/usr/sbin/wg")
	if err != nil {
		return report, errInspection
	}
	public, err := inspectOutput(ctx, wg, "show", iface, "public-key")
	if err != nil {
		return report, errInspection
	}
	report.Fingerprint = v2.WireGuardFingerprint(strings.TrimSpace(public))
	if report.Fingerprint == "" {
		return report, errInspection
	}
	raw, err := inspectOutput(ctx, wg, "show", iface, "allowed-ips")
	if err != nil {
		return report, errInspection
	}
	report.Peers, err = parseInspectionPeers(raw)
	if err != nil {
		return report, errInspection
	}
	if f, err := os.ReadFile("/proc/sys/net/ipv4/conf/" + iface + "/forwarding"); err == nil {
		val := strings.TrimSpace(string(f))
		if val == "0" || val == "1" {
			enabled := val == "1"
			report.Forwarding = &enabled
		}
	}
	report.ForwardPolicy = "unknown"
	if nft, err := findBin("nft", "/usr/sbin/nft", "/sbin/nft"); err == nil {
		if raw, err := inspectOutput(ctx, nft, "-j", "list", "chain", "ip", "filter", "FORWARD"); err == nil {
			report.ForwardPolicy = forwardPolicy(raw)
		}
	}
	return report, nil
}

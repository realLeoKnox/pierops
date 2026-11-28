// Package wireguard implements strictly read-only WireGuard interface
// discovery for PierOps Fabric P7.
//
// Security invariant: private keys and preshared keys emitted by `wg show all
// dump` are discarded immediately during parsing and are never represented in
// structs, JSON payloads, logs, audit records, or error strings.
package wireguard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	StatusAvailable        = "available"
	StatusNoInterfaces     = "no_interfaces"
	StatusNotInstalled     = "not_installed"
	StatusPermissionDenied = "permission_denied"
	StatusUnsupported      = "unsupported"
	StatusError            = "error"

	defaultCommandTimeout = 5 * time.Second
	maxDumpBytes          = 256 * 1024
	maxInterfaces         = 64
	maxPeersPerInterface  = 512
)

// DiscoveryReport is the sanitized, read-only WireGuard observation returned
// by an Agent. It intentionally contains no private key or preshared key fields.
type DiscoveryReport struct {
	Status             string          `json:"status"`
	ObservedAt         time.Time       `json:"observed_at"`
	Platform           string          `json:"platform"`
	KernelModuleLoaded bool            `json:"kernel_module_loaded"`
	WGBinaryFound      bool            `json:"wg_binary_found"`
	ReadOnly           bool            `json:"read_only"`
	Managed            bool            `json:"managed"`
	InterfaceCount     int             `json:"interface_count"`
	PeerCount          int             `json:"peer_count"`
	Interfaces         []InterfaceInfo `json:"interfaces"`
	Note               string          `json:"note,omitempty"`
}

// InterfaceInfo describes one observed WireGuard interface without its private key.
type InterfaceInfo struct {
	Name       string     `json:"name"`
	PublicKey  string     `json:"public_key"`
	ListenPort int        `json:"listen_port"`
	FwMark     string     `json:"fwmark,omitempty"`
	Addresses  []string   `json:"addresses,omitempty"`
	PeerCount  int        `json:"peer_count"`
	Peers      []PeerInfo `json:"peers"`
}

// PeerInfo describes one observed WireGuard peer without its preshared key.
type PeerInfo struct {
	PublicKey              string   `json:"public_key"`
	PresharedKeySet        bool     `json:"preshared_key_set"`
	Endpoint               string   `json:"endpoint,omitempty"`
	AllowedIPs             []string `json:"allowed_ips,omitempty"`
	LatestHandshakeUnix    int64    `json:"latest_handshake_unix"`
	HandshakeAgeSec        *int64   `json:"handshake_age_sec,omitempty"`
	RxBytes                int64    `json:"rx_bytes"`
	TxBytes                int64    `json:"tx_bytes"`
	PersistentKeepaliveSec int      `json:"persistent_keepalive_sec"`
}

type probeDeps struct {
	goos           string
	now            func() time.Time
	hasKernelMod   func() bool
	lookPathWG     func() (string, error)
	runWGDump      func(ctx context.Context, wgPath string) (stdout []byte, stderr []byte, err error)
	interfaceAddrs func(name string) []string
}

func defaultDeps() probeDeps {
	return probeDeps{
		goos:           runtime.GOOS,
		now:            func() time.Time { return time.Now().UTC() },
		hasKernelMod:   detectKernelModule,
		lookPathWG:     findWGBinary,
		runWGDump:      execWGDump,
		interfaceAddrs: lookupInterfaceAddrs,
	}
}

// Discover performs a read-only observation of existing WireGuard interfaces
// on the local host without modifying any interface, route, or firewall state.
func Discover(ctx context.Context) DiscoveryReport {
	return discoverWithDeps(ctx, defaultDeps())
}

func discoverWithDeps(ctx context.Context, deps probeDeps) DiscoveryReport {
	now := deps.now()
	report := DiscoveryReport{
		ObservedAt: now,
		Platform:   deps.goos,
		ReadOnly:   true,
		Managed:    false,
		Interfaces: []InterfaceInfo{},
	}
	if deps.goos != "linux" {
		report.Status = StatusUnsupported
		report.Note = "PierOps Fabric WireGuard discovery is currently supported on Linux hosts only."
		return report
	}

	report.KernelModuleLoaded = deps.hasKernelMod()
	wgPath, err := deps.lookPathWG()
	if err != nil {
		report.Status = StatusNotInstalled
		report.WGBinaryFound = false
		if report.KernelModuleLoaded {
			report.Note = "WireGuard kernel module is loaded, but the `wg` CLI (wireguard-tools) was not found."
		} else {
			report.Note = "WireGuard tools (`wg`) are not installed on this host."
		}
		return report
	}
	report.WGBinaryFound = true

	cmdCtx, cancel := context.WithTimeout(ctx, defaultCommandTimeout)
	defer cancel()
	stdout, stderr, err := deps.runWGDump(cmdCtx, wgPath)
	if err != nil {
		if isPermissionError(err, stderr) {
			report.Status = StatusPermissionDenied
			report.Note = "Permission denied reading WireGuard kernel state. Reading netlink state requires CAP_NET_ADMIN (or root); P7 does not elevate an unprivileged Agent, and P8 will isolate privileged access into net-helper."
			return report
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			report.Status = StatusError
			report.Note = "Timed out while reading WireGuard interface state."
			return report
		}
		report.Status = StatusError
		report.Note = "Failed to query WireGuard state via `wg show all dump`."
		return report
	}

	interfaces, parseErr := ParseShowAllDump(stdout, now, deps.interfaceAddrs)
	if parseErr != nil {
		report.Status = StatusError
		report.Note = "Failed to parse WireGuard state output."
		return report
	}
	report.Interfaces = interfaces
	report.InterfaceCount = len(interfaces)
	for _, iface := range interfaces {
		report.PeerCount += iface.PeerCount
	}
	if len(interfaces) == 0 {
		report.Status = StatusNoInterfaces
		report.Note = "WireGuard tools are available, and no active WireGuard interfaces were detected."
		return report
	}
	report.Status = StatusAvailable
	return report
}

// ParseShowAllDump parses the tab-separated output of `wg show all dump`.
// Private keys (interface column 1) and preshared keys (peer column 2) are
// discarded immediately and never stored or echoed.
func ParseShowAllDump(raw []byte, now time.Time, addrLookup func(string) []string) ([]InterfaceInfo, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return []InterfaceInfo{}, nil
	}

	interfaces := make([]InterfaceInfo, 0, 4)
	indexByName := make(map[string]int, 4)
	lines := strings.Split(trimmed, "\n")

	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		switch len(fields) {
		case 5:
			// Interface line:
			// [0] interface, [1] private-key (DISCARDED), [2] public-key, [3] listen-port, [4] fwmark
			if len(interfaces) >= maxInterfaces {
				continue
			}
			name := strings.TrimSpace(fields[0])
			if name == "" {
				continue
			}
			// Explicitly discard fields[1] (private key).
			pubKey := normalizeNone(fields[2])
			port, _ := strconv.Atoi(strings.TrimSpace(fields[3]))
			fwmark := normalizeNone(fields[4])
			if fwmark == "off" {
				fwmark = ""
			}
			var addrs []string
			if addrLookup != nil {
				addrs = addrLookup(name)
			}
			if idx, exists := indexByName[name]; exists {
				interfaces[idx].PublicKey = pubKey
				interfaces[idx].ListenPort = port
				interfaces[idx].FwMark = fwmark
				interfaces[idx].Addresses = addrs
			} else {
				indexByName[name] = len(interfaces)
				interfaces = append(interfaces, InterfaceInfo{
					Name:       name,
					PublicKey:  pubKey,
					ListenPort: port,
					FwMark:     fwmark,
					Addresses:  addrs,
					Peers:      []PeerInfo{},
				})
			}

		case 9:
			// Peer line:
			// [0] interface, [1] public-key, [2] preshared-key (DISCARDED),
			// [3] endpoint, [4] allowed-ips, [5] latest-handshake,
			// [6] transfer-rx, [7] transfer-tx, [8] persistent-keepalive
			name := strings.TrimSpace(fields[0])
			idx, exists := indexByName[name]
			if !exists {
				if len(interfaces) >= maxInterfaces {
					continue
				}
				idx = len(interfaces)
				indexByName[name] = idx
				interfaces = append(interfaces, InterfaceInfo{
					Name:  name,
					Peers: []PeerInfo{},
				})
			}
			if len(interfaces[idx].Peers) >= maxPeersPerInterface {
				continue
			}
			pubKey := normalizeNone(fields[1])
			// Explicitly discard fields[2] (preshared key), retaining only a boolean indicator.
			pskSet := normalizeNone(fields[2]) != ""
			endpoint := normalizeNone(fields[3])
			allowedIPs := parseAllowedIPs(fields[4])
			handshakeUnix, _ := strconv.ParseInt(strings.TrimSpace(fields[5]), 10, 64)
			var handshakeAge *int64
			if handshakeUnix > 0 {
				age := now.Unix() - handshakeUnix
				if age < 0 {
					age = 0
				}
				handshakeAge = &age
			}
			rxBytes, _ := strconv.ParseInt(strings.TrimSpace(fields[6]), 10, 64)
			txBytes, _ := strconv.ParseInt(strings.TrimSpace(fields[7]), 10, 64)
			keepalive := 0
			if rawKA := normalizeNone(fields[8]); rawKA != "" && rawKA != "off" {
				keepalive, _ = strconv.Atoi(rawKA)
			}

			interfaces[idx].Peers = append(interfaces[idx].Peers, PeerInfo{
				PublicKey:              pubKey,
				PresharedKeySet:        pskSet,
				Endpoint:               endpoint,
				AllowedIPs:             allowedIPs,
				LatestHandshakeUnix:    handshakeUnix,
				HandshakeAgeSec:        handshakeAge,
				RxBytes:                rxBytes,
				TxBytes:                txBytes,
				PersistentKeepaliveSec: keepalive,
			})
			interfaces[idx].PeerCount = len(interfaces[idx].Peers)
		}
	}
	return interfaces, nil
}

func normalizeNone(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "(none)" {
		return ""
	}
	return s
}

func parseAllowedIPs(raw string) []string {
	s := normalizeNone(raw)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func detectKernelModule() bool {
	if _, err := os.Stat("/sys/module/wireguard"); err == nil {
		return true
	}
	return false
}

func findWGBinary() (string, error) {
	if path, err := exec.LookPath("wg"); err == nil {
		return path, nil
	}
	for _, candidate := range []string{"/usr/bin/wg", "/usr/sbin/wg", "/sbin/wg", "/bin/wg", "/usr/local/bin/wg"} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			return candidate, nil
		}
	}
	return "", exec.ErrNotFound
}

func execWGDump(ctx context.Context, wgPath string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, wgPath, "show", "all", "dump")
	var stdout, stderr limitedBuffer
	stdout.limit = maxDumpBytes
	stderr.limit = 4096
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() < b.limit {
		remaining := b.limit - b.buf.Len()
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) Bytes() []byte {
	return b.buf.Bytes()
}

func isPermissionError(err error, stderr []byte) bool {
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	msg := strings.ToLower(string(stderr) + " " + err.Error())
	return strings.Contains(msg, "operation not permitted") ||
		strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "eperm") ||
		strings.Contains(msg, "eacces")
}

func lookupInterfaceAddrs(name string) []string {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(addrs))
	for _, addr := range addrs {
		if s := strings.TrimSpace(addr.String()); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// DiscardReader is kept unexported via io; ensure io import is not unused if refactored.
var _ = io.Discard

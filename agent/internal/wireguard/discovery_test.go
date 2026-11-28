package wireguard

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestParseShowAllDumpRedactsSecretsAndParsesPeers(t *testing.T) {
	const (
		secretPrivKey = "SECRET_PRIVATE_KEY_MUST_NEVER_LEAK_012345678="
		secretPSK     = "SECRET_PRESHARED_KEY_MUST_NEVER_LEAK_9876543="
		ifacePubKey   = "PUBLIC_KEY_IFACE_WG0_ABCDEF0123456789ABCDEF="
		peer1PubKey   = "PUBLIC_KEY_PEER1_ABCDEF0123456789ABCDEF0123="
		peer2PubKey   = "PUBLIC_KEY_PEER2_ABCDEF0123456789ABCDEF0123="
	)

	now := time.Unix(1800000100, 0).UTC()
	dump := strings.Join([]string{
		"wg0\t" + secretPrivKey + "\t" + ifacePubKey + "\t51820\toff",
		"wg0\t" + peer1PubKey + "\t" + secretPSK + "\t203.0.113.10:51820\t10.66.0.2/32,10.66.1.0/24\t1800000040\t12345\t67890\t25",
		"wg0\t" + peer2PubKey + "\t(none)\t(none)\t10.66.0.3/32\t0\t0\t0\toff",
		"wg-empty\t" + secretPrivKey + "\tPUBLIC_KEY_EMPTY_IFACE=\t51821\t0x100",
	}, "\n")

	ifaces, err := ParseShowAllDump([]byte(dump), now, func(name string) []string {
		if name == "wg0" {
			return []string{"10.66.0.1/24"}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ParseShowAllDump failed: %v", err)
	}
	if len(ifaces) != 2 {
		t.Fatalf("expected 2 interfaces, got %d", len(ifaces))
	}

	wg0 := ifaces[0]
	if wg0.Name != "wg0" || wg0.PublicKey != ifacePubKey || wg0.ListenPort != 51820 || wg0.FwMark != "" {
		t.Fatalf("unexpected wg0 metadata: %+v", wg0)
	}
	if len(wg0.Addresses) != 1 || wg0.Addresses[0] != "10.66.0.1/24" {
		t.Fatalf("unexpected wg0 addresses: %+v", wg0.Addresses)
	}
	if wg0.PeerCount != 2 || len(wg0.Peers) != 2 {
		t.Fatalf("expected 2 peers on wg0, got %d", wg0.PeerCount)
	}

	p1 := wg0.Peers[0]
	if p1.PublicKey != peer1PubKey || !p1.PresharedKeySet || p1.Endpoint != "203.0.113.10:51820" {
		t.Fatalf("unexpected peer1: %+v", p1)
	}
	if len(p1.AllowedIPs) != 2 || p1.AllowedIPs[0] != "10.66.0.2/32" || p1.AllowedIPs[1] != "10.66.1.0/24" {
		t.Fatalf("unexpected peer1 allowed_ips: %+v", p1.AllowedIPs)
	}
	if p1.HandshakeAgeSec == nil || *p1.HandshakeAgeSec != 60 {
		t.Fatalf("expected handshake age 60s, got %+v", p1.HandshakeAgeSec)
	}
	if p1.RxBytes != 12345 || p1.TxBytes != 67890 || p1.PersistentKeepaliveSec != 25 {
		t.Fatalf("unexpected peer1 counters: %+v", p1)
	}

	p2 := wg0.Peers[1]
	if p2.PresharedKeySet || p2.Endpoint != "" || p2.LatestHandshakeUnix != 0 || p2.HandshakeAgeSec != nil || p2.PersistentKeepaliveSec != 0 {
		t.Fatalf("unexpected idle peer2: %+v", p2)
	}

	wgEmpty := ifaces[1]
	if wgEmpty.Name != "wg-empty" || wgEmpty.FwMark != "0x100" || wgEmpty.PeerCount != 0 {
		t.Fatalf("unexpected empty interface: %+v", wgEmpty)
	}

	encoded, err := json.Marshal(ifaces)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	jsonStr := string(encoded)
	if strings.Contains(jsonStr, secretPrivKey) {
		t.Fatal("private key leaked into JSON output")
	}
	if strings.Contains(jsonStr, secretPSK) {
		t.Fatal("preshared key leaked into JSON output")
	}
}

func TestDiscoverStatusClassification(t *testing.T) {
	now := func() time.Time { return time.Unix(1800000100, 0).UTC() }

	t.Run("unsupported_platform", func(t *testing.T) {
		r := discoverWithDeps(context.Background(), probeDeps{goos: "windows", now: now})
		if r.Status != StatusUnsupported || !r.ReadOnly || r.Managed {
			t.Fatalf("unexpected unsupported report: %+v", r)
		}
	})

	t.Run("not_installed", func(t *testing.T) {
		r := discoverWithDeps(context.Background(), probeDeps{
			goos:         "linux",
			now:          now,
			hasKernelMod: func() bool { return false },
			lookPathWG:   func() (string, error) { return "", exec.ErrNotFound },
		})
		if r.Status != StatusNotInstalled || r.WGBinaryFound {
			t.Fatalf("unexpected not_installed report: %+v", r)
		}
	})

	t.Run("permission_denied", func(t *testing.T) {
		r := discoverWithDeps(context.Background(), probeDeps{
			goos:         "linux",
			now:          now,
			hasKernelMod: func() bool { return true },
			lookPathWG:   func() (string, error) { return "/usr/bin/wg", nil },
			runWGDump: func(ctx context.Context, wgPath string) ([]byte, []byte, error) {
				return nil, []byte("Unable to access interface: Operation not permitted\n"), errors.New("exit status 1")
			},
		})
		if r.Status != StatusPermissionDenied || !r.KernelModuleLoaded || !r.WGBinaryFound {
			t.Fatalf("unexpected permission_denied report: %+v", r)
		}
	})

	t.Run("no_interfaces", func(t *testing.T) {
		r := discoverWithDeps(context.Background(), probeDeps{
			goos:         "linux",
			now:          now,
			hasKernelMod: func() bool { return true },
			lookPathWG:   func() (string, error) { return "/usr/bin/wg", nil },
			runWGDump: func(ctx context.Context, wgPath string) ([]byte, []byte, error) {
				return []byte(""), nil, nil
			},
			interfaceAddrs: func(string) []string { return nil },
		})
		if r.Status != StatusNoInterfaces || r.InterfaceCount != 0 || r.PeerCount != 0 {
			t.Fatalf("unexpected no_interfaces report: %+v", r)
		}
	})

	t.Run("available_redacts_secrets_in_full_report", func(t *testing.T) {
		const secretPriv = "NEVER_SHOW_PRIV_KEY_XYZ="
		r := discoverWithDeps(context.Background(), probeDeps{
			goos:         "linux",
			now:          now,
			hasKernelMod: func() bool { return true },
			lookPathWG:   func() (string, error) { return "/usr/bin/wg", nil },
			runWGDump: func(ctx context.Context, wgPath string) ([]byte, []byte, error) {
				return []byte("wg0\t" + secretPriv + "\tPUB_IFACE=\t51820\toff\n"), nil, nil
			},
			interfaceAddrs: func(string) []string { return []string{"10.66.0.1/24"} },
		})
		if r.Status != StatusAvailable || r.InterfaceCount != 1 || r.PeerCount != 0 || !r.ReadOnly || r.Managed {
			t.Fatalf("unexpected available report: %+v", r)
		}
		raw, _ := json.Marshal(r)
		if strings.Contains(string(raw), secretPriv) {
			t.Fatal("private key leaked into DiscoveryReport JSON")
		}
	})
}

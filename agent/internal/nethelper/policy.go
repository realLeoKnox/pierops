// Package nethelper implements the isolated PierOps Fabric privileged helper
// (P8 Foundation): strict local allowlist validation, local X25519 key
// generation (0600, private key never exported), transactional apply/commit
// with automatic local rollback on timeout or crash/restart, and independent
// Hub Ed25519 ticket verification over a peer-credential-checked Unix socket.
package nethelper

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

const (
	DefaultSocketPath        = "/run/pierops/net-helper.sock"
	DefaultStateDir          = "/var/lib/pierops-net-helper"
	DefaultMinRouteTable     = 51800
	DefaultMaxRouteTable     = 51899
	DefaultConfirmTimeoutSec = 60
	MinConfirmTimeoutSec     = 10
	MaxConfirmTimeoutSec     = 300
	ManagedNftTable          = "pierops_fabric"
)

var (
	validManagedIface = regexp.MustCompile(`^pf[0-9]{1,2}$`)
	validOpID         = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)

	privateIPv4Blocks = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("100.64.0.0/10"),
	}
)

// Policy defines the host-local security boundaries enforced independently by
// pierops-net-helper. Hub can never widen these limits remotely.
type Policy struct {
	AllowInspection   bool     `json:"allow_inspection,omitempty"`
	NodeUUID          string   `json:"node_uuid"`
	HubPublicKey      string   `json:"hub_public_key"`
	SocketPath        string   `json:"socket_path"`
	StateDir          string   `json:"state_dir"`
	AllowedInterfaces []string `json:"allowed_interfaces,omitempty"`
	AllowedCIDRs      []string `json:"allowed_cidrs"`
	MinRouteTable     int      `json:"min_route_table,omitempty"`
	MaxRouteTable     int      `json:"max_route_table,omitempty"`
	ConfirmTimeoutSec int      `json:"confirm_timeout_sec,omitempty"`
	AllowedUIDs       []int    `json:"allowed_uids,omitempty"`
}

// PeerSpec describes one allowlist-validated WireGuard peer on a managed
// Fabric interface. AllowedIPs must stay strictly within local allowed_cidrs.
type PeerSpec struct {
	PublicKey              string   `json:"public_key"`
	Endpoint               string   `json:"endpoint,omitempty"`
	AllowedIPs             []string `json:"allowed_ips"`
	PersistentKeepaliveSec int      `json:"persistent_keepalive_sec,omitempty"`
}

// ACLRuleSpec describes one default-deny allowlist rule enforced inside the
// dedicated per-interface nftables table (`inet pierops_fabric_<iface>`).
type ACLRuleSpec struct {
	SrcCIDR  string `json:"src_cidr"`
	DstCIDR  string `json:"dst_cidr"`
	Protocol string `json:"protocol"` // tcp | udp | icmp
	Ports    []int  `json:"ports,omitempty"`
}

// InterfaceSpec is the structured, allowlist-validated interface configuration
// applied by pierops-net-helper. Arbitrary shell commands, raw nft scripts,
// and default routes are never accepted.
type InterfaceSpec struct {
	Interface         string        `json:"interface"`
	AddressCIDR       string        `json:"address_cidr"`
	ListenPort        int           `json:"listen_port"`
	RouteTable        int           `json:"route_table"`
	AllowedRoutes     []string      `json:"allowed_routes,omitempty"`
	Peers             []PeerSpec    `json:"peers,omitempty"`
	ACLRules          []ACLRuleSpec `json:"acl_rules,omitempty"`
	EnableForwarding  bool          `json:"enable_forwarding,omitempty"`
	Revision          int64         `json:"revision"`
	OperationID       string        `json:"operation_id"`
	ConfirmTimeoutSec int           `json:"confirm_timeout_sec,omitempty"`
}

func (p *Policy) Normalize() error {
	if strings.TrimSpace(p.SocketPath) == "" {
		p.SocketPath = DefaultSocketPath
	}
	if strings.TrimSpace(p.StateDir) == "" {
		p.StateDir = DefaultStateDir
	}
	if p.MinRouteTable == 0 {
		p.MinRouteTable = DefaultMinRouteTable
	}
	if p.MaxRouteTable == 0 {
		p.MaxRouteTable = DefaultMaxRouteTable
	}
	if p.MinRouteTable < 1000 || p.MaxRouteTable < p.MinRouteTable || p.MaxRouteTable > 65000 {
		return errors.New("invalid route table range in helper policy")
	}
	if p.ConfirmTimeoutSec == 0 {
		p.ConfirmTimeoutSec = DefaultConfirmTimeoutSec
	}
	if p.ConfirmTimeoutSec < MinConfirmTimeoutSec || p.ConfirmTimeoutSec > MaxConfirmTimeoutSec {
		return fmt.Errorf("confirm_timeout_sec must be between %d and %d", MinConfirmTimeoutSec, MaxConfirmTimeoutSec)
	}
	if len(p.AllowedCIDRs) == 0 {
		return errors.New("helper policy requires at least one allowed_cidrs prefix")
	}
	for _, raw := range p.AllowedCIDRs {
		if _, err := parsePrivatePrefix(raw); err != nil {
			return fmt.Errorf("invalid allowed_cidrs entry %q: %w", raw, err)
		}
	}
	for _, iface := range p.AllowedInterfaces {
		if !validManagedIface.MatchString(strings.TrimSpace(iface)) {
			return fmt.Errorf("allowed interface %q must match pf0..pf99", iface)
		}
	}
	return nil
}

// ValidateInterfaceName verifies that an interface name is a dedicated PierOps
// Fabric interface (`pf0`..`pf99`) and permitted by the local allowlist.
func (p *Policy) ValidateInterfaceName(name string) error {
	name = strings.TrimSpace(name)
	if !validManagedIface.MatchString(name) {
		return fmt.Errorf("interface %q is outside managed pf0..pf99 namespace", name)
	}
	if len(p.AllowedInterfaces) > 0 {
		for _, allowed := range p.AllowedInterfaces {
			if strings.TrimSpace(allowed) == name {
				return nil
			}
		}
		return fmt.Errorf("interface %q is not in local allowed_interfaces", name)
	}
	return nil
}

// ValidateSpec verifies that a desired interface configuration obeys all local
// helper boundaries: managed interface name, private IPv4 within allowed CIDRs,
// non-default routes only, dedicated routing table, and valid operation metadata.
func (p *Policy) ValidateSpec(spec InterfaceSpec) error {
	if err := p.ValidateInterfaceName(spec.Interface); err != nil {
		return err
	}
	if !validOpID.MatchString(strings.TrimSpace(spec.OperationID)) {
		return errors.New("invalid operation_id")
	}
	if spec.Revision <= 0 {
		return errors.New("revision must be positive")
	}
	if spec.ListenPort < 1024 || spec.ListenPort > 65535 {
		return errors.New("listen_port must be within 1024..65535")
	}
	if spec.RouteTable < p.MinRouteTable || spec.RouteTable > p.MaxRouteTable {
		return fmt.Errorf("route_table %d outside allowed range %d..%d", spec.RouteTable, p.MinRouteTable, p.MaxRouteTable)
	}
	if spec.ConfirmTimeoutSec != 0 && (spec.ConfirmTimeoutSec < MinConfirmTimeoutSec || spec.ConfirmTimeoutSec > MaxConfirmTimeoutSec) {
		return fmt.Errorf("confirm_timeout_sec must be between %d and %d", MinConfirmTimeoutSec, MaxConfirmTimeoutSec)
	}

	addrPrefix, err := netip.ParsePrefix(strings.TrimSpace(spec.AddressCIDR))
	if err != nil || !addrPrefix.Addr().Is4() || addrPrefix.Bits() < 16 || addrPrefix.Bits() > 32 {
		return errors.New("address_cidr must be a valid IPv4 host/prefix (/16../32)")
	}
	if !p.prefixAllowed(addrPrefix.Masked()) {
		return fmt.Errorf("address_cidr %q is outside local allowed_cidrs", spec.AddressCIDR)
	}

	for _, rawRoute := range spec.AllowedRoutes {
		rp, err := parsePrivatePrefix(rawRoute)
		if err != nil {
			return fmt.Errorf("forbidden route %q: %w", rawRoute, err)
		}
		if !p.prefixAllowed(rp) {
			return fmt.Errorf("route %q is outside local allowed_cidrs", rawRoute)
		}
	}

	if len(spec.Peers) > 256 {
		return errors.New("peer count exceeds local helper limit (256)")
	}
	seenPeerKeys := make(map[string]struct{}, len(spec.Peers))
	var peerPrefixes []netip.Prefix
	for i, peer := range spec.Peers {
		pk := strings.TrimSpace(peer.PublicKey)
		rawKey, decErr := base64.StdEncoding.DecodeString(pk)
		if decErr != nil || len(rawKey) != 32 {
			return fmt.Errorf("peer[%d] has invalid WireGuard public key", i)
		}
		if _, dup := seenPeerKeys[pk]; dup {
			return fmt.Errorf("duplicate peer public key at index %d", i)
		}
		seenPeerKeys[pk] = struct{}{}
		if peer.PersistentKeepaliveSec < 0 || peer.PersistentKeepaliveSec > 300 {
			return fmt.Errorf("peer[%d] persistent_keepalive_sec must be within 0..300", i)
		}
		if ep := strings.TrimSpace(peer.Endpoint); ep != "" {
			host, portStr, splitErr := net.SplitHostPort(ep)
			if splitErr != nil || strings.TrimSpace(host) == "" {
				return fmt.Errorf("peer[%d] has invalid endpoint %q", i, ep)
			}
			portNum, convErr := strconv.Atoi(portStr)
			if convErr != nil || portNum < 1 || portNum > 65535 {
				return fmt.Errorf("peer[%d] endpoint port out of range", i)
			}
		}
		if len(peer.AllowedIPs) == 0 {
			return fmt.Errorf("peer[%d] requires at least one allowed_ips prefix", i)
		}
		for _, rawAllowed := range peer.AllowedIPs {
			ap, apErr := parsePrivatePrefix(rawAllowed)
			if apErr != nil {
				return fmt.Errorf("peer[%d] forbidden allowed_ips %q: %w", i, rawAllowed, apErr)
			}
			if !p.prefixAllowed(ap) {
				return fmt.Errorf("peer[%d] allowed_ips %q is outside local allowed_cidrs", i, rawAllowed)
			}
			// Anti-spoofing: a peer with /32 must never claim this node's own IP,
			// and distinct peers must not overlap AllowedIPs on the same interface.
			if ap.Bits() == 32 && ap.Addr() == addrPrefix.Addr() {
				return fmt.Errorf("peer[%d] allowed_ips %q spoofs local interface address", i, rawAllowed)
			}
			for _, prev := range peerPrefixes {
				if prev.Overlaps(ap) {
					return fmt.Errorf("peer[%d] allowed_ips %q overlaps another peer prefix %s", i, rawAllowed, prev.String())
				}
			}
			peerPrefixes = append(peerPrefixes, ap)
		}
	}

	if len(spec.ACLRules) > 64 {
		return errors.New("acl_rules count exceeds local helper limit (64)")
	}
	for i, rule := range spec.ACLRules {
		src, sErr := parsePrivatePrefix(rule.SrcCIDR)
		if sErr != nil || !p.prefixAllowed(src) {
			return fmt.Errorf("acl[%d] src_cidr %q is forbidden or outside local allowed_cidrs", i, rule.SrcCIDR)
		}
		dst, dErr := parsePrivatePrefix(rule.DstCIDR)
		if dErr != nil || !p.prefixAllowed(dst) {
			return fmt.Errorf("acl[%d] dst_cidr %q is forbidden or outside local allowed_cidrs", i, rule.DstCIDR)
		}
		proto := strings.ToLower(strings.TrimSpace(rule.Protocol))
		switch proto {
		case "tcp", "udp":
			if len(rule.Ports) == 0 || len(rule.Ports) > 32 {
				return fmt.Errorf("acl[%d] %s rule requires 1..32 ports", i, proto)
			}
			for _, port := range rule.Ports {
				if port < 1 || port > 65535 {
					return fmt.Errorf("acl[%d] port %d out of range 1..65535", i, port)
				}
			}
		case "icmp":
			if len(rule.Ports) != 0 {
				return fmt.Errorf("acl[%d] icmp rule must not specify ports", i)
			}
		default:
			return fmt.Errorf("acl[%d] unsupported protocol %q (allowed: tcp, udp, icmp)", i, rule.Protocol)
		}
	}
	return nil
}

func (p *Policy) prefixAllowed(target netip.Prefix) bool {
	target = target.Masked()
	if !target.Addr().Is4() || target.Bits() == 0 {
		return false
	}
	for _, raw := range p.AllowedCIDRs {
		allowed, err := parsePrivatePrefix(raw)
		if err != nil {
			continue
		}
		if allowed.Contains(target.Addr()) && target.Bits() >= allowed.Bits() {
			return true
		}
	}
	return false
}

func parsePrivatePrefix(raw string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil {
		return netip.Prefix{}, errors.New("invalid CIDR syntax")
	}
	prefix = prefix.Masked()
	if !prefix.Addr().Is4() {
		return netip.Prefix{}, errors.New("only IPv4 prefixes are permitted in P8")
	}
	if prefix.Bits() == 0 {
		return netip.Prefix{}, errors.New("default route 0.0.0.0/0 is forbidden")
	}
	for _, block := range privateIPv4Blocks {
		if block.Contains(prefix.Addr()) && prefix.Bits() >= block.Bits() {
			return prefix, nil
		}
	}
	return netip.Prefix{}, errors.New("prefix must be within private RFC1918 or 100.64.0.0/10 space")
}

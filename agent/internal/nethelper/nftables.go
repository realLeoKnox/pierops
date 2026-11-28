package nethelper

import (
	"fmt"
	"strconv"
	"strings"
)

// NftTableName returns the isolated per-interface nftables table name so
// multiple managed Fabric networks never overwrite each other and host
// firewall tables are never flushed.
func NftTableName(iface string) string {
	return ManagedNftTable + "_" + strings.TrimSpace(iface)
}

// RenderNftablesScript compiles a validated InterfaceSpec into a strict
// default-deny nftables ruleset scoped solely to `inet pierops_fabric_<iface>`.
//
// Direction guarantees:
//   - input:   only established/related or explicit ACLRules arriving on <iface>; default drop.
//   - forward: only established/related or explicit ACLRules strictly staying within
//     iifname <iface> AND oifname <iface> (prevents cross-network or host-NIC forwarding);
//     default drop on any traffic entering or leaving <iface>.
//   - output:  only traffic leaving <iface> destined for spec.AllowedRoutes (prevents
//     accidental egress leakage out the managed tunnel); default drop.
func RenderNftablesScript(spec InterfaceSpec) string {
	table := NftTableName(spec.Interface)
	marker := InterfaceOwnershipMarker(spec.Interface)
	var b strings.Builder
	fmt.Fprintf(&b, "add table inet %s\n", table)
	fmt.Fprintf(&b, "delete table inet %s\n", table)
	fmt.Fprintf(&b, "table inet %s {\n", table)

	// Input chain: default-deny traffic arriving on the managed Fabric interface
	// unless established/related or explicitly permitted by ACLRules.
	b.WriteString("  chain input {\n")
	b.WriteString("    type filter hook input priority 0; policy accept;\n")
	fmt.Fprintf(&b, "    iifname \"%s\" ct state established,related accept\n", spec.Interface)
	for _, rule := range spec.ACLRules {
		writeNFTAllowRule(&b, spec.Interface, false, rule)
	}
	fmt.Fprintf(&b, "    iifname \"%s\" drop comment \"%s\"\n", spec.Interface, marker)
	b.WriteString("  }\n")

	// Forward chain: default-deny cross-peer forwarding on the managed interface.
	// Explicit allow rules require BOTH iifname and oifname to be <iface>,
	// enforcing strict isolation from other Fabric networks and host NICs.
	b.WriteString("  chain forward {\n")
	b.WriteString("    type filter hook forward priority 0; policy accept;\n")
	fmt.Fprintf(&b, "    iifname \"%s\" oifname \"%s\" ct state established,related accept\n", spec.Interface, spec.Interface)
	if spec.EnableForwarding {
		for _, rule := range spec.ACLRules {
			writeNFTAllowRule(&b, spec.Interface, true, rule)
		}
	}
	fmt.Fprintf(&b, "    iifname \"%s\" drop comment \"%s\"\n", spec.Interface, marker)
	fmt.Fprintf(&b, "    oifname \"%s\" drop comment \"%s\"\n", spec.Interface, marker)
	b.WriteString("  }\n")

	// Output chain: only allow host-originated traffic out <iface> towards
	// explicitly allowed Fabric routes.
	b.WriteString("  chain output {\n")
	b.WriteString("    type filter hook output priority 0; policy accept;\n")
	for _, route := range spec.AllowedRoutes {
		fmt.Fprintf(&b, "    oifname \"%s\" ip daddr %s accept\n", spec.Interface, strings.TrimSpace(route))
	}
	fmt.Fprintf(&b, "    oifname \"%s\" drop comment \"%s\"\n", spec.Interface, marker)
	b.WriteString("  }\n")
	b.WriteString("}\n")
	return b.String()
}

func writeNFTAllowRule(b *strings.Builder, iface string, forward bool, rule ACLRuleSpec) {
	proto := strings.ToLower(strings.TrimSpace(rule.Protocol))
	src := strings.TrimSpace(rule.SrcCIDR)
	dst := strings.TrimSpace(rule.DstCIDR)
	ifaceMatch := fmt.Sprintf("iifname \"%s\"", iface)
	if forward {
		ifaceMatch = fmt.Sprintf("iifname \"%s\" oifname \"%s\"", iface, iface)
	}
	switch proto {
	case "tcp", "udp":
		ports := make([]string, 0, len(rule.Ports))
		for _, p := range rule.Ports {
			ports = append(ports, strconv.Itoa(p))
		}
		fmt.Fprintf(b, "    %s ip saddr %s ip daddr %s %s dport { %s } accept\n",
			ifaceMatch, src, dst, proto, strings.Join(ports, ", "))
	case "icmp":
		fmt.Fprintf(b, "    %s ip saddr %s ip daddr %s icmp type { echo-request, echo-reply } accept\n",
			ifaceMatch, src, dst)
	}
}

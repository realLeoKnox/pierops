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
func RenderNftablesScript(spec InterfaceSpec) string {
	table := NftTableName(spec.Interface)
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
		writeNFTAllowRule(&b, spec.Interface, rule)
	}
	fmt.Fprintf(&b, "    iifname \"%s\" drop\n", spec.Interface)
	b.WriteString("  }\n")

	// Forward chain: default-deny cross-peer forwarding on the managed interface
	// unless established/related or explicitly permitted by ACLRules.
	b.WriteString("  chain forward {\n")
	b.WriteString("    type filter hook forward priority 0; policy accept;\n")
	fmt.Fprintf(&b, "    iifname \"%s\" ct state established,related accept\n", spec.Interface)
	fmt.Fprintf(&b, "    oifname \"%s\" ct state established,related accept\n", spec.Interface)
	for _, rule := range spec.ACLRules {
		writeNFTAllowRule(&b, spec.Interface, rule)
	}
	fmt.Fprintf(&b, "    iifname \"%s\" drop\n", spec.Interface)
	fmt.Fprintf(&b, "    oifname \"%s\" drop\n", spec.Interface)
	b.WriteString("  }\n")
	b.WriteString("}\n")
	return b.String()
}

func writeNFTAllowRule(b *strings.Builder, iface string, rule ACLRuleSpec) {
	proto := strings.ToLower(strings.TrimSpace(rule.Protocol))
	src := strings.TrimSpace(rule.SrcCIDR)
	dst := strings.TrimSpace(rule.DstCIDR)
	switch proto {
	case "tcp", "udp":
		ports := make([]string, 0, len(rule.Ports))
		for _, p := range rule.Ports {
			ports = append(ports, strconv.Itoa(p))
		}
		fmt.Fprintf(b, "    iifname \"%s\" ip saddr %s ip daddr %s %s dport { %s } accept\n",
			iface, src, dst, proto, strings.Join(ports, ", "))
	case "icmp":
		fmt.Fprintf(b, "    iifname \"%s\" ip saddr %s ip daddr %s icmp type { echo-request, echo-reply } accept\n",
			iface, src, dst)
	}
}

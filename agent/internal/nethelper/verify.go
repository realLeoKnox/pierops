package nethelper

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// InterfaceOwnershipMarker returns the explicit PierOps ownership tag stamped
// onto managed WireGuard link aliases (`ip link set dev <iface> alias ...`) and
// isolated nftables tables (`comment "pierops-fabric:<iface>"`).
//
// `pf*` naming and `wireguard` link type alone are never treated as proof of
// ownership: pre-existing or unmarked kernel resources are never adopted,
// overwritten, or deleted without this marker and an active local state record.
func InterfaceOwnershipMarker(iface string) string {
	return "pierops-fabric:" + strings.TrimSpace(iface)
}

// HasLinkOwnershipMarker checks `ip -d link show dev <iface>` output for both
// WireGuard device type and the explicit PierOps interface alias.
func HasLinkOwnershipMarker(linkDetails, iface string) bool {
	marker := InterfaceOwnershipMarker(iface)
	return strings.Contains(linkDetails, "wireguard") && strings.Contains(linkDetails, marker)
}

// HasNftOwnershipMarker checks `nft list table inet pierops_fabric_<iface>`
// output for the explicit PierOps ownership comment.
func HasNftOwnershipMarker(nftTableOut, iface string) bool {
	return strings.Contains(nftTableOut, InterfaceOwnershipMarker(iface))
}

// CheckNoConflictingPolicyRules verifies that `ip -4 rule show` contains no
// pre-existing policy rule referencing either `routeTable` or `priority`
// before PierOps adopts a route table for the first time.
func CheckNoConflictingPolicyRules(ruleOut string, routeTable, priority int) error {
	tableStr := strconv.Itoa(routeTable)
	prioPrefix := strconv.Itoa(priority) + ":"
	for _, rawLine := range strings.Split(ruleOut, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == prioPrefix {
			return fmt.Errorf("refusing to take over pre-existing ip rule at priority %d (%s)", priority, line)
		}
		for i := 0; i+1 < len(fields); i++ {
			if (fields[i] == "lookup" || fields[i] == "table") && fields[i+1] == tableStr {
				return fmt.Errorf("refusing to take over pre-existing ip rule referencing table %d (%s)", routeTable, line)
			}
		}
	}
	return nil
}

// VerifyRulesOwnedByTableAndPriority verifies before flushing/updating an
// already-managed route table that no foreign table occupies `priority` and no
// foreign priority references `routeTable`.
func VerifyRulesOwnedByTableAndPriority(ruleOut string, routeTable, priority int) error {
	tableStr := strconv.Itoa(routeTable)
	prioPrefix := strconv.Itoa(priority) + ":"
	for _, rawLine := range strings.Split(ruleOut, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		hasPrio := fields[0] == prioPrefix
		lookupTable := ""
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] == "lookup" || fields[i] == "table" {
				lookupTable = fields[i+1]
				break
			}
		}
		if hasPrio && lookupTable != tableStr {
			return fmt.Errorf("ip rule priority %d belongs to foreign table %q; refusing modification", priority, lookupTable)
		}
		if lookupTable == tableStr && !hasPrio {
			return fmt.Errorf("route table %d is referenced by unmanaged ip rule (%s); refusing modification", routeTable, line)
		}
	}
	return nil
}

// VerifyTableOwnedByInterface verifies that every existing route inside a
// dedicated routing table is bound to `dev <iface>` before flushing or removing.
func VerifyTableOwnedByInterface(routeOut, iface string) error {
	iface = strings.TrimSpace(iface)
	for _, rawLine := range strings.Split(routeOut, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		dev := tokenAfter(strings.Fields(line), "dev")
		if dev != iface {
			return fmt.Errorf("route table contains unmanaged route not bound to %s (%s)", iface, line)
		}
	}
	return nil
}

// VerifyLinkState verifies that `ip -d link show dev <iface>` reports an UP
// WireGuard interface carrying the PierOps ownership alias.
func VerifyLinkState(linkDetails, iface string) error {
	if !HasLinkOwnershipMarker(linkDetails, iface) {
		return fmt.Errorf("post-apply link %s missing wireguard type or PierOps ownership alias", iface)
	}
	firstLine := linkDetails
	if idx := strings.IndexByte(linkDetails, '\n'); idx >= 0 {
		firstLine = linkDetails[:idx]
	}
	if !strings.Contains(firstLine, "<") || (!strings.Contains(firstLine, ",UP") && !strings.Contains(firstLine, "<UP")) {
		return fmt.Errorf("post-apply link %s is not administratively UP", iface)
	}
	return nil
}

// VerifyWGPeersAndPort verifies `wg show <iface> listen-port` and
// `wg show <iface> allowed-ips` against `spec.ListenPort` and `spec.Peers`,
// including exact per-peer AllowedIPs prefix sets.
func VerifyWGPeersAndPort(portOut, allowedIPsOut string, spec InterfaceSpec) error {
	gotPort, err := strconv.Atoi(strings.TrimSpace(portOut))
	if err != nil || gotPort != spec.ListenPort {
		return fmt.Errorf("post-apply wg listen-port mismatch on %s: got %q want %d", spec.Interface, strings.TrimSpace(portOut), spec.ListenPort)
	}

	actual := make(map[string]map[netip.Prefix]struct{})
	for _, rawLine := range strings.Split(strings.TrimSpace(allowedIPsOut), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) == 0 {
			continue
		}
		pubKey := parts[0]
		pset := make(map[netip.Prefix]struct{})
		for _, tok := range parts[1:] {
			if tok == "(none)" {
				continue
			}
			for _, sub := range strings.Split(tok, ",") {
				sub = strings.TrimSpace(sub)
				if sub == "" || sub == "(none)" {
					continue
				}
				pfx, pErr := parseIPv4PrefixOrHost(sub)
				if pErr != nil {
					return fmt.Errorf("post-apply wg peer %s has unparseable allowed-ip %q: %w", pubKey, sub, pErr)
				}
				pset[pfx] = struct{}{}
			}
		}
		actual[pubKey] = pset
	}

	if len(actual) != len(spec.Peers) {
		return fmt.Errorf("post-apply peer count mismatch on %s: kernel=%d desired=%d", spec.Interface, len(actual), len(spec.Peers))
	}
	for _, peer := range spec.Peers {
		pk := strings.TrimSpace(peer.PublicKey)
		gotSet, ok := actual[pk]
		if !ok {
			return fmt.Errorf("post-apply missing desired peer %s on %s", pk, spec.Interface)
		}
		wantSet := make(map[netip.Prefix]struct{}, len(peer.AllowedIPs))
		for _, rawAllowed := range peer.AllowedIPs {
			pfx, pErr := parseIPv4PrefixOrHost(rawAllowed)
			if pErr != nil {
				return fmt.Errorf("invalid desired peer allowed_ips %q: %w", rawAllowed, pErr)
			}
			wantSet[pfx] = struct{}{}
		}
		if len(gotSet) != len(wantSet) {
			return fmt.Errorf("post-apply peer %s allowed-ips count mismatch: kernel=%d desired=%d", pk, len(gotSet), len(wantSet))
		}
		for wantPfx := range wantSet {
			if _, exists := gotSet[wantPfx]; !exists {
				return fmt.Errorf("post-apply peer %s missing allowed-ip %s in kernel", pk, wantPfx.String())
			}
		}
	}
	return nil
}

// VerifyInterfaceAddressAndMainTable verifies `ip -4 -o addr show dev <iface>`
// for exact address+prefix (`<ip>/<bits>`), absence of stray global IPv4
// addresses, `noprefixroute` flag (for prefix < /32), and confirms `main`
// routing table has zero routes bound to `<iface>`.
func VerifyInterfaceAddressAndMainTable(addrOut, mainRouteOut string, spec InterfaceSpec) error {
	wantPrefix, err := netip.ParsePrefix(strings.TrimSpace(spec.AddressCIDR))
	if err != nil {
		return fmt.Errorf("invalid spec address_cidr %q: %w", spec.AddressCIDR, err)
	}
	wantCIDR := fmt.Sprintf("%s/%d", wantPrefix.Addr(), wantPrefix.Bits())

	found := false
	for _, rawLine := range strings.Split(addrOut, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		gotCIDR := tokenAfter(fields, "inet")
		if gotCIDR == "" {
			continue
		}
		if gotCIDR != wantCIDR {
			return fmt.Errorf("post-apply unexpected IPv4 address %q on %s (want %q)", gotCIDR, spec.Interface, wantCIDR)
		}
		if wantPrefix.Bits() < 32 && !containsToken(fields, "noprefixroute") {
			return fmt.Errorf("post-apply address %s on %s is missing noprefixroute", wantCIDR, spec.Interface)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("post-apply address %s not found on %s", wantCIDR, spec.Interface)
	}

	for _, rawLine := range strings.Split(mainRouteOut, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if tokenAfter(strings.Fields(line), "dev") == spec.Interface {
			return fmt.Errorf("post-apply main routing table polluted by %s route: %s", spec.Interface, line)
		}
	}
	return nil
}

// VerifyDedicatedRoutesAndRules verifies `ip -4 route show table <N>` and
// `ip -4 rule show` match `spec.AllowedRoutes`, `spec.RouteTable`, and
// `policyRulePriority(spec.RouteTable)`.
func VerifyDedicatedRoutesAndRules(tableRouteOut, ruleOut string, spec InterfaceSpec, priority int) error {
	wantRoutes := make(map[netip.Prefix]struct{}, len(spec.AllowedRoutes))
	for _, raw := range spec.AllowedRoutes {
		pfx, err := parseIPv4PrefixOrHost(raw)
		if err != nil {
			return fmt.Errorf("invalid allowed_route %q: %w", raw, err)
		}
		wantRoutes[pfx] = struct{}{}
	}

	gotRoutes := make(map[netip.Prefix]struct{})
	for _, rawLine := range strings.Split(tableRouteOut, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		dev := tokenAfter(fields, "dev")
		if dev != spec.Interface {
			return fmt.Errorf("post-apply route table %d has route bound to %q instead of %s", spec.RouteTable, dev, spec.Interface)
		}
		pfx, err := parseIPv4PrefixOrHost(fields[0])
		if err != nil {
			return fmt.Errorf("post-apply route table %d has unparseable prefix %q: %w", spec.RouteTable, fields[0], err)
		}
		gotRoutes[pfx] = struct{}{}
	}
	if len(gotRoutes) != len(wantRoutes) {
		return fmt.Errorf("post-apply route count mismatch in table %d: kernel=%d desired=%d", spec.RouteTable, len(gotRoutes), len(wantRoutes))
	}
	for want := range wantRoutes {
		if _, ok := gotRoutes[want]; !ok {
			return fmt.Errorf("post-apply missing route %s in table %d", want.String(), spec.RouteTable)
		}
	}

	tableStr := strconv.Itoa(spec.RouteTable)
	prioPrefix := strconv.Itoa(priority) + ":"
	gotRuleTargets := make(map[netip.Prefix]struct{})
	for _, rawLine := range strings.Split(ruleOut, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != prioPrefix {
			continue
		}
		lookup := tokenAfter(fields, "lookup")
		if lookup == "" {
			lookup = tokenAfter(fields, "table")
		}
		if lookup != tableStr {
			return fmt.Errorf("post-apply ip rule at priority %d points to table %q instead of %s", priority, lookup, tableStr)
		}
		toTarget := tokenAfter(fields, "to")
		pfx, err := parseIPv4PrefixOrHost(toTarget)
		if err != nil {
			return fmt.Errorf("post-apply ip rule at priority %d has invalid destination %q: %w", priority, toTarget, err)
		}
		gotRuleTargets[pfx] = struct{}{}
	}
	if len(gotRuleTargets) != len(wantRoutes) {
		return fmt.Errorf("post-apply ip rule count mismatch for table %d: kernel=%d desired=%d", spec.RouteTable, len(gotRuleTargets), len(wantRoutes))
	}
	for want := range wantRoutes {
		if _, ok := gotRuleTargets[want]; !ok {
			return fmt.Errorf("post-apply missing ip rule for destination %s -> table %d", want.String(), spec.RouteTable)
		}
	}
	return nil
}

// VerifyForwardingSysctl checks `/proc/sys/net/ipv4/conf/<iface>/forwarding`.
func VerifyForwardingSysctl(sysctlRaw string, wantForwarding bool) error {
	want := "0"
	if wantForwarding {
		want = "1"
	}
	got := strings.TrimSpace(sysctlRaw)
	if got != want {
		return fmt.Errorf("post-apply per-interface IPv4 forwarding mismatch: kernel=%q desired=%q", got, want)
	}
	return nil
}

// VerifyNftablesState verifies that `nft list table inet pierops_fabric_<iface>`
// contains the PierOps ownership marker, all three chains (`input`, `forward`,
// `output`), default-deny drop rules, forwarding isolation, and every expected
// ACL and output route rule.
func VerifyNftablesState(nftOut string, spec InterfaceSpec) error {
	if !HasNftOwnershipMarker(nftOut, spec.Interface) {
		return fmt.Errorf("post-apply nftables table inet %s missing PierOps ownership marker", NftTableName(spec.Interface))
	}
	chains := parseNftChains(nftOut)
	inLines, okIn := chains["input"]
	fwdLines, okFwd := chains["forward"]
	outLines, okOut := chains["output"]
	if !okIn || !okFwd || !okOut {
		return fmt.Errorf("post-apply nftables table inet %s missing required input/forward/output chains", NftTableName(spec.Interface))
	}

	inIface := fmt.Sprintf(`iifname "%s"`, spec.Interface)
	outIface := fmt.Sprintf(`oifname "%s"`, spec.Interface)

	if !anyLineHasAll(inLines, inIface, "drop") {
		return fmt.Errorf("post-apply nftables input chain missing default drop for %s", spec.Interface)
	}
	if !anyLineHasAll(fwdLines, inIface, "drop") || !anyLineHasAll(fwdLines, outIface, "drop") {
		return fmt.Errorf("post-apply nftables forward chain missing default drop for %s", spec.Interface)
	}
	if !anyLineHasAll(outLines, outIface, "drop") {
		return fmt.Errorf("post-apply nftables output chain missing default drop for %s", spec.Interface)
	}

	if !spec.EnableForwarding {
		for _, l := range fwdLines {
			if strings.Contains(l, "ip saddr") && strings.Contains(l, "accept") {
				return fmt.Errorf("post-apply nftables forward chain unexpectedly allows forwarding on spoke %s: %s", spec.Interface, l)
			}
		}
	}

	for i, rule := range spec.ACLRules {
		if !chainHasACLRule(inLines, spec.Interface, false, rule) {
			return fmt.Errorf("post-apply nftables input chain missing ACL rule[%d] (%s -> %s %s)", i, rule.SrcCIDR, rule.DstCIDR, rule.Protocol)
		}
		if spec.EnableForwarding && !chainHasACLRule(fwdLines, spec.Interface, true, rule) {
			return fmt.Errorf("post-apply nftables forward chain missing ACL rule[%d] (%s -> %s %s)", i, rule.SrcCIDR, rule.DstCIDR, rule.Protocol)
		}
	}

	for _, rawRoute := range spec.AllowedRoutes {
		pfx, err := parseIPv4PrefixOrHost(rawRoute)
		if err != nil {
			return err
		}
		if !chainHasOutputRoute(outLines, spec.Interface, pfx) {
			return fmt.Errorf("post-apply nftables output chain missing allowed route %s on %s", pfx.String(), spec.Interface)
		}
	}
	return nil
}

func parseNftChains(nftOut string) map[string][]string {
	chains := make(map[string][]string)
	current := ""
	for _, raw := range strings.Split(nftOut, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "chain ") && strings.HasSuffix(line, "{") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				current = fields[1]
				chains[current] = nil
			}
			continue
		}
		if current != "" {
			if line == "}" {
				current = ""
				continue
			}
			chains[current] = append(chains[current], line)
		}
	}
	return chains
}

func chainHasACLRule(lines []string, iface string, forward bool, rule ACLRuleSpec) bool {
	srcPfx, sErr := parseIPv4PrefixOrHost(rule.SrcCIDR)
	dstPfx, dErr := parseIPv4PrefixOrHost(rule.DstCIDR)
	if sErr != nil || dErr != nil {
		return false
	}
	inMatch := fmt.Sprintf(`iifname "%s"`, iface)
	outMatch := fmt.Sprintf(`oifname "%s"`, iface)
	proto := strings.ToLower(strings.TrimSpace(rule.Protocol))

	for _, line := range lines {
		if !strings.Contains(line, inMatch) || !strings.Contains(line, "accept") {
			continue
		}
		if forward && !strings.Contains(line, outMatch) {
			continue
		}
		if !nftLineMatchesAddr(line, "ip saddr", srcPfx) || !nftLineMatchesAddr(line, "ip daddr", dstPfx) {
			continue
		}
		switch proto {
		case "icmp":
			if strings.Contains(line, "icmp") && strings.Contains(line, "echo-request") && strings.Contains(line, "echo-reply") {
				return true
			}
		case "tcp", "udp":
			if !strings.Contains(line, proto+" dport") {
				continue
			}
			tokens := splitNftTokens(line)
			allPorts := true
			for _, port := range rule.Ports {
				if !containsToken(tokens, strconv.Itoa(port)) {
					allPorts = false
					break
				}
			}
			if allPorts {
				return true
			}
		}
	}
	return false
}

func chainHasOutputRoute(lines []string, iface string, pfx netip.Prefix) bool {
	outMatch := fmt.Sprintf(`oifname "%s"`, iface)
	for _, line := range lines {
		if strings.Contains(line, outMatch) && strings.Contains(line, "accept") && nftLineMatchesAddr(line, "ip daddr", pfx) {
			return true
		}
	}
	return false
}

func nftLineMatchesAddr(line, key string, pfx netip.Prefix) bool {
	full := key + " " + pfx.String()
	if containsPhrase(line, full) {
		return true
	}
	if pfx.Bits() == 32 {
		bare := key + " " + pfx.Addr().String()
		if containsPhrase(line, bare) {
			return true
		}
	}
	return false
}

func containsPhrase(line, phrase string) bool {
	idx := strings.Index(line, phrase)
	if idx < 0 {
		return false
	}
	end := idx + len(phrase)
	if end >= len(line) {
		return true
	}
	next := line[end]
	return next == ' ' || next == '\t'
}

func splitNftTokens(line string) []string {
	replacer := strings.NewReplacer("{", " ", "}", " ", ",", " ", ";", " ")
	return strings.Fields(replacer.Replace(line))
}

func anyLineHasAll(lines []string, subs ...string) bool {
	for _, line := range lines {
		ok := true
		for _, s := range subs {
			if !strings.Contains(line, s) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func parseIPv4PrefixOrHost(raw string) (netip.Prefix, error) {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil || !p.Addr().Is4() {
			return netip.Prefix{}, fmt.Errorf("invalid IPv4 prefix %q", raw)
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is4() {
		return netip.Prefix{}, fmt.Errorf("invalid IPv4 address %q", raw)
	}
	return netip.PrefixFrom(addr, 32), nil
}

func tokenAfter(fields []string, key string) string {
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == key {
			return fields[i+1]
		}
	}
	return ""
}

func containsToken(fields []string, target string) bool {
	for _, f := range fields {
		if f == target {
			return true
		}
	}
	return false
}

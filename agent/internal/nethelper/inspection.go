package nethelper

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

var errInspection = errors.New("managed interface observation unavailable")

type inspectionBackend interface {
	inspectInterface(context.Context, string) (v2.ManagedInspection, error)
}

func (m *Manager) inspect(ctx context.Context, iface string) (v2.ManagedInspection, error) {
	var empty v2.ManagedInspection
	backend, ok := m.backend.(inspectionBackend)
	if !ok || !m.policy.AllowInspection || !validManagedIface.MatchString(iface) || m.policy.ValidateInterfaceName(iface) != nil || !m.mu.TryLock() {
		return empty, errInspection
	}
	defer m.mu.Unlock()
	if ensureNoSymlinkPath(m.stateFilePath(iface)) != nil {
		return empty, errInspection
	}
	st, err := m.loadStateLocked(iface)
	if err != nil || !st.Managed || st.Status != StateCommitted || st.Interface != iface || st.Pending != nil || st.Committed == nil || st.Committed.Interface != iface || st.Committed.Revision <= 0 {
		return empty, errInspection
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	report, err := backend.inspectInterface(ctx, iface)
	if err != nil || ctx.Err() != nil {
		return empty, errInspection
	}
	report.Interface = iface
	report.ObservedAt = m.now().UTC()
	report.CommittedRevision = st.Committed.Revision
	if data, err := json.Marshal(report); err != nil || len(data) > maxHelperRequestBytes-1024 {
		return empty, errInspection
	}
	return report, nil
}

// Only consume wg public-key and allowed-ips. Reject malformed or partial rows.
func parseInspectionPeers(raw string) ([]v2.InspectedPeer, error) {
	peers := []v2.InspectedPeer{}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if line == "" && raw == "" {
			break
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return nil, errInspection
		}
		key := v2.WireGuardFingerprint(fields[0])
		if key == "" || seen[key] {
			return nil, errInspection
		}
		seen[key] = true
		ips := []string{}
		if len(fields) != 2 || fields[1] != "(none)" {
			for _, field := range fields[1:] {
				for _, token := range strings.Split(field, ",") {
					prefix, err := netip.ParsePrefix(token)
					if err != nil || prefix.Masked() != prefix {
						return nil, errInspection
					}
					ips = append(ips, prefix.String())
				}
			}
		}
		peers = append(peers, v2.InspectedPeer{Fingerprint: key, AllowedIPs: ips})
	}
	return peers, nil
}

func forwardPolicy(raw string) string {
	var dump struct {
		NFTables []struct {
			Chain struct{ Family, Table, Name, Hook, Policy string }
		}
	}
	if json.Unmarshal([]byte(raw), &dump) == nil {
		for _, item := range dump.NFTables {
			c := item.Chain
			if c.Family == "ip" && c.Table == "filter" && c.Name == "FORWARD" && c.Hook == "forward" && (c.Policy == "accept" || c.Policy == "drop") {
				return c.Policy
			}
		}
	}
	return "unknown"
}

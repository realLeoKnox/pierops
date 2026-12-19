package fabric

import (
	"encoding/hex"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	v2 "github.com/komari-monitor/komari/protocol/v2"
)

var ErrInspectionUnavailable = errors.New("incomplete managed observation or desired state")

type InspectionTarget struct {
	NetworkID                        uint
	NodeUUID, Interface, Fingerprint string
	Revision                         int64
	Forwarding                       bool
	Peers                            []v2.InspectedPeer
	removed                          map[string]bool
}

type PeerComparison struct {
	Fingerprint string   `json:"fingerprint"`
	Expected    []string `json:"expected"`
	Observed    []string `json:"observed"`
	State       string   `json:"state"`
}

type InspectionResult struct {
	SampleRef           string               `json:"sample_ref,omitempty"`
	NetworkID           uint                 `json:"network_id"`
	NodeUUID            string               `json:"node_uuid"`
	DesiredRevision     int64                `json:"desired_revision"`
	ExpectedFingerprint string               `json:"expected_fingerprint"`
	ExpectedForwarding  bool                 `json:"expected_forwarding"`
	Observed            v2.ManagedInspection `json:"observed"`
	Peers               []PeerComparison     `json:"peers"`
}

// Snapshot the current membership and planner inputs; never hold a store lock
// over the Agent RPC. The handler rechecks the revision before returning.
func (s *Store) InspectionTarget(id uint, uuid string, revision int64) (InspectionTarget, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var target InspectionTarget
	plan, err := s.BuildStarPlan(id)
	if err != nil {
		return target, err
	}
	if plan.BaseRevision != revision {
		return target, ErrRevisionConflict
	}
	var member FabricAllocation
	if err := s.db.Where("network_id = ? AND node_uuid = ?", id, uuid).First(&member).Error; err != nil {
		return target, ErrNotFound
	}
	if !plan.Ready {
		return target, ErrInspectionUnavailable
	}
	for _, node := range plan.Nodes {
		if node.NodeUUID != uuid {
			continue
		}
		target = InspectionTarget{NetworkID: id, NodeUUID: uuid, Interface: plan.InterfaceName, Revision: revision, Forwarding: node.Spec.EnableForwarding, Fingerprint: v2.WireGuardFingerprint(member.PublicKey), removed: make(map[string]bool)}
		if target.Fingerprint == "" {
			return target, ErrInspectionUnavailable
		}
		for _, peer := range node.Spec.Peers {
			key := v2.WireGuardFingerprint(peer.PublicKey)
			if key == "" {
				return target, ErrInspectionUnavailable
			}
			target.Peers = append(target.Peers, v2.InspectedPeer{Fingerprint: key, AllowedIPs: peer.AllowedIPs})
		}
		var retired []string
		if err := s.db.Model(&FabricReleasedAddress{}).Where("network_id = ? AND fingerprint <> ''", id).Pluck("fingerprint", &retired).Error; err != nil {
			return target, err
		}
		for _, key := range retired {
			target.removed[key] = true
		}
		return target, nil
	}
	return target, ErrInspectionUnavailable
}

func validFingerprint(key string) bool {
	_, err := hex.DecodeString(key)
	return len(key) == 64 && err == nil && strings.ToLower(key) == key
}

func (target InspectionTarget) Compare(obs v2.ManagedInspection, now time.Time) (InspectionResult, error) {
	var invalid InspectionResult
	if obs.Interface != target.Interface || obs.CommittedRevision <= 0 || !validFingerprint(obs.Fingerprint) || obs.Peers == nil || obs.ObservedAt.IsZero() || now.Sub(obs.ObservedAt) > time.Minute || obs.ObservedAt.Sub(now) > time.Minute {
		return invalid, ErrInspectionUnavailable
	}
	switch obs.ForwardPolicy {
	case "unknown", "drop", "accept":
	default:
		return invalid, ErrInspectionUnavailable
	}
	peers := make(map[string]PeerComparison)
	for _, p := range target.Peers {
		peers[p.Fingerprint] = PeerComparison{Fingerprint: p.Fingerprint, Expected: p.AllowedIPs, State: "missing"}
	}
	for _, p := range obs.Peers {
		if !validFingerprint(p.Fingerprint) || p.AllowedIPs == nil {
			return invalid, ErrInspectionUnavailable
		}
		row, expected := peers[p.Fingerprint]
		if row.Observed != nil {
			return invalid, ErrInspectionUnavailable
		}
		for _, cidr := range p.AllowedIPs {
			prefix, err := netip.ParsePrefix(cidr)
			if err != nil || prefix.Masked().String() != cidr {
				return invalid, ErrInspectionUnavailable
			}
		}
		slices.Sort(p.AllowedIPs)
		if len(slices.Compact(slices.Clone(p.AllowedIPs))) != len(p.AllowedIPs) {
			return invalid, ErrInspectionUnavailable
		}
		row.Fingerprint = p.Fingerprint
		row.Observed = p.AllowedIPs
		switch {
		case !expected && target.removed[p.Fingerprint]:
			row.State = "removed_key"
		case !expected:
			row.State = "extra"
		case !slices.Equal(row.Expected, row.Observed):
			row.State = "allowed_ips_changed"
		default:
			row.State = "match"
		}
		peers[p.Fingerprint] = row
	}
	result := InspectionResult{NetworkID: target.NetworkID, NodeUUID: target.NodeUUID, DesiredRevision: target.Revision, ExpectedFingerprint: target.Fingerprint, ExpectedForwarding: target.Forwarding, Observed: obs, Peers: []PeerComparison{}}
	for _, row := range peers {
		result.Peers = append(result.Peers, row)
	}
	slices.SortFunc(result.Peers, func(a, b PeerComparison) int { return strings.Compare(a.Fingerprint, b.Fingerprint) })
	return result, nil
}

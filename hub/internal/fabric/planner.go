package fabric

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"
)

const DefaultSpokeKeepaliveSec = 25

// PeerSpec matches agent/internal/nethelper.PeerSpec JSON fields.
type PeerSpec struct {
	PublicKey              string   `json:"public_key"`
	Endpoint               string   `json:"endpoint,omitempty"`
	AllowedIPs             []string `json:"allowed_ips"`
	PersistentKeepaliveSec int      `json:"persistent_keepalive_sec,omitempty"`
}

// ACLRuleSpec matches agent/internal/nethelper.ACLRuleSpec JSON fields.
type ACLRuleSpec struct {
	SrcCIDR  string `json:"src_cidr"`
	DstCIDR  string `json:"dst_cidr"`
	Protocol string `json:"protocol"`
	Ports    []int  `json:"ports,omitempty"`
}

// NodePlanSpec matches agent/internal/nethelper.InterfaceSpec JSON fields.
type NodePlanSpec struct {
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

// NodePlan represents one target node's canonical desired configuration inside
// a star topology plan.
type NodePlan struct {
	NodeUUID string       `json:"node_uuid"`
	Role     string       `json:"role"`
	Address  string       `json:"address"`
	Endpoint string       `json:"endpoint,omitempty"`
	Spec     NodePlanSpec `json:"spec"`
}

// CanonicalPlan is the deterministic dry-run preview produced by the Hub
// planner before any node is touched.
type CanonicalPlan struct {
	PlanID         string     `json:"plan_id"`
	PlanDigest     string     `json:"plan_digest"`
	NetworkID      uint       `json:"network_id"`
	NetworkName    string     `json:"network_name"`
	CIDR           string     `json:"cidr"`
	InterfaceName  string     `json:"interface_name"`
	RouteTable     int        `json:"route_table"`
	Topology       string     `json:"topology"`
	BaseRevision   int64      `json:"base_revision"`
	TargetRevision int64      `json:"target_revision"`
	HubNodeUUID    string     `json:"hub_node_uuid,omitempty"`
	Nodes          []NodePlan `json:"nodes"`
	Warnings       []string   `json:"warnings,omitempty"`
	Errors         []string   `json:"errors,omitempty"`
	Ready          bool       `json:"ready"`
	CreatedAt      time.Time  `json:"created_at"`
}

// BuildStarPlan compiles a deterministic, bidirectional IPv4 star (hub-spoke)
// plan for networkID. It validates all members, keys, endpoints, and prefixes
// without mutating any state on Hub or Agents.
func (s *Store) BuildStarPlan(networkID uint) (*CanonicalPlan, error) {
	netItem, err := s.GetNetwork(networkID)
	if err != nil {
		return nil, err
	}
	members, err := s.ListAllocations(networkID)
	if err != nil {
		return nil, err
	}
	aclRows, err := s.ListACLRules(networkID)
	if err != nil {
		return nil, err
	}
	addrByNode := make(map[string]string, len(members))
	for _, m := range members {
		addrByNode[m.NodeUUID] = m.Address
	}
	var allCompiledACLs []ACLRuleSpec
	aclByDstNode := make(map[string][]ACLRuleSpec)
	for _, r := range aclRows {
		srcAddr, okSrc := addrByNode[r.SrcNodeUUID]
		dstAddr, okDst := addrByNode[r.DstNodeUUID]
		if !okSrc || !okDst {
			continue
		}
		compiled := ACLRuleSpec{
			SrcCIDR:  srcAddr + "/32",
			DstCIDR:  dstAddr + "/32",
			Protocol: r.Protocol,
			Ports:    parsePortCSV(r.Ports),
		}
		allCompiledACLs = append(allCompiledACLs, compiled)
		aclByDstNode[r.DstNodeUUID] = append(aclByDstNode[r.DstNodeUUID], compiled)
	}
	prefix, err := netip.ParsePrefix(netItem.CIDR)
	if err != nil {
		return nil, err
	}
	maskBits := prefix.Bits()

	plan := &CanonicalPlan{
		PlanID:         newPlanID(),
		NetworkID:      netItem.ID,
		NetworkName:    netItem.Name,
		CIDR:           netItem.CIDR,
		InterfaceName:  netItem.InterfaceName,
		RouteTable:     netItem.RouteTable,
		Topology:       "star",
		BaseRevision:   netItem.Revision,
		TargetRevision: netItem.Revision + 1,
		Nodes:          []NodePlan{},
		Warnings:       []string{"核心节点宿主防火墙必须另行允许本 Fabric 接口之间的转发（例如 Docker FORWARD DROP）；PierOps 不修改宿主规则。committed 不证明端到端可达，须实测放行与拒绝路径。"},
		CreatedAt:      time.Now().UTC(),
	}

	if len(members) < 2 {
		plan.Errors = append(plan.Errors, "星型组网至少需要 2 个已分配 IP 的成员节点（1 个 hub + 至少 1 个 spoke）。")
	}

	var (
		hubs    []FabricAllocation
		spokes  []FabricAllocation
		seenKey = make(map[string]string, len(members))
	)
	for _, m := range members {
		if m.PublicKey == "" {
			plan.Errors = append(plan.Errors, fmt.Sprintf("节点 %s 尚未生成本地 WireGuard 公钥（请先执行 keygen）。", m.NodeUUID))
		} else if ValidateWireGuardPublicKey(m.PublicKey) != nil {
			plan.Errors = append(plan.Errors, fmt.Sprintf("节点 %s 的 WireGuard 公钥格式无效。", m.NodeUUID))
		} else if prevNode, dup := seenKey[m.PublicKey]; dup {
			plan.Errors = append(plan.Errors, fmt.Sprintf("节点 %s 与 %s 的 WireGuard 公钥重复。", prevNode, m.NodeUUID))
		} else {
			seenKey[m.PublicKey] = m.NodeUUID
		}
		if m.Role == RoleHub {
			hubs = append(hubs, m)
		} else {
			spokes = append(spokes, m)
		}
	}

	if len(hubs) == 0 {
		plan.Errors = append(plan.Errors, "未指定核心节点（role=hub）。")
	} else if len(hubs) > 1 {
		plan.Errors = append(plan.Errors, "P9 星型拓扑仅允许 1 个核心节点（role=hub）。")
	}
	if len(spokes) == 0 {
		plan.Errors = append(plan.Errors, "星型拓扑至少需要 1 个边缘节点（role=spoke）。")
	}

	sort.Slice(spokes, func(i, j int) bool { return spokes[i].NodeUUID < spokes[j].NodeUUID })

	if len(hubs) == 1 {
		hub := hubs[0]
		plan.HubNodeUUID = hub.NodeUUID
		if strings.TrimSpace(hub.Endpoint) == "" {
			plan.Errors = append(plan.Errors, fmt.Sprintf("核心节点 %s 必须配置公网可达端点（endpoint，如 host:51820）。", hub.NodeUUID))
		}

		// Hub receives each spoke with strictly /32 AllowedIPs (no unauthorized subnet forwarding).
		hubPeers := make([]PeerSpec, 0, len(spokes))
		for _, sp := range spokes {
			if sp.PublicKey == "" {
				continue
			}
			hubPeers = append(hubPeers, PeerSpec{
				PublicKey:  sp.PublicKey,
				Endpoint:   strings.TrimSpace(sp.Endpoint),
				AllowedIPs: []string{sp.Address + "/32"},
			})
		}
		hubPort := hub.ListenPort
		if hubPort == 0 {
			hubPort = DefaultListenPort
		}
		plan.Nodes = append(plan.Nodes, NodePlan{
			NodeUUID: hub.NodeUUID,
			Role:     RoleHub,
			Address:  hub.Address,
			Endpoint: hub.Endpoint,
			Spec: NodePlanSpec{
				Interface:        netItem.InterfaceName,
				AddressCIDR:      fmt.Sprintf("%s/%d", hub.Address, maskBits),
				ListenPort:       hubPort,
				RouteTable:       netItem.RouteTable,
				AllowedRoutes:    []string{netItem.CIDR},
				Peers:            hubPeers,
				ACLRules:         allCompiledACLs,
				EnableForwarding: true,
				Revision:         plan.TargetRevision,
				OperationID:      plan.PlanID + "-hub",
			},
		})

		// Each spoke connects to the single hub with keepalive=25s and network CIDR.
		for idx, sp := range spokes {
			spPort := sp.ListenPort
			if spPort == 0 {
				spPort = DefaultListenPort
			}
			var spokePeers []PeerSpec
			if hub.PublicKey != "" {
				spokePeers = []PeerSpec{{
					PublicKey:              hub.PublicKey,
					Endpoint:               strings.TrimSpace(hub.Endpoint),
					AllowedIPs:             []string{netItem.CIDR},
					PersistentKeepaliveSec: DefaultSpokeKeepaliveSec,
				}}
			}
			plan.Nodes = append(plan.Nodes, NodePlan{
				NodeUUID: sp.NodeUUID,
				Role:     RoleSpoke,
				Address:  sp.Address,
				Endpoint: sp.Endpoint,
				Spec: NodePlanSpec{
					Interface:     netItem.InterfaceName,
					AddressCIDR:   fmt.Sprintf("%s/%d", sp.Address, maskBits),
					ListenPort:    spPort,
					RouteTable:    netItem.RouteTable,
					AllowedRoutes: []string{netItem.CIDR},
					Peers:         spokePeers,
					ACLRules:      aclByDstNode[sp.NodeUUID],
					Revision:      plan.TargetRevision,
					OperationID:   fmt.Sprintf("%s-sp%d", plan.PlanID, idx+1),
				},
			})
		}
	}

	plan.Warnings = append(plan.Warnings,
		"仅在独立受管接口（pf*）、专用路由表与独立 nftables 表（inet pierops_fabric_<iface>）内应用变更，不修改默认路由与宿主现有防火墙。",
	)
	if len(allCompiledACLs) == 0 {
		plan.Warnings = append(plan.Warnings, "当前未配置任何 ACL 放行规则，受管接口将执行默认拒绝（drop）策略。")
	}
	plan.Ready = len(plan.Errors) == 0 && len(plan.Nodes) >= 2
	plan.PlanDigest = computeCanonicalDigest(plan)
	return plan, nil
}

// computeCanonicalDigest hashes only the deterministic topology & node specs
// (excluding random PlanID / OperationID / CreatedAt) so repeated previews of
// identical state yield the exact same digest.
func computeCanonicalDigest(plan *CanonicalPlan) string {
	type canonicalNode struct {
		NodeUUID         string        `json:"node_uuid"`
		Role             string        `json:"role"`
		Interface        string        `json:"interface"`
		Address          string        `json:"address_cidr"`
		ListenPort       int           `json:"listen_port"`
		RouteTable       int           `json:"route_table"`
		Routes           []string      `json:"allowed_routes"`
		Peers            []PeerSpec    `json:"peers"`
		ACLRules         []ACLRuleSpec `json:"acl_rules"`
		EnableForwarding bool          `json:"enable_forwarding"`
		Revision         int64         `json:"revision"`
	}
	payload := struct {
		NetworkID uint            `json:"network_id"`
		Topology  string          `json:"topology"`
		BaseRev   int64           `json:"base_revision"`
		TargetRev int64           `json:"target_revision"`
		Nodes     []canonicalNode `json:"nodes"`
	}{
		NetworkID: plan.NetworkID,
		Topology:  plan.Topology,
		BaseRev:   plan.BaseRevision,
		TargetRev: plan.TargetRevision,
		Nodes:     make([]canonicalNode, 0, len(plan.Nodes)),
	}
	for _, n := range plan.Nodes {
		payload.Nodes = append(payload.Nodes, canonicalNode{
			NodeUUID:         n.NodeUUID,
			Role:             n.Role,
			Interface:        n.Spec.Interface,
			Address:          n.Spec.AddressCIDR,
			ListenPort:       n.Spec.ListenPort,
			RouteTable:       n.Spec.RouteTable,
			Routes:           n.Spec.AllowedRoutes,
			Peers:            n.Spec.Peers,
			ACLRules:         n.Spec.ACLRules,
			EnableForwarding: n.Spec.EnableForwarding,
			Revision:         n.Spec.Revision,
		})
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func newPlanID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return "plan-" + hex.EncodeToString(raw[:])
}

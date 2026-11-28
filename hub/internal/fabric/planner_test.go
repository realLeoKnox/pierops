package fabric

import (
	"encoding/base64"
	"errors"
	"testing"
)

func fixtureWGPub(b byte) string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = b + byte(i)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestBuildStarPlanThreeNodesBidirectionalAndDeterministic(t *testing.T) {
	s := testStore(t)
	netItem, err := s.CreateNetwork("hk-sg-star", "10.66.0.0/24", "pf0", 51820)
	if err != nil {
		t.Fatal(err)
	}

	// Allocate 3 nodes: 1 hub + 2 spokes.
	if _, err := s.AllocateNodeIP(netItem.ID, "sg-core-01", "10.66.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllocateNodeIP(netItem.ID, "hk-edge-01", "10.66.0.2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllocateNodeIP(netItem.ID, "hk-edge-02", "10.66.0.3"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.ConfigureMember(netItem.ID, "sg-core-01", RoleHub, "203.0.113.10:51820", 51820); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigureMember(netItem.ID, "hk-edge-01", RoleSpoke, "", 51820); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigureMember(netItem.ID, "hk-edge-02", RoleSpoke, "", 51821); err != nil {
		t.Fatal(err)
	}

	hubPub := fixtureWGPub(1)
	sp1Pub := fixtureWGPub(2)
	sp2Pub := fixtureWGPub(3)
	if err := s.RecordNodePublicKey(netItem.ID, "sg-core-01", hubPub); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordNodePublicKey(netItem.ID, "hk-edge-01", sp1Pub); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordNodePublicKey(netItem.ID, "hk-edge-02", sp2Pub); err != nil {
		t.Fatal(err)
	}

	plan1, err := s.BuildStarPlan(netItem.ID)
	if err != nil {
		t.Fatalf("BuildStarPlan failed: %v", err)
	}
	if !plan1.Ready || len(plan1.Errors) != 0 {
		t.Fatalf("expected ready star plan, errors=%v", plan1.Errors)
	}
	if len(plan1.Nodes) != 3 {
		t.Fatalf("expected 3 nodes, got %d", len(plan1.Nodes))
	}
	// Hub must be first in staged apply order.
	if plan1.Nodes[0].NodeUUID != "sg-core-01" || plan1.Nodes[0].Role != RoleHub {
		t.Fatalf("expected hub node first, got %+v", plan1.Nodes[0])
	}
	if len(plan1.Nodes[0].Spec.Peers) != 2 {
		t.Fatalf("expected hub to have 2 spoke peers, got %d", len(plan1.Nodes[0].Spec.Peers))
	}
	// Hub allows only /32 per spoke (no unauthorized subnet forwarding).
	if plan1.Nodes[0].Spec.Peers[0].AllowedIPs[0] != "10.66.0.2/32" || plan1.Nodes[0].Spec.Peers[1].AllowedIPs[0] != "10.66.0.3/32" {
		t.Fatalf("unexpected hub peer allowed_ips: %+v", plan1.Nodes[0].Spec.Peers)
	}
	// Each spoke connects to hub endpoint with keepalive=25s.
	for _, sp := range plan1.Nodes[1:] {
		if len(sp.Spec.Peers) != 1 || sp.Spec.Peers[0].PublicKey != hubPub || sp.Spec.Peers[0].Endpoint != "203.0.113.10:51820" || sp.Spec.Peers[0].PersistentKeepaliveSec != 25 {
			t.Fatalf("unexpected spoke peer config: %+v", sp.Spec.Peers)
		}
	}

	// Deterministic digest across repeated previews (idempotency).
	plan2, err := s.BuildStarPlan(netItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plan1.PlanDigest != plan2.PlanDigest {
		t.Fatalf("plan digest not deterministic: %s vs %s", plan1.PlanDigest, plan2.PlanDigest)
	}
}

func TestBuildStarPlanDetectsMissingHubEndpointAndKeys(t *testing.T) {
	s := testStore(t)
	netItem, err := s.CreateNetwork("broken", "10.66.5.0/24", "pf1", 51821)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.AllocateNodeIP(netItem.ID, "node-a", "")
	_, _ = s.AllocateNodeIP(netItem.ID, "node-b", "")
	_, _ = s.ConfigureMember(netItem.ID, "node-a", RoleHub, "", 51820) // missing endpoint

	plan, err := s.BuildStarPlan(netItem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Ready || len(plan.Errors) < 3 {
		t.Fatalf("expected unready plan with missing endpoint & key errors, got ready=%v errors=%v", plan.Ready, plan.Errors)
	}
}

func TestPlanRunPersistenceAndTransitions(t *testing.T) {
	s := testStore(t)
	netItem, _ := s.CreateNetwork("runs", "10.66.6.0/24", "pf2", 51822)
	_, _ = s.AllocateNodeIP(netItem.ID, "hub-1", "")
	_, _ = s.AllocateNodeIP(netItem.ID, "sp-1", "")
	_, _ = s.ConfigureMember(netItem.ID, "hub-1", RoleHub, "203.0.113.2:51820", 51820)
	_ = s.RecordNodePublicKey(netItem.ID, "hub-1", fixtureWGPub(10))
	_ = s.RecordNodePublicKey(netItem.ID, "sp-1", fixtureWGPub(11))

	plan, err := s.BuildStarPlan(netItem.ID)
	if err != nil || !plan.Ready {
		t.Fatalf("plan not ready: %v %+v", err, plan)
	}
	detail, err := s.CreatePlanRun(plan, "owner-1")
	if err != nil || detail.Run.Status != PlanStatusStaging || len(detail.Nodes) != 2 {
		t.Fatalf("CreatePlanRun failed: %+v (%v)", detail, err)
	}
	_ = s.UpdatePlanNodeStatus(plan.PlanID, "hub-1", NodeRunCommitted, "")
	_ = s.UpdatePlanNodeStatus(plan.PlanID, "sp-1", NodeRunRolledBack, "apply failed")
	_ = s.UpdatePlanRunStatus(plan.PlanID, PlanStatusPartialCommitted, "1 committed, 1 rolled back")

	loaded, err := s.GetPlanRun(plan.PlanID)
	if err != nil || loaded.Run.Status != PlanStatusPartialCommitted {
		t.Fatalf("GetPlanRun mismatch: %+v (%v)", loaded, err)
	}
}

func TestACLCompilationAndCrossNetworkIsolation(t *testing.T) {
	s := testStore(t)
	netA, err := s.CreateNetwork("net-a", "10.66.30.0/24", "pf0", 51820)
	if err != nil {
		t.Fatal(err)
	}
	netB, err := s.CreateNetwork("net-b", "10.66.31.0/24", "pf1", 51821)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.AllocateNodeIP(netA.ID, "hub-a", "10.66.30.1")
	_, _ = s.AllocateNodeIP(netA.ID, "sp-a1", "10.66.30.2")
	_, _ = s.AllocateNodeIP(netA.ID, "sp-a2", "10.66.30.3")
	_, _ = s.AllocateNodeIP(netB.ID, "node-b", "10.66.31.1")

	_, _ = s.ConfigureMember(netA.ID, "hub-a", RoleHub, "203.0.113.10:51820", 51820)
	_ = s.RecordNodePublicKey(netA.ID, "hub-a", fixtureWGPub(21))
	_ = s.RecordNodePublicKey(netA.ID, "sp-a1", fixtureWGPub(22))
	_ = s.RecordNodePublicKey(netA.ID, "sp-a2", fixtureWGPub(23))

	// Cross-network ACL referencing node-b from net-a MUST fail closed.
	if _, err := s.CreateACLRule(netA.ID, "sp-a1", "node-b", "tcp", []int{443}, "cross-net"); !errors.Is(err, ErrCrossNetworkACL) {
		t.Fatalf("expected ErrCrossNetworkACL, got %v", err)
	}

	// Valid same-network ACL rule compiles to hub and destination spoke only.
	rule, err := s.CreateACLRule(netA.ID, "sp-a1", "sp-a2", "tcp", []int{8443, 443}, "allow https")
	if err != nil || rule.Ports != "443,8443" {
		t.Fatalf("CreateACLRule failed: %+v (%v)", rule, err)
	}

	plan, err := s.BuildStarPlan(netA.ID)
	if err != nil || !plan.Ready {
		t.Fatalf("BuildStarPlan with ACL failed: %v %+v", err, plan)
	}
	// hub-a gets the rule; sp-a2 (destination) gets the rule; sp-a1 (source only) gets 0 inbound ACL rules.
	if len(plan.Nodes[0].Spec.ACLRules) != 1 {
		t.Fatalf("expected hub to receive 1 ACL rule, got %d", len(plan.Nodes[0].Spec.ACLRules))
	}
	for _, n := range plan.Nodes[1:] {
		if n.NodeUUID == "sp-a2" && len(n.Spec.ACLRules) != 1 {
			t.Fatalf("expected destination sp-a2 to receive 1 ACL rule, got %d", len(n.Spec.ACLRules))
		}
		if n.NodeUUID == "sp-a1" && len(n.Spec.ACLRules) != 0 {
			t.Fatalf("expected non-destination sp-a1 to receive 0 ACL rules, got %d", len(n.Spec.ACLRules))
		}
	}
}

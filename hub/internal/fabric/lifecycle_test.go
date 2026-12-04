package fabric

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/komari-monitor/komari/database/models"
)

func TestRemovalUnblocksPlanAndQuarantinesAddress(t *testing.T) {
	s := testStore(t)
	if err := s.db.AutoMigrate(&models.OperationAudit{}); err != nil {
		t.Fatal(err)
	}
	n, _ := s.CreateNetwork("removal", "10.77.0.0/24", "pf0", 51820)
	for i, node := range []string{"core", "spoke", "unready"} {
		if _, err := s.AllocateNodeIP(n.ID, node, ""); err != nil {
			t.Fatal(err)
		}
		if node != "unready" {
			key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune('a'+i)), 32)))
			if err := s.RecordNodePublicKey(n.ID, node, key); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.ConfigureMember(n.ID, "core", RoleHub, "203.0.113.1:51820", 51820)
	if _, err := s.CreateACLRule(n.ID, "spoke", "unready", "tcp", []int{5201}, "test"); err != nil {
		t.Fatal(err)
	}
	old, _ := s.BuildStarPlan(n.ID)
	if old.Ready {
		t.Fatal("unready node did not block plan")
	}
	members, _ := s.ListAllocations(n.ID)
	address := members[2].Address
	if err := s.ReleaseNodeIPReviewed(n.ID, "unready", old.BaseRevision-1, "owner"); !errors.Is(err, ErrRevisionConflict) {
		t.Fatal("missing CAS", err)
	}
	if err := s.ReleaseNodeIPReviewed(n.ID, "unready", old.BaseRevision, "owner"); err != nil {
		t.Fatal(err)
	}
	next, _ := s.BuildStarPlan(n.ID)
	if !next.Ready || next.BaseRevision != old.BaseRevision+1 || len(next.Nodes) != 2 {
		t.Fatal("removal did not unblock plan", next)
	}
	acls, _ := s.ListACLRules(n.ID)
	if len(acls) != 0 {
		t.Fatal("removed member ACL survived")
	}
	if _, err := s.AllocateNodeIP(n.ID, "replacement", address); !errors.Is(err, ErrIPInUse) {
		t.Fatal("stale peer address reused", err)
	}
	replacement, err := s.AllocateNodeIP(n.ID, "replacement", "")
	if err != nil || replacement.Address == address {
		t.Fatal("automatic address reuse", err)
	}
	var audits []models.OperationAudit
	s.db.Where("action = ?", "network.member.remove").Find(&audits)
	if len(audits) != 1 || audits[0].ClientUUID != "unready" {
		t.Fatal("removal audit missing", audits)
	}
}

func TestLifecycleTransactionsFailWithoutPartialMutation(t *testing.T) {
	s := testStore(t)
	n, _ := s.CreateNetwork("atomic", "10.78.0.0/24", "pf0", 51820)
	s.AllocateNodeIP(n.ID, "spoke", "")
	before, _ := s.GetNetwork(n.ID)
	// A disk/SQL failure on revision update must undo the allocation key update.
	if err := s.db.Exec(`CREATE TRIGGER reject_revision BEFORE UPDATE ON fabric_networks BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	if err := s.RecordInterfacePublicKey("spoke", "pf0", key, 0); err == nil {
		t.Fatal("key update ignored SQL failure")
	}
	members, _ := s.ListAllocations(n.ID)
	after, _ := s.GetNetwork(n.ID)
	if members[0].PublicKey != "" || after.Revision != before.Revision {
		t.Fatal("partial key registration")
	}
	s.db.Exec("DROP TRIGGER reject_revision")
	// Missing audit storage must also undo removal, ACL deletion and quarantine.
	if err := s.ReleaseNodeIPReviewed(n.ID, "spoke", after.Revision, "owner"); err == nil {
		t.Fatal("removal ignored audit failure")
	}
	members, _ = s.ListAllocations(n.ID)
	var count int64
	s.db.Model(&FabricReleasedAddress{}).Count(&count)
	if len(members) != 1 || count != 0 {
		t.Fatal("partial removal")
	}
}

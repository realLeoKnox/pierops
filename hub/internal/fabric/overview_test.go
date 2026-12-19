package fabric

import (
	"context"
	"testing"
	"time"
)

func TestOverviewKeepsEvidenceScopedAcrossNetworks(t *testing.T) {
	s, p := patrolFixture(t)
	other, err := s.CreateNetwork("empty", "10.67.0.0/24", "pf1", 51821)
	if err != nil {
		t.Fatal(err)
	}
	sample := FabricSnapshot{NetworkID: p.NetworkID, Revision: p.Revision, Members: 1, Samples: 1, Payload: []byte("not loaded")}
	if err := s.db.Create(&sample).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Create(&FabricSnapshot{NetworkID: p.NetworkID, Revision: p.Revision, Members: 1, Payload: []byte("config only")}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Create(&FabricAlert{NetworkID: p.NetworkID, Kind: "missing"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Create(&AlertNotice{NetworkID: other.ID, Snapshot: 88, State: "failed"}).Error; err != nil {
		t.Fatal(err)
	}
	rows, err := s.Overview(context.Background(), time.Now().UTC())
	if err != nil || len(rows) != 2 {
		t.Fatal("overview", err)
	}
	a, b := rows[0], rows[1]
	if a.NetworkID != p.NetworkID || a.Evidence == nil || a.Evidence.ID != sample.ID || len(a.Evidence.Payload) != 0 || a.Members != 1 || a.Unread != 1 || a.LastRun == nil || a.LastRun.ID != p.Running || a.DeliveryIssues != 0 {
		t.Fatal("unexpected summary", a)
	}
	if b.NetworkID != other.ID || b.Members != 0 || b.Evidence != nil || b.Unread != 0 || b.DeliveryIssues != 1 || b.LastRun != nil {
		t.Fatal("unexpected second network", b)
	}
}

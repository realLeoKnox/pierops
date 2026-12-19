package fabric

import "time"

// Independently versioned, allowlisted export. Never embed a storage row here.
type Handoff struct {
	BackgroundPaused bool             `json:"background_paused"`
	Schema           string           `json:"schema"`
	AsOf             time.Time        `json:"as_of"`
	Networks         []NetworkSummary `json:"networks"`
}

type NetworkSummary struct {
	Index          int              `json:"index"`
	Revision       int64            `json:"revision"`
	Members        int              `json:"members"`
	Active         int              `json:"open_alerts"`
	Unread         int              `json:"unacknowledged"`
	Coverage       string           `json:"coverage"`
	Evidence       *EvidenceSummary `json:"evidence,omitempty"`
	Remaining      int              `json:"remaining_rounds"`
	StalePlan      bool             `json:"stale_plan"`
	LastOutcome    string           `json:"last_patrol"`
	Notices        bool             `json:"notifications_enabled"`
	Queued         int              `json:"queued_or_sending"`
	DeliveryIssues int              `json:"retained_delivery_issues_24h"`
}

type EvidenceSummary struct {
	Saved    time.Time `json:"saved_at"`
	Revision int64     `json:"revision"`
	Samples  int       `json:"samples"`
	Members  int       `json:"members"`
}

func SummarizeOverview(now time.Time, rows []Overview) Handoff {
	out := Handoff{BackgroundPaused: BackgroundPaused(), Schema: "pierops.fabric.handoff.v1", AsOf: now.UTC(), Networks: make([]NetworkSummary, 0, len(rows))}
	for i, n := range rows {
		summary := NetworkSummary{Index: i + 1, Revision: n.Revision, Members: n.Members, Active: n.Active, Unread: n.Unread,
			Coverage: "unknown", Remaining: n.Remaining, StalePlan: n.Remaining > 0 && n.PlanRevision != n.Revision, LastOutcome: "none",
			Notices: n.Notices, Queued: n.Queued, DeliveryIssues: n.DeliveryIssues}
		if e := n.Evidence; e != nil && e.NetworkID == n.NetworkID && e.Samples > 0 {
			summary.Evidence = &EvidenceSummary{Saved: e.CreatedAt.UTC(), Revision: e.Revision, Samples: e.Samples, Members: e.Members}
			switch {
			case e.Revision != n.Revision || e.Members != n.Members:
				summary.Coverage = "stale"
			case e.Samples == n.Members:
				summary.Coverage = "complete"
			default:
				summary.Coverage = "partial"
			}
		}
		if r := n.LastRun; r != nil && r.NetworkID == n.NetworkID {
			switch r.Outcome {
			case "completed", "partial", "running", "interrupted", "cancelled", "expired", "stale", "unavailable", "denied", "not_saved":
				summary.LastOutcome = r.Outcome
			default:
				summary.LastOutcome = "unknown"
			}
		}
		out.Networks = append(out.Networks, summary)
	}
	return out
}

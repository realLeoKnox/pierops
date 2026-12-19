package fabric

import (
	"crypto/rand"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	"github.com/komari-monitor/komari/web/api"
)

// A bounded, process-local cache keeps the browser from supplying observations.
// IDs are opaque selectors, not credentials. Every request still needs owner access.
const maxSampleRefs = 256

type sampleRef struct {
	id, actor, node string
	network         uint
	revision        int64
	obs             fabricstore.SnapshotObservation
	expires         time.Time
	timer           *time.Timer
}

var recent struct {
	sync.Mutex
	next  int
	slots [maxSampleRefs]sampleRef
}

func rememberSample(actor string, r fabricstore.InspectionResult) string {
	obs := snapshotObservation(r)
	recent.Lock()
	defer recent.Unlock()
	slot := recent.next
	id := rand.Text()
	if old := recent.slots[slot].timer; old != nil {
		old.Stop()
	}
	recent.slots[slot] = sampleRef{expires: time.Now().Add(5 * time.Minute), id: id, actor: actor, node: r.NodeUUID, network: r.NetworkID, revision: r.DesiredRevision, obs: obs}
	recent.next = (slot + 1) % maxSampleRefs
	recent.slots[slot].timer = time.AfterFunc(5*time.Minute, func() {
		recent.Lock()
		defer recent.Unlock()
		if recent.slots[slot].id == id {
			recent.slots[slot] = sampleRef{}
		}
	})
	return id
}

func snapshotObservation(r fabricstore.InspectionResult) fabricstore.SnapshotObservation {
	issues := make(map[string]int)
	for _, peer := range r.Peers {
		if peer.State != "match" {
			issues[peer.State]++
		}
	}
	return fabricstore.SnapshotObservation{ManagedInspection: r.Observed, PeerIssues: issues}
}

func resolveSamples(actor string, network uint, revision int64, ids []string) (map[string]fabricstore.SnapshotObservation, error) {
	recent.Lock()
	defer recent.Unlock()
	samples := make(map[string]fabricstore.SnapshotObservation, len(ids))
	for _, id := range ids {
		for i := range recent.slots {
			ref := &recent.slots[i]
			if id != "" && ref.id == id && ref.actor == actor && ref.network == network && ref.revision == revision && time.Now().Before(ref.expires) {
				samples[ref.node] = ref.obs
				break
			}
		}
	}
	if len(samples) != len(ids) {
		return nil, fabricstore.ErrSnapshotEvidence
	}
	return samples, nil
}

func snapshotRequest(c *gin.Context) (*fabricstore.Store, uint) {
	c.Header("Cache-Control", "no-store")
	network, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize)
	if err != nil || network == 0 {
		api.RespondError(c, 400, "invalid network")
		return nil, 0
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, 503, "fabric store unavailable")
		return nil, 0
	}
	return store, uint(network)
}

func HandleCreateSnapshot(c *gin.Context) {
	store, network := snapshotRequest(c)
	if store == nil {
		return
	}
	var req struct {
		Revision   int64    `json:"base_revision"`
		References []string `json:"sample_refs"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	if c.ShouldBindJSON(&req) != nil || req.Revision <= 0 || len(req.References) > maxSampleRefs {
		api.RespondError(c, 400, "invalid snapshot request")
		return
	}
	actor := access.Actor(api.OperationMeta(c))
	samples, err := resolveSamples(actor, network, req.Revision, req.References)
	if err != nil {
		api.RespondError(c, 422, "inspection unavailable")
		return
	}
	row, err := store.SaveSnapshot(c.Request.Context(), network, req.Revision, actor, samples)
	switch {
	case errors.Is(err, fabricstore.ErrRevisionConflict):
		api.RespondError(c, 409, "network revision changed")
	case errors.Is(err, fabricstore.ErrSnapshotEvidence):
		api.RespondError(c, 422, "inspection expired")
	case errors.Is(err, fabricstore.ErrSnapshotSize):
		api.RespondError(c, 413, "snapshot too large")
	case errors.Is(err, fabricstore.ErrNotFound):
		api.RespondError(c, 404, "network not found")
	case err != nil:
		api.RespondError(c, 500, "snapshot not saved")
	default:
		api.RespondSuccess(c, row)
	}
}

func HandleListSnapshots(c *gin.Context) {
	store, network := snapshotRequest(c)
	if store == nil {
		return
	}
	rows, err := store.ListSnapshots(network)
	if err != nil {
		api.RespondError(c, 500, "snapshot list unavailable")
		return
	}
	api.RespondSuccess(c, rows)
}

func HandleSnapshot(c *gin.Context) {
	store, network := snapshotRequest(c)
	if store == nil {
		return
	}
	id, err := strconv.ParseUint(c.Param("snapshot"), 10, strconv.IntSize)
	if err != nil || id == 0 {
		api.RespondError(c, 400, "invalid snapshot")
		return
	}
	detail, err := store.Snapshot(network, uint(id))
	if errors.Is(err, fabricstore.ErrNotFound) {
		api.RespondError(c, 404, "snapshot not found")
		return
	}
	if err != nil {
		api.RespondError(c, 500, "snapshot unavailable")
		return
	}
	api.RespondSuccess(c, detail)
}

func HandleAlerts(c *gin.Context) {
	store, network := snapshotRequest(c)
	if store == nil {
		return
	}
	rows, err := store.Alerts(network)
	if err != nil {
		api.RespondError(c, 500, "alerts unavailable")
		return
	}
	api.RespondSuccess(c, rows)
}

func HandleAcknowledgeAlert(c *gin.Context) {
	store, network := snapshotRequest(c)
	if store == nil {
		return
	}
	id, err := strconv.ParseUint(c.Param("alert"), 10, strconv.IntSize)
	var req struct {
		LastSnapshot uint `json:"last_snapshot"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	if err != nil || id == 0 || c.ShouldBindJSON(&req) != nil || req.LastSnapshot == 0 {
		api.RespondError(c, 400, "invalid alert reference")
		return
	}
	err = store.AcknowledgeAlert(c.Request.Context(), network, uint(id), req.LastSnapshot, access.Actor(api.OperationMeta(c)))
	switch {
	case errors.Is(err, fabricstore.ErrRevisionConflict):
		api.RespondError(c, 409, "alert changed or unavailable")
	case err != nil:
		api.RespondError(c, 500, "acknowledgement unavailable")
	default:
		api.RespondSuccess(c, gin.H{"acknowledged": true})
	}
}

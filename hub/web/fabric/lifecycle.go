package fabric

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	fabricstore "github.com/komari-monitor/komari/internal/fabric"
	"github.com/komari-monitor/komari/web/api"
)

// The remote key change cannot be atomic with Hub SQL. Never report success
// when registration fails after the helper has changed its local key.
func changeNodeKey(ctx context.Context, store *fabricstore.Store, uuid, iface, op string, networkID uint, dispatch dispatchFunc) (json.RawMessage, error) {
	ids, err := store.NodeKeyNetworks(uuid, iface, networkID)
	if err != nil {
		return nil, err
	}
	// A previously allocated target must still exist when registering the key.
	if len(ids) > 0 {
		networkID = ids[0]
	}
	raw, err := dispatch(ctx, uuid, op, map[string]any{"interface": iface})
	if err != nil {
		return nil, err
	}
	var key struct {
		Interface string `json:"interface"`
		PublicKey string `json:"public_key"`
	}
	if json.Unmarshal(raw, &key) != nil || key.Interface != iface || fabricstore.ValidateWireGuardPublicKey(key.PublicKey) != nil {
		return nil, errors.New("local key operation completed but response could not be verified; reconcile with keygen before applying a plan")
	}
	if err := store.RecordInterfacePublicKey(uuid, iface, key.PublicKey, networkID); err != nil {
		return nil, errors.New("local key operation completed but Hub registration failed; reconcile with keygen before applying a plan")
	}
	return raw, nil
}

func HandleDeleteMember(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	uuid := strings.TrimSpace(c.Param("uuid"))
	var req struct {
		ConfirmUUID  string `json:"confirm_uuid"`
		BaseRevision int64  `json:"base_revision"`
	}
	if err != nil || id == 0 || uuid == "" || c.ShouldBindJSON(&req) != nil || req.ConfirmUUID != uuid || req.BaseRevision <= 0 {
		api.RespondError(c, http.StatusBadRequest, "matching confirm_uuid and positive base_revision are required")
		return
	}
	networkApplyMu.Lock()
	defer networkApplyMu.Unlock()
	if c.Request.Context().Err() != nil {
		return
	}
	// Re-read the owner boundary after any wait for the active apply wave.
	if !api.AuthorizeOperation(c, access.Manage, "") {
		return
	}
	if err := api.VerifySensitive2FA(c); err != nil {
		api.RespondError(c, http.StatusUnauthorized, "sensitive verification required")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	err = store.ReleaseNodeIPReviewed(uint(id), uuid, req.BaseRevision, access.Actor(api.OperationMeta(c)))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, fabricstore.ErrNotFound) {
			status = http.StatusNotFound
		}
		if errors.Is(err, fabricstore.ErrRevisionConflict) {
			status = http.StatusConflict
		}
		api.RespondError(c, status, "member removal rejected")
		return
	}
	api.RespondSuccess(c, gin.H{"removed_uuid": uuid, "requires_plan_apply": true, "address_quarantined": true, "note": "Desired membership removed; re-preview and apply surviving peers. Offline peers and the removed node require out-of-band review; no immediate data-plane revocation is claimed."})
}

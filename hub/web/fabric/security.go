package fabric

import (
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

func HandleListACLs(c *gin.Context) {
	netID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || netID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid network id")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	rules, err := store.ListACLRules(uint(netID))
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "failed to list ACL rules")
		return
	}
	api.RespondSuccess(c, rules)
}

func HandleCreateACL(c *gin.Context) {
	networkApplyMu.Lock()
	defer networkApplyMu.Unlock()
	netID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || netID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid network id")
		return
	}
	var req struct {
		SrcNodeUUID string `json:"src_node_uuid"`
		DstNodeUUID string `json:"dst_node_uuid"`
		Protocol    string `json:"protocol"`
		Ports       []int  `json:"ports"`
		Description string `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, http.StatusBadRequest, "invalid ACL rule payload")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	created, err := store.CreateACLRule(uint(netID), req.SrcNodeUUID, req.DstNodeUUID, req.Protocol, req.Ports, req.Description)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, fabricstore.ErrCrossNetworkACL) {
			status = http.StatusForbidden
		}
		api.RespondError(c, status, err.Error())
		return
	}
	api.RespondSuccess(c, created)
}

func HandleDeleteACL(c *gin.Context) {
	networkApplyMu.Lock()
	defer networkApplyMu.Unlock()
	netID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || netID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid network id")
		return
	}
	ruleID, err := strconv.ParseUint(strings.TrimSpace(c.Param("rule_id")), 10, 64)
	if err != nil || ruleID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid rule id")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	if err := store.DeleteACLRule(uint(netID), uint(ruleID)); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, fabricstore.ErrNotFound) {
			status = http.StatusNotFound
		}
		api.RespondError(c, status, err.Error())
		return
	}
	api.RespondSuccess(c, gin.H{"deleted": ruleID})
}

// HandleNodeRotateKey triggers a local X25519 key rotation on pierops-net-helper
// (requires network.key.rotate permission + explicit confirm="ROTATE"), updates
// the stored public key & bumps network revision so peers must be re-applied.
func HandleNodeRotateKey(c *gin.Context) {
	uuid := strings.TrimSpace(c.Param("uuid"))
	if uuid == "" {
		api.RespondError(c, http.StatusBadRequest, "node uuid is required")
		return
	}
	if !api.AuthorizeOperation(c, access.NetworkKeyRotate, uuid) {
		return
	}
	var req struct {
		Interface string `json:"interface"`
		NetworkID uint   `json:"network_id"`
		Confirm   string `json:"confirm"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Confirm) != "ROTATE" {
		api.RespondError(c, http.StatusBadRequest, "explicit confirmation confirm=\"ROTATE\" is required")
		return
	}
	iface := strings.TrimSpace(req.Interface)
	if iface == "" {
		iface = "pf0"
	}
	if err := fabricstore.ValidateInterfaceName(iface); err != nil {
		api.RespondError(c, http.StatusBadRequest, err.Error())
		return
	}
	networkApplyMu.Lock()
	defer networkApplyMu.Unlock()
	if c.Request.Context().Err() != nil {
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
	raw, err := changeNodeKey(c.Request.Context(), store, uuid, iface, "rotate_key", req.NetworkID, Call)
	if err != nil {
		respondFabricError(c, err)
		return
	}
	var rot struct {
		Interface     string `json:"interface"`
		PublicKey     string `json:"public_key"`
		KeyID         string `json:"key_id"`
		PreviousKeyID string `json:"previous_key_id,omitempty"`
		CutoverNote   string `json:"cutover_note"`
	}
	if err := json.Unmarshal(raw, &rot); err != nil || rot.PublicKey == "" {
		api.RespondError(c, http.StatusBadGateway, "invalid rotate_key response from node helper")
		return
	}
	api.RespondSuccess(c, rot)
}

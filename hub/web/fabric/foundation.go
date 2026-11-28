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

func HandleListNetworks(c *gin.Context) {
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	nets, err := store.ListNetworks()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "failed to list fabric networks")
		return
	}
	api.RespondSuccess(c, nets)
}

func HandleCreateNetwork(c *gin.Context) {
	var req struct {
		Name          string `json:"name"`
		CIDR          string `json:"cidr"`
		InterfaceName string `json:"interface_name"`
		RouteTable    int    `json:"route_table"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, http.StatusBadRequest, "invalid network request payload")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	created, err := store.CreateNetwork(req.Name, req.CIDR, req.InterfaceName, req.RouteTable)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, fabricstore.ErrCIDROverlap) {
			status = http.StatusConflict
		}
		api.RespondError(c, status, err.Error())
		return
	}
	api.RespondSuccess(c, created)
}

func HandleListAllocations(c *gin.Context) {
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
	list, err := store.ListAllocations(uint(netID))
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "failed to list allocations")
		return
	}
	api.RespondSuccess(c, list)
}

func HandleAllocateNodeIP(c *gin.Context) {
	netID, err := strconv.ParseUint(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || netID == 0 {
		api.RespondError(c, http.StatusBadRequest, "invalid network id")
		return
	}
	var req struct {
		NodeUUID    string `json:"node_uuid"`
		PreferredIP string `json:"preferred_ip"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.NodeUUID) == "" {
		api.RespondError(c, http.StatusBadRequest, "node_uuid is required")
		return
	}
	store, err := fabricstore.Default()
	if err != nil {
		api.RespondError(c, http.StatusInternalServerError, "fabric store unavailable")
		return
	}
	alloc, err := store.AllocateNodeIP(uint(netID), req.NodeUUID, req.PreferredIP)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, fabricstore.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, fabricstore.ErrIPInUse), errors.Is(err, fabricstore.ErrAlreadyAllocated), errors.Is(err, fabricstore.ErrPoolExhausted):
			status = http.StatusConflict
		}
		api.RespondError(c, status, err.Error())
		return
	}
	api.RespondSuccess(c, alloc)
}

// HandleNodeKeygen requests pierops-net-helper on the target node to generate
// or load a local WireGuard X25519 keypair (0600) and returns ONLY the public
// key metadata. Optionally records the public key on an existing IPAM allocation.
func HandleNodeKeygen(c *gin.Context) {
	uuid := strings.TrimSpace(c.Param("uuid"))
	if uuid == "" {
		api.RespondError(c, http.StatusBadRequest, "node uuid is required")
		return
	}
	if !api.AuthorizeOperation(c, access.NetworkInterfaceWrite, uuid) {
		return
	}
	var req struct {
		Interface string `json:"interface"`
		NetworkID uint   `json:"network_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		api.RespondError(c, http.StatusBadRequest, "invalid keygen request")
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
	raw, err := Call(c.Request.Context(), uuid, "keygen", map[string]any{"interface": iface})
	if err != nil {
		respondFabricError(c, err)
		return
	}
	var keyInfo struct {
		Interface string `json:"interface"`
		PublicKey string `json:"public_key"`
		KeyID     string `json:"key_id"`
		Created   bool   `json:"created"`
	}
	if err := json.Unmarshal(raw, &keyInfo); err != nil || keyInfo.PublicKey == "" {
		api.RespondError(c, http.StatusBadGateway, "invalid keygen response from node helper")
		return
	}
	if req.NetworkID > 0 {
		if store, sErr := fabricstore.Default(); sErr == nil {
			_ = store.RecordNodePublicKey(req.NetworkID, uuid, keyInfo.PublicKey)
		}
	}
	api.RespondSuccess(c, keyInfo)
}

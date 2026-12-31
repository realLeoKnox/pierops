package terminal

import (
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/accounts"
	"github.com/komari-monitor/komari/database/clients"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/pkg/rpc"
	agent "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/api"
	"github.com/komari-monitor/komari/web/security"
)

const prepareTTL = 30 * time.Second
const maxPending = 1024

type browserBinding struct {
	user, node string
	session    [sha256.Size]byte
	factor     [sha256.Size]byte
}

func binding(meta *rpc.ContextMeta, node string) (browserBinding, bool) {
	if meta == nil || meta.Principal == nil || meta.Principal.Type != rpc.PrincipalUser || meta.Principal.UserUUID == "" || meta.SessionToken == "" || node == "" {
		return browserBinding{}, false
	}
	return browserBinding{user: meta.Principal.UserUUID, node: node, session: sha256.Sum256([]byte(meta.SessionToken))}, true
}

type pending struct {
	browserBinding
	expires time.Time
}

// Local to this Hub process. Neither OTP nor raw cookies enter this store.
type preparationStore struct {
	mu      sync.Mutex
	entries map[string]pending
}

var preparations = preparationStore{entries: make(map[string]pending)}

func (s *preparationStore) issue(b browserBinding, now time.Time) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for id, p := range s.entries {
		if !now.Before(p.expires) {
			delete(s.entries, id)
		} else if p.user == b.user {
			count++
		}
	}
	if len(s.entries) >= maxPending || count >= 16 {
		return "", false
	}
	id := rand.Text()
	s.entries[id] = pending{b, now.Add(prepareTTL)}
	return id, true
}

func (s *preparationStore) consume(id string, b browserBinding) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.entries[id]
	if !ok || p.browserBinding != b {
		return false
	}
	delete(s.entries, id)
	return time.Now().Before(p.expires)
}

// The browser surface intentionally accepts only same-origin user sessions.
// Agent connections use the independent machine transport endpoint.
func browserIdentity(c *gin.Context) (browserBinding, bool) {
	c.Header("Cache-Control", "no-store")
	b, ok := binding(api.OperationMeta(c), c.Param("uuid"))
	if !ok || !security.OriginMatchesHost(c.GetHeader("Origin"), c.Request.Host) {
		api.RespondError(c, http.StatusForbidden, "Same-origin user session required")
		return browserBinding{}, false
	}
	if !security.CheckBrowserMutation(c) {
		return browserBinding{}, false
	}
	// Invalidate outstanding references across factor enrollment or replacement.
	user, err := accounts.GetUserByUUID(b.user)
	if err != nil {
		api.RespondError(c, 403, "Session unavailable")
		return browserBinding{}, false
	}
	b.factor = sha256.Sum256([]byte(user.TwoFactor))
	return b, true
}

func ready(c *gin.Context, node string) bool {
	if _, err := clients.GetClientByUUID(node); err != nil {
		api.RespondError(c, http.StatusNotFound, "Node unavailable")
		return false
	}
	if !agent.CanControl(node, access.Terminal) {
		api.RespondError(c, http.StatusConflict, "Terminal unavailable")
		return false
	}
	return true
}

func Prepare(c *gin.Context) {
	b, ok := browserIdentity(c)
	if !ok || !api.AuthorizeOperation(c, access.Terminal, b.node) {
		return
	}
	if c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || c.Request.ContentLength != 0 || len(c.Request.TransferEncoding) > 0 || len(c.Request.Header.Values("X-2FA-Code")) > 1 {
		api.RespondError(c, 400, "Expected an empty request with optional X-2FA-Code")
		return
	}
	if err := api.VerifySensitive2FACore(b.user, c.GetHeader("X-2FA-Code"), false); err != nil {
		api.RespondError(c, 401, "Terminal verification failed")
		return
	}
	if !ready(c, b.node) {
		return
	}
	now := time.Now()
	id, ok := preparations.issue(b, now)
	if !ok {
		api.RespondError(c, 429, "Too many pending terminal requests")
		return
	}
	api.RespondSuccess(c, gin.H{"prepare_id": id, "expires_at": now.Add(prepareTTL).UTC()})
}

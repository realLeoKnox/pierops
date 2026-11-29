package security

import (
	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/requestlimit"
	"net/http"
	"time"
)

const rpcGuardKey = "pierops.private.rpc.guard"
const rpcAdmittedKey = "pierops.private.rpc.admitted"

type RPCGuard struct {
	requests, ips, globalCalls, ipCalls, principals *requestlimit.Limiter
	slots                                           chan struct{}
}

func NewRPCGuard() *RPCGuard {
	return &RPCGuard{
		requests: requestlimit.New(40, 64, 1, time.Hour), ips: requestlimit.New(10, 32, 4096, 10*time.Minute),
		globalCalls: requestlimit.New(200, 256, 1, time.Hour), ipCalls: requestlimit.New(20, 64, 4096, 10*time.Minute), principals: requestlimit.New(20, 64, 4096, 10*time.Minute), slots: make(chan struct{}, 8),
	}
}

var fallbackRPCGuard = NewRPCGuard()

func RPCGuardFor(c *gin.Context) *RPCGuard {
	if value, ok := c.Get(rpcGuardKey); ok {
		if guard, ok := value.(*RPCGuard); ok {
			return guard
		}
	}
	return fallbackRPCGuard
}
func (g *RPCGuard) Bind(c *gin.Context) {
	if _, ok := c.Get(rpcGuardKey); !ok {
		c.Set(rpcGuardKey, g)
	}
}
func rejectRPC(c *gin.Context) {
	c.Header("Retry-After", "1")
	c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"status": "error", "message": "RPC budget exceeded"})
}

// Middleware executes before identity extraction, bounding body allocation even
// for unauthenticated POSTs. ClientIP uses the explicitly configured proxy list.
func (g *RPCGuard) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.URL.Path != "/api/rpc2" {
			c.Next()
			return
		}
		g.Bind(c)
		if c.Request.Method != "POST" {
			c.Next()
			return
		}
		release, ok := g.Admit(c)
		if !ok {
			return
		}
		defer release()
		c.Next()
	}
}
func (g *RPCGuard) Admit(c *gin.Context) (func(), bool) {
	if c.GetBool(rpcAdmittedKey) {
		return func() {}, true
	}
	now := time.Now()
	if !g.requests.Allow("all", 1, now) || !g.ips.Allow(c.ClientIP(), 1, now) {
		rejectRPC(c)
		return nil, false
	}
	select {
	case g.slots <- struct{}{}:
	default:
		rejectRPC(c)
		return nil, false
	}
	c.Set(rpcAdmittedKey, true)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8*1024*1024)
	return func() { <-g.slots }, true
}

// Charge reserves the entire batch before any dispatch. Verified principal IDs
// are supplied by the RPC boundary; no client header is used as an identity.
func (g *RPCGuard) Charge(c *gin.Context, principal string, count int) bool {
	now := time.Now()
	if !g.globalCalls.Allow("all", count, now) || !g.ipCalls.Allow(c.ClientIP(), count, now) || !g.principals.Allow(principal, count, now) {
		return false
	}
	return true
}

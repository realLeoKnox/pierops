package public

import (
	"crypto/sha256"
	"encoding/hex"
	"github.com/komari-monitor/komari/internal/requestlimit"
	"strings"
	"sync"
	"time"
)

type loginAdmission struct {
	ip, user, global *requestlimit.Limiter
	slots            chan struct{}
}

func newLoginAdmission() *loginAdmission {
	return &loginAdmission{ip: requestlimit.New(.5, 12, 4096, 10*time.Minute), user: requestlimit.New(.1, 6, 4096, 10*time.Minute), global: requestlimit.New(3, 24, 1, time.Hour), slots: make(chan struct{}, 4)}
}

var loginGuard = newLoginAdmission()

// Tests replace the whole guard only while requests are stopped.
var loginGuardMu sync.RWMutex

func currentLoginGuard() *loginAdmission {
	loginGuardMu.RLock()
	defer loginGuardMu.RUnlock()
	return loginGuard
}
func (g *loginAdmission) begin(ip string, now time.Time) (func(), bool) {
	if !g.global.Allow("global", 1, now) || !g.ip.Allow(ip, 1, now) {
		return nil, false
	}
	select {
	case g.slots <- struct{}{}:
		return func() { <-g.slots }, true
	default:
		return nil, false
	}
}
func (g *loginAdmission) account(name string, now time.Time) bool {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(name))))
	return g.user.Allow(hex.EncodeToString(sum[:]), 1, now)
}

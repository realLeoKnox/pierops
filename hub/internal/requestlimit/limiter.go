// Package requestlimit provides bounded, expiring admission buckets. Saturation
// denies new keys instead of allocating unbounded attacker-controlled state.
package requestlimit

import (
	"math"
	"sync"
	"time"
)

type bucket struct {
	tokens float64
	at     time.Time
}
type Limiter struct {
	mu          sync.Mutex
	rate, burst float64
	capacity    int
	idle        time.Duration
	gc          time.Time
	keys        map[string]bucket
}

func New(rate, burst float64, capacity int, idle time.Duration) *Limiter {
	return &Limiter{rate: rate, burst: burst, capacity: capacity, idle: idle, keys: make(map[string]bucket)}
}
func (l *Limiter) Allow(key string, cost int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cost < 1 || float64(cost) > l.burst || len(key) > 256 {
		return false
	}
	if l.gc.IsZero() || now.Sub(l.gc) >= time.Minute {
		for k, b := range l.keys {
			if now.Sub(b.at) > l.idle {
				delete(l.keys, k)
			}
		}
		l.gc = now
	}
	b, ok := l.keys[key]
	if !ok {
		if len(l.keys) >= l.capacity {
			return false
		}
		b = bucket{tokens: l.burst, at: now}
	}
	if now.After(b.at) {
		b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
		b.at = now
	}
	allowed := b.tokens >= float64(cost)
	if allowed {
		b.tokens -= float64(cost)
	}
	l.keys[key] = b
	return allowed
}

package gateway

import (
	"math"
	"sync"
	"time"
)

// TokenBucket is a per-key token bucket: capacity = the key's
// per-minute limit, refilling at limit/60 tokens per second. One
// token per request (this limits request rate, not token spend —
// spend is the monthly budget's job).
type TokenBucket struct {
	mu       sync.Mutex
	capacity float64
	rate     float64 // tokens per second
	tokens   float64
	last     time.Time
}

func NewTokenBucket(perMin int, now time.Time) *TokenBucket {
	return &TokenBucket{
		capacity: float64(perMin),
		rate:     float64(perMin) / 60.0,
		tokens:   float64(perMin),
		last:     now,
	}
}

// Allow consumes one token. When empty it returns false and the
// whole seconds until one token is available (for Retry-After).
func (b *TokenBucket) Allow(now time.Time) (bool, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(b.capacity, b.tokens+elapsed*b.rate)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	missing := 1 - b.tokens
	return false, int(math.Ceil(missing / b.rate))
}

// Limiter keeps one bucket per API key id.
type Limiter struct {
	mu      sync.Mutex
	buckets map[int64]*TokenBucket
	Now     func() time.Time // injectable for tests
}

func NewLimiter() *Limiter {
	return &Limiter{buckets: map[int64]*TokenBucket{}, Now: time.Now}
}

// Allow reports whether a request from keyID (limited at perMin
// requests/minute) may proceed. perMin <= 0 means unlimited.
func (l *Limiter) Allow(keyID int64, perMin int) (bool, int) {
	if perMin <= 0 {
		return true, 0
	}
	l.mu.Lock()
	b, ok := l.buckets[keyID]
	if !ok {
		b = NewTokenBucket(perMin, l.Now())
		l.buckets[keyID] = b
	}
	l.mu.Unlock()
	return b.Allow(l.Now())
}

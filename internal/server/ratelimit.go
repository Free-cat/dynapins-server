package server

import (
	"math"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Rate limiting on /v1/pins is a per-instance safety cap, not the primary
// defense. Production deployments should put a rate limiter at the edge
// (ingress controller, load balancer or reverse proxy) that applies a global
// policy across all replicas; this limiter only bounds the traffic that
// reaches a single process and protects its cache and outbound dial budget.
// Because it keys on r.RemoteAddr, it also only sees the proxy's address when
// the server sits behind a proxy unless the proxy passes the client address
// through and the server is configured to trust it. X-Forwarded-For is
// intentionally not trusted here.

const (
	// maxTrackedClients caps the per-IP limiter map so a spoofed/client-heavy
	// source address distribution cannot grow it without bound.
	maxTrackedClients = 10000
	// idleClientTTL is how long a client's limiter may go unused before it is
	// evicted by the periodic sweep.
	idleClientTTL = 10 * time.Minute
	// clientSweepInterval bounds how often the full-map sweep runs.
	clientSweepInterval = time.Minute
)

// clientLimiter is the token bucket for one client address.
type clientLimiter struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// ipRateLimiter applies a token bucket per client IP.
type ipRateLimiter struct {
	rps   float64
	burst int

	mu        sync.Mutex
	clients   map[string]*clientLimiter
	lastSweep time.Time

	// now is replaceable in tests.
	now func() time.Time
}

// newIPRateLimiter returns nil when rps <= 0, which disables rate limiting.
func newIPRateLimiter(rps float64, burst int) *ipRateLimiter {
	if rps <= 0 {
		return nil
	}
	if burst <= 0 {
		burst = int(math.Ceil(rps))
		if burst < 1 {
			burst = 1
		}
	}
	return &ipRateLimiter{
		rps:     rps,
		burst:   burst,
		clients: make(map[string]*clientLimiter),
		now:     time.Now,
	}
}

// allow reports whether a request from key may proceed. When it may not, the
// second return value is the suggested Retry-After delay.
func (l *ipRateLimiter) allow(key string) (bool, time.Duration) {
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	// Sweep idle clients periodically, and always before the map is allowed
	// to reach its cap, so the map stays bounded under address churn.
	if l.lastSweep.IsZero() ||
		now.Sub(l.lastSweep) >= clientSweepInterval ||
		len(l.clients) >= maxTrackedClients {
		l.sweepLocked(now)
	}

	client, ok := l.clients[key]
	if !ok {
		if len(l.clients) >= maxTrackedClients {
			l.evictOldestLocked()
		}
		client = &clientLimiter{limiter: rate.NewLimiter(rate.Limit(l.rps), l.burst)}
		l.clients[key] = client
	}
	client.lastSeen = now

	if client.limiter.Allow() {
		return true, 0
	}
	return false, l.retryAfter()
}

// retryAfter is the time needed to refill one token, rounded up to whole
// seconds for the Retry-After header (at least one second).
func (l *ipRateLimiter) retryAfter() time.Duration {
	seconds := int(math.Ceil(1 / l.rps))
	if seconds < 1 {
		seconds = 1
	}
	return time.Duration(seconds) * time.Second
}

// sweepLocked drops clients that have been idle longer than idleClientTTL.
// Callers must hold l.mu.
func (l *ipRateLimiter) sweepLocked(now time.Time) {
	l.lastSweep = now
	for key, client := range l.clients {
		if now.Sub(client.lastSeen) >= idleClientTTL {
			delete(l.clients, key)
		}
	}
}

// evictOldestLocked removes the least recently seen client. Callers must hold
// l.mu.
func (l *ipRateLimiter) evictOldestLocked() {
	var oldestKey string
	var oldestSeen time.Time
	for key, client := range l.clients {
		if oldestKey == "" || client.lastSeen.Before(oldestSeen) {
			oldestKey = key
			oldestSeen = client.lastSeen
		}
	}
	if oldestKey != "" {
		delete(l.clients, oldestKey)
	}
}

// clientIP extracts the client address from a request. The host portion of
// RemoteAddr is used and X-Forwarded-For is deliberately ignored: the header
// is attacker-controlled unless a trusted proxy strips and rewrites it.
func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

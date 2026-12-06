package server

import (
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Rate limiting on /v1/pins is a per-instance safety cap, not the primary
// defense. Production deployments should put a rate limiter at the edge
// (ingress controller, load balancer or reverse proxy) that applies a global
// policy across all replicas; this limiter only bounds the traffic that
// reaches a single process and protects its cache and outbound dial budget.
// The client key is derived from RemoteAddr unless the peer is one of the
// configured trusted proxies, in which case X-Forwarded-For is walked from the
// right (the closest hop) to the left to find the first untrusted address.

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
// RemoteAddr is used unless the peer is inside one of the trusted proxy CIDRs.
// For a trusted peer, X-Forwarded-For is walked right-to-left (closest hop
// first), skipping trusted proxy addresses, and the first untrusted address is
// returned. Malformed or unusable headers fall back to RemoteAddr. An
// untrusted peer ignores X-Forwarded-For entirely because it is
// attacker-controlled.
func clientIP(r *http.Request, trusted []*net.IPNet) string {
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		remoteHost = host
	} else if ip, ok := parseForwardedIP(r.RemoteAddr); ok {
		// Tolerate a bare host (no port), which is otherwise a valid peer.
		remoteHost = ip.String()
	} else {
		// Unusable RemoteAddr: there is nothing safe to fall back to.
		return r.RemoteAddr
	}

	peerIP := net.ParseIP(remoteHost)
	if peerIP == nil || !ipInNetworks(peerIP, trusted) {
		return remoteHost
	}

	forwarded := r.Header.Get("X-Forwarded-For")
	if forwarded == "" {
		return remoteHost
	}

	hops := strings.Split(forwarded, ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := parseForwardedIP(hops[i])
		if !ok {
			// A malformed hop makes the whole chain untrustworthy.
			return remoteHost
		}
		if ipInNetworks(hop, trusted) {
			continue
		}
		return hop.String()
	}

	return remoteHost
}

// ipInNetworks reports whether ip falls inside any of networks.
func ipInNetworks(ip net.IP, networks []*net.IPNet) bool {
	for _, network := range networks {
		if network != nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

// parseForwardedIP parses one X-Forwarded-For hop. It accepts bare addresses,
// bracketed IPv6 addresses and host:port forms.
func parseForwardedIP(raw string) (net.IP, bool) {
	hop := strings.TrimSpace(raw)
	if hop == "" {
		return nil, false
	}
	if host, _, err := net.SplitHostPort(hop); err == nil {
		hop = host
	}
	hop = strings.TrimPrefix(hop, "[")
	hop = strings.TrimSuffix(hop, "]")
	ip := net.ParseIP(hop)
	if ip == nil {
		return nil, false
	}
	return ip, true
}

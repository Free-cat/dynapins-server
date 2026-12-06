package cert

import (
	"container/list"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/Free-cat/dynapins-server/internal/metrics"
)

// CertRetriever is an interface for retrieving TLS certificates
// This allows for easy testing with fake implementations
type CertRetriever interface {
	GetCertificates(ctx context.Context, domain string) ([]*x509.Certificate, error)
}

// FetchFunc retrieves the certificate chain for a domain. The default
// implementation dials the domain over TLS; tests can substitute a fake to
// exercise caching and metrics without touching the network.
type FetchFunc func(ctx context.Context, domain string) ([]*x509.Certificate, error)

// cacheEntry holds cached certificates with expiry
type cacheEntry struct {
	domain    string
	certs     []*x509.Certificate
	expiresAt time.Time
}

// Retriever retrieves TLS certificates for domains
type Retriever struct {
	dialTimeout     time.Duration
	cacheTTL        time.Duration
	maxCacheEntries int
	allowPrivateIPs bool

	// cache is an LRU cache: lru front is the most recently used entry.
	cache map[string]*list.Element
	lru   *list.List

	// now is replaceable in tests to exercise expiry without sleeping.
	now func() time.Time

	// fetch retrieves the chain on a cache miss. It defaults to
	// fetchCertificates; NewRetrieverWithFetcher replaces it in tests.
	fetch FetchFunc

	// group collapses concurrent cache misses for the same domain into a
	// single outbound fetch.
	group singleflight.Group

	mu sync.RWMutex
}

// NewRetriever creates a new certificate retriever.
//
// maxCacheEntries bounds the number of cached domains; values <= 0 disable
// caching (a configured value always wins over the default cap here, so pass
// the resolved config value). allowPrivateIPs disables the private/loopback
// IP rejection and is intended only for development (ALLOW_PRIVATE_IPS).
func NewRetriever(dialTimeout time.Duration, cacheTTL time.Duration, maxCacheEntries int, allowPrivateIPs bool) *Retriever {
	return NewRetrieverWithFetcher(dialTimeout, cacheTTL, maxCacheEntries, allowPrivateIPs, nil)
}

// NewRetrieverWithFetcher is NewRetriever with a pluggable certificate fetch
// implementation. A nil fetch selects the default TLS dialer. It exists so
// tests can exercise the cache and metrics without network access.
func NewRetrieverWithFetcher(dialTimeout time.Duration, cacheTTL time.Duration, maxCacheEntries int, allowPrivateIPs bool, fetch FetchFunc) *Retriever {
	r := &Retriever{
		dialTimeout:     dialTimeout,
		cacheTTL:        cacheTTL,
		maxCacheEntries: maxCacheEntries,
		allowPrivateIPs: allowPrivateIPs,
		cache:           make(map[string]*list.Element),
		lru:             list.New(),
		now:             time.Now,
	}
	if fetch != nil {
		r.fetch = fetch
	} else {
		r.fetch = r.fetchCertificates
	}
	return r
}

// GetCertificates retrieves the certificate chain for a domain.
// Uses the cache when TTL > 0 and the entry is still valid. Concurrent misses
// for the same domain are collapsed into one fetch. The context bounds DNS
// resolution, dialing and the TLS handshake and may cancel a request promptly.
func (r *Retriever) GetCertificates(ctx context.Context, domain string) ([]*x509.Certificate, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	// Check cache if TTL is enabled (> 0)
	if certs, ok := r.getCached(domain); ok {
		metrics.CertCacheHits.Inc()
		return certs, nil
	}

	// Cache miss or expired - retrieve certificates
	metrics.CertCacheMisses.Inc()

	// singleflight keyed by domain: two concurrent misses share one fetch.
	// DoChan lets a waiter return as soon as its own context is cancelled.
	result := r.group.DoChan(domain, func() (interface{}, error) {
		return r.fetchAndCache(ctx, domain)
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return nil, res.Err
		}
		certs, _ := res.Val.([]*x509.Certificate)
		return certs, nil
	}
}

// fetchAndCache performs one network fetch and stores the result. It re-checks
// the cache in case a concurrent flight completed before this one started.
func (r *Retriever) fetchAndCache(ctx context.Context, domain string) ([]*x509.Certificate, error) {
	if certs, ok := r.getCached(domain); ok {
		return certs, nil
	}

	certs, err := r.fetch(ctx, domain)
	if err != nil {
		metrics.CertFetchErrors.Inc()
		return nil, err
	}

	if len(certs) > 0 {
		metrics.CertExpiryDays.Observe(time.Until(certs[0].NotAfter).Hours() / 24)
	}

	r.storeCached(domain, certs)

	return certs, nil
}

// cacheEnabled reports whether caching is configured.
func (r *Retriever) cacheEnabled() bool {
	return r.cacheTTL > 0 && r.maxCacheEntries > 0
}

// getCached returns the cached certificates for domain when present and not
// expired. Expired entries encountered on access are removed.
func (r *Retriever) getCached(domain string) ([]*x509.Certificate, bool) {
	if !r.cacheEnabled() {
		return nil, false
	}

	now := r.now()

	r.mu.Lock()
	defer r.mu.Unlock()

	r.purgeExpiredLocked(now)

	el, ok := r.cache[domain]
	if !ok {
		return nil, false
	}

	entry := el.Value.(*cacheEntry)
	r.lru.MoveToFront(el)

	return entry.certs, true
}

// storeCached caches the certificates for domain, purging expired entries and
// evicting the least recently used entries when the cap is exceeded. An entry
// never outlives the leaf certificate: its expiry is the earlier of
// now+cacheTTL and leaf.NotAfter minus one minute. If that instant is already
// in the past nothing is stored.
func (r *Retriever) storeCached(domain string, certs []*x509.Certificate) {
	if !r.cacheEnabled() {
		return
	}
	if len(certs) == 0 || certs[0] == nil {
		return
	}

	now := r.now()

	expiresAt := now.Add(r.cacheTTL)
	if leafExpiry := certs[0].NotAfter.Add(-time.Minute); leafExpiry.Before(expiresAt) {
		expiresAt = leafExpiry
	}
	if !now.Before(expiresAt) {
		// The certificate is too close to expiry (or already expired); a cache
		// entry would be stale on arrival.
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.purgeExpiredLocked(now)

	if el, ok := r.cache[domain]; ok {
		entry := el.Value.(*cacheEntry)
		entry.certs = certs
		entry.expiresAt = expiresAt
		r.lru.MoveToFront(el)
		return
	}

	el := r.lru.PushFront(&cacheEntry{
		domain:    domain,
		certs:     certs,
		expiresAt: expiresAt,
	})
	r.cache[domain] = el

	for r.lru.Len() > r.maxCacheEntries {
		r.evictOldestLocked()
	}
}

// purgeExpiredLocked removes every expired entry. Callers must hold r.mu.
func (r *Retriever) purgeExpiredLocked(now time.Time) {
	for domain, el := range r.cache {
		entry := el.Value.(*cacheEntry)
		if !now.Before(entry.expiresAt) {
			r.removeElementLocked(el)
			delete(r.cache, domain)
		}
	}
}

// evictOldestLocked evicts the least recently used entry. Callers must hold r.mu.
func (r *Retriever) evictOldestLocked() {
	el := r.lru.Back()
	if el == nil {
		return
	}
	entry := el.Value.(*cacheEntry)
	r.removeElementLocked(el)
	delete(r.cache, entry.domain)
}

// removeElementLocked removes an element from the LRU list. Callers must hold r.mu.
func (r *Retriever) removeElementLocked(el *list.Element) {
	r.lru.Remove(el)
}

// fetchCertificates retrieves certificates from the domain via TLS connection.
//
// The host is resolved exactly once, every resolved IP is validated against the
// disallowed-address list, and the connection is dialed to the validated IP
// while ServerName stays the domain. This prevents DNS-rebinding TOCTOU: the
// certificate is still verified against the original hostname, but no second
// DNS lookup happens between validation and connect.
func (r *Retriever) fetchCertificates(ctx context.Context, domain string) ([]*x509.Certificate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.dialTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, r.dialTimeout)
		defer cancel()
	}

	// Resolve once; the address we validate is the exact address we dial.
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, domain)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve %s: %w", domain, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no addresses found for domain: %s", domain)
	}

	if !r.allowPrivateIPs {
		for _, ipAddr := range ips {
			if isDisallowedIP(ipAddr.IP) {
				return nil, fmt.Errorf("refusing to connect to %s: resolved to disallowed address %s", domain, ipAddr.IP)
			}
		}
	}

	targetIP := ips[0].IP

	dialer := &net.Dialer{
		Timeout: r.dialTimeout,
	}

	raw, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(targetIP.String(), "443"))
	if err != nil {
		return nil, fmt.Errorf("failed to connect to %s: %w", domain, err)
	}

	tlsConn := tls.Client(raw, &tls.Config{
		ServerName:         domain, // hostname verification stays on the domain, not the IP
		InsecureSkipVerify: false,  // We want to verify the cert chain
		MinVersion:         tls.VersionTLS12,
	})

	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = raw.Close() // #nosec G104 -- connection is being discarded; close errors are not actionable here
		return nil, fmt.Errorf("failed to connect to %s: %w", domain, err)
	}
	defer tlsConn.Close()

	// Get the peer certificates
	certs := tlsConn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil, fmt.Errorf("no certificates found for domain: %s", domain)
	}

	return certs, nil
}

// isDisallowedIP reports whether ip must not be dialed for certificate
// retrieval: private (RFC 1918 / ULA), carrier-grade NAT, loopback,
// link-local, multicast, unspecified or NAT64-embedded addresses.
func isDisallowedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}

	if ip.IsPrivate() ||
		ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() {
		return true
	}

	if ip4 := ip.To4(); ip4 != nil {
		return cgnatNetwork.Contains(ip4)
	}

	return nat64Network.Contains(ip.To16())
}

var (
	// cgnatNetwork is 100.64.0.0/10 (RFC 6598 carrier-grade NAT).
	cgnatNetwork = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
	// nat64Network is 64:ff9b::/96 (RFC 6052 NAT64 well-known prefix).
	nat64Network = &net.IPNet{IP: net.ParseIP("64:ff9b::"), Mask: net.CIDRMask(96, 128)}
)

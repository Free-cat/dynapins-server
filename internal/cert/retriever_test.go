package cert

import (
	"crypto/x509"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func cacheEntryCount(r *Retriever) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.cache)
}

func TestCacheBoundedByMaxEntries(t *testing.T) {
	const maxEntries = 3

	r := NewRetriever(time.Second, time.Minute, maxEntries, false)
	r.now = func() time.Time { return time.Unix(1_700_000_000, 0) }

	certs := []*x509.Certificate{{}}

	// Push well past the cap.
	for i := 0; i < 10; i++ {
		domain := fmt.Sprintf("d%d.example.com", i)
		r.storeCached(domain, certs)

		if got := cacheEntryCount(r); got > maxEntries {
			t.Fatalf("cache grew past cap after %d inserts: got %d, cap %d", i+1, got, maxEntries)
		}
	}

	if got := cacheEntryCount(r); got != maxEntries {
		t.Fatalf("expected cache size %d, got %d", maxEntries, got)
	}

	// The most recent entries survive; the oldest were evicted.
	for i := 7; i < 10; i++ {
		if _, ok := r.getCached(fmt.Sprintf("d%d.example.com", i)); !ok {
			t.Errorf("expected d%d.example.com to remain cached", i)
		}
	}
	if _, ok := r.getCached("d6.example.com"); ok {
		t.Error("expected d6.example.com to be evicted")
	}
}

func TestCacheEvictsLeastRecentlyUsed(t *testing.T) {
	r := NewRetriever(time.Second, time.Hour, 3, false)
	certs := []*x509.Certificate{{}}

	r.storeCached("a.example.com", certs)
	r.storeCached("b.example.com", certs)
	r.storeCached("c.example.com", certs)

	// Touch "a" so "b" becomes the least recently used entry.
	if _, ok := r.getCached("a.example.com"); !ok {
		t.Fatal("expected a.example.com to be cached")
	}

	r.storeCached("d.example.com", certs)

	if _, ok := r.getCached("a.example.com"); !ok {
		t.Error("expected recently used a.example.com to survive eviction")
	}
	if _, ok := r.getCached("b.example.com"); ok {
		t.Error("expected least recently used b.example.com to be evicted")
	}
	if got := cacheEntryCount(r); got != 3 {
		t.Errorf("expected cache size 3, got %d", got)
	}
}

func TestCacheDropsExpiredEntries(t *testing.T) {
	r := NewRetriever(time.Second, time.Minute, 10, false)

	now := time.Unix(1_700_000_000, 0)
	r.now = func() time.Time { return now }

	certs := []*x509.Certificate{{}}
	r.storeCached("a.example.com", certs)
	r.storeCached("b.example.com", certs)

	if got := cacheEntryCount(r); got != 2 {
		t.Fatalf("expected 2 cached entries, got %d", got)
	}

	// Advance past the TTL: entries expire at now+1m, so equality is expired.
	now = now.Add(time.Minute)

	if _, ok := r.getCached("a.example.com"); ok {
		t.Error("expected expired entry a.example.com to be dropped")
	}
	if got := cacheEntryCount(r); got != 0 {
		t.Errorf("expected expired entries to be purged, got size %d", got)
	}
	if _, ok := r.getCached("b.example.com"); ok {
		t.Error("expected expired entry b.example.com to be dropped")
	}
}

func TestCacheDisabledWhenCapIsNonPositive(t *testing.T) {
	r := NewRetriever(time.Second, time.Minute, 0, false)
	r.storeCached("a.example.com", []*x509.Certificate{{}})

	if got := cacheEntryCount(r); got != 0 {
		t.Errorf("expected cache to stay empty when disabled, got %d entries", got)
	}
	if _, ok := r.getCached("a.example.com"); ok {
		t.Error("expected no cache hit when caching is disabled")
	}
}

func TestCacheConcurrentAccess(t *testing.T) {
	r := NewRetriever(time.Second, time.Minute, 32, false)
	certs := []*x509.Certificate{{}}

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			domain := fmt.Sprintf("d%d.example.com", i%50)
			r.storeCached(domain, certs)
			r.getCached(domain)
		}(i)
	}
	wg.Wait()

	if got := cacheEntryCount(r); got > 32 {
		t.Errorf("cache grew past cap under concurrency: got %d", got)
	}
}

func TestIsDisallowedIP(t *testing.T) {
	tests := []struct {
		name       string
		ip         net.IP
		disallowed bool
	}{
		{name: "public ipv4", ip: net.ParseIP("8.8.8.8"), disallowed: false},
		{name: "public ipv6", ip: net.ParseIP("2001:4860:4860::8888"), disallowed: false},
		{name: "private 10.x", ip: net.ParseIP("10.0.0.1"), disallowed: true},
		{name: "private 172.16.x", ip: net.ParseIP("172.16.5.4"), disallowed: true},
		{name: "private 192.168.x", ip: net.ParseIP("192.168.1.1"), disallowed: true},
		{name: "loopback ipv4", ip: net.ParseIP("127.0.0.1"), disallowed: true},
		{name: "link-local ipv4", ip: net.ParseIP("169.254.169.254"), disallowed: true},
		{name: "loopback ipv6", ip: net.ParseIP("::1"), disallowed: true},
		{name: "unique local fc00", ip: net.ParseIP("fc00::1"), disallowed: true},
		{name: "unique local fd00", ip: net.ParseIP("fd12:3456:789a::1"), disallowed: true},
		{name: "link-local ipv6", ip: net.ParseIP("fe80::1"), disallowed: true},
		{name: "multicast ipv4", ip: net.ParseIP("224.0.0.0"), disallowed: true},
		{name: "multicast ipv6", ip: net.ParseIP("ff02::1"), disallowed: true},
		{name: "unspecified ipv4", ip: net.ParseIP("0.0.0.0"), disallowed: true},
		{name: "unspecified ipv6", ip: net.ParseIP("::"), disallowed: true},
		{name: "ipv4-mapped private", ip: net.ParseIP("::ffff:10.0.0.1"), disallowed: true},
		{name: "nil ip", ip: nil, disallowed: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isDisallowedIP(tt.ip); got != tt.disallowed {
				t.Errorf("isDisallowedIP(%v) = %v, want %v", tt.ip, got, tt.disallowed)
			}
		})
	}
}

func TestFetchCertificatesRejectsPrivateAddress(t *testing.T) {
	// IP-literal domains resolve locally, so this never touches the network
	// when the guard rejects them.
	tests := []struct {
		name   string
		domain string
	}{
		{name: "loopback", domain: "127.0.0.1"},
		{name: "link-local", domain: "169.254.169.254"},
		{name: "unspecified", domain: "0.0.0.0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRetriever(100*time.Millisecond, 0, 10, false)

			_, err := r.fetchCertificates(tt.domain)
			if err == nil {
				t.Fatalf("expected fetchCertificates to reject %s", tt.domain)
			}
			if !strings.Contains(err.Error(), "disallowed address") {
				t.Fatalf("expected disallowed-address error, got: %v", err)
			}
		})
	}
}

package cert

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testCertificates returns a chain whose leaf stays valid long enough for the
// cache tests below.
func testCertificates(now time.Time) []*x509.Certificate {
	return []*x509.Certificate{{NotAfter: now.Add(time.Hour)}}
}

func cacheEntryCount(r *Retriever) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.cache)
}

func TestCacheBoundedByMaxEntries(t *testing.T) {
	const maxEntries = 3

	r := NewRetriever(time.Second, time.Minute, maxEntries, false)
	r.now = func() time.Time { return time.Unix(1_700_000_000, 0) }

	certs := testCertificates(r.now())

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
	certs := testCertificates(time.Now())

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

	certs := testCertificates(now)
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
	r.storeCached("a.example.com", testCertificates(time.Now()))

	if got := cacheEntryCount(r); got != 0 {
		t.Errorf("expected cache to stay empty when disabled, got %d entries", got)
	}
	if _, ok := r.getCached("a.example.com"); ok {
		t.Error("expected no cache hit when caching is disabled")
	}
}

func TestCacheConcurrentAccess(t *testing.T) {
	r := NewRetriever(time.Second, time.Minute, 32, false)
	certs := testCertificates(time.Now())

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
		{name: "cgnat lower bound", ip: net.ParseIP("100.64.0.0"), disallowed: true},
		{name: "cgnat interior", ip: net.ParseIP("100.100.50.25"), disallowed: true},
		{name: "cgnat upper bound", ip: net.ParseIP("100.127.255.255"), disallowed: true},
		{name: "just above cgnat", ip: net.ParseIP("100.128.0.1"), disallowed: false},
		{name: "nat64 well-known prefix", ip: net.ParseIP("64:ff9b::1"), disallowed: true},
		{name: "nat64 prefix end", ip: net.ParseIP("64:ff9b::ffff:ffff"), disallowed: true},
		{name: "outside nat64 prefix", ip: net.ParseIP("64:ff9b:1::1"), disallowed: false},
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
		{name: "cgnat", domain: "100.64.0.1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewRetriever(100*time.Millisecond, 0, 10, false)

			_, err := r.fetchCertificates(context.Background(), tt.domain)
			if err == nil {
				t.Fatalf("expected fetchCertificates to reject %s", tt.domain)
			}
			if !strings.Contains(err.Error(), "disallowed address") {
				t.Fatalf("expected disallowed-address error, got: %v", err)
			}
		})
	}
}

func TestCacheEntryDoesNotOutliveLeaf(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := NewRetriever(time.Second, 5*time.Minute, 10, false)
	r.now = func() time.Time { return now }

	certs := []*x509.Certificate{{NotAfter: now.Add(3 * time.Minute)}}
	r.storeCached("a.example.com", certs)

	el, ok := r.cache["a.example.com"]
	if !ok {
		t.Fatal("expected entry to be cached")
	}
	entry := el.Value.(*cacheEntry)
	want := now.Add(2 * time.Minute) // NotAfter minus one minute beats the 5m TTL
	if !entry.expiresAt.Equal(want) {
		t.Errorf("expiresAt = %v, want %v", entry.expiresAt, want)
	}
	if entry.expiresAt.After(certs[0].NotAfter) {
		t.Errorf("expiresAt %v outlives leaf NotAfter %v", entry.expiresAt, certs[0].NotAfter)
	}
}

func TestCacheSkipsLeafTooCloseToExpiry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := NewRetriever(time.Second, 5*time.Minute, 10, false)
	r.now = func() time.Time { return now }

	// NotAfter minus the one minute margin is already in the past.
	certs := []*x509.Certificate{{NotAfter: now.Add(30 * time.Second)}}
	r.storeCached("a.example.com", certs)

	if got := cacheEntryCount(r); got != 0 {
		t.Errorf("expected no cache entry for an almost-expired leaf, got %d", got)
	}
}

func TestGetCertificatesSingleFlight(t *testing.T) {
	var calls int32
	started := make(chan struct{})
	release := make(chan struct{})
	certs := testCertificates(time.Now())

	r := NewRetrieverWithFetcher(time.Second, 0, 10, false,
		func(ctx context.Context, _ string) ([]*x509.Certificate, error) {
			if atomic.AddInt32(&calls, 1) == 1 {
				close(started)
			}
			select {
			case <-release:
				return certs, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})

	gate := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			_, err := r.GetCertificates(context.Background(), "example.com")
			errs <- err
		}()
	}
	close(gate)
	<-started

	// Give the second caller time to join the in-flight request.
	time.Sleep(100 * time.Millisecond)
	close(release)

	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("GetCertificates returned error: %v", err)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("expected 1 fetch for concurrent misses, got %d", got)
	}
}

func TestGetCertificatesCancelledContext(t *testing.T) {
	started := make(chan struct{})
	r := NewRetrieverWithFetcher(time.Second, 0, 10, false,
		func(ctx context.Context, _ string) ([]*x509.Certificate, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := r.GetCertificates(ctx, "example.com")
		done <- err
	}()

	<-started
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("GetCertificates did not return promptly after cancellation")
	}
}

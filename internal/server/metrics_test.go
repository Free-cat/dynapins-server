package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/Free-cat/dynapins-server/internal/cert"
	"github.com/Free-cat/dynapins-server/internal/config"
	"github.com/Free-cat/dynapins-server/internal/metrics"
	"github.com/Free-cat/dynapins-server/internal/models"
)

// newRateLimitedTestServer builds a server with rate limiting enabled and a
// fake retriever primed with a certificate for example.com.
func newRateLimitedTestServer(t *testing.T, rps float64, burst int) (*Server, *cert.FakeRetriever) {
	t.Helper()

	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}

	cfg := &config.Config{
		Port:              8080,
		AllowedDomains:    []string{"example.com"},
		SignatureLifetime: 1 * time.Hour,
		FallbackLifetime:  48 * time.Hour,
		PrivateKey:        privateKey,
		PublicKey:         &privateKey.PublicKey,
		CertDialTimeout:   10 * time.Second,
		RateLimitRPS:      rps,
		RateLimitBurst:    burst,
		LogLevel:          "error",
	}

	retriever := cert.NewFakeRetriever()
	certificate, err := cert.GenerateTestCertificate("example.com")
	if err != nil {
		t.Fatalf("Failed to generate test certificate: %v", err)
	}
	retriever.SetCertificates("example.com", []*x509.Certificate{certificate})

	return NewWithRetriever(cfg, retriever), retriever
}

func TestRateLimit_RejectsOverBurst(t *testing.T) {
	srv, _ := newRateLimitedTestServer(t, 1, 2)

	rateLimitedBefore := testutil.ToFloat64(metrics.PinsRateLimited)

	var last *httptest.ResponseRecorder
	for i := 0; i < 3; i++ {
		last = httptest.NewRecorder()
		srv.ServeHTTP(last, httptest.NewRequest(http.MethodGet, "/v1/pins?domain=example.com", nil))

		if i < 2 && last.Code != http.StatusOK {
			t.Fatalf("request %d: expected %d within burst, got %d", i+1, http.StatusOK, last.Code)
		}
	}

	if last.Code != http.StatusTooManyRequests {
		t.Fatalf("expected over-burst request to get %d, got %d", http.StatusTooManyRequests, last.Code)
	}
	if got := last.Header().Get("Retry-After"); got == "" {
		t.Error("expected a Retry-After header on a rate-limited response")
	}

	var errorResp models.Error
	if err := json.NewDecoder(last.Body).Decode(&errorResp); err != nil {
		t.Fatalf("Failed to decode error response: %v", err)
	}
	if errorResp.Code != http.StatusTooManyRequests {
		t.Errorf("Expected error code %d, got %d", http.StatusTooManyRequests, errorResp.Code)
	}

	if delta := testutil.ToFloat64(metrics.PinsRateLimited) - rateLimitedBefore; delta != 1 {
		t.Errorf("expected dynapins_pins_rate_limited_total to increase by 1, got %v", delta)
	}
}

func TestRateLimit_DisabledWhenRPSZero(t *testing.T) {
	srv, _ := newRateLimitedTestServer(t, 0, 1)

	for i := 0; i < 10; i++ {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/pins?domain=example.com", nil))

		if w.Code != http.StatusOK {
			t.Fatalf("request %d: expected limiting disabled to allow %d, got %d", i+1, http.StatusOK, w.Code)
		}
	}
}

func TestMetricsEndpoint_ExposesPinsRequests(t *testing.T) {
	srv, _ := createTestServer(t)

	// Produce a sample: a missing domain is a 400.
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/pins", nil))

	w = httptest.NewRecorder()
	srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))

	if w.Code != http.StatusOK {
		t.Fatalf("expected /metrics to return %d, got %d", http.StatusOK, w.Code)
	}

	body := w.Body.String()
	if !strings.Contains(body, "dynapins_pins_requests_total") {
		t.Error("/metrics output is missing dynapins_pins_requests_total")
	}
	if !strings.Contains(body, `status="400"`) {
		t.Error("/metrics output is missing the status=\"400\" label")
	}
	if !strings.Contains(body, "dynapins_pins_request_duration_seconds") {
		t.Error("/metrics output is missing dynapins_pins_request_duration_seconds")
	}
}

func TestCertCacheMetrics_AcrossTwoRequests(t *testing.T) {
	certificate, err := cert.GenerateTestCertificate("example.com")
	if err != nil {
		t.Fatalf("Failed to generate test certificate: %v", err)
	}

	fetchCalls := 0
	retriever := cert.NewRetrieverWithFetcher(
		time.Second,
		time.Minute,
		16,
		true,
		func(_ context.Context, _ string) ([]*x509.Certificate, error) {
			fetchCalls++
			return []*x509.Certificate{certificate}, nil
		},
	)

	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}
	cfg := &config.Config{
		AllowedDomains:    []string{"example.com"},
		SignatureLifetime: time.Hour,
		PrivateKey:        privateKey,
		PublicKey:         &privateKey.PublicKey,
		LogLevel:          "error",
	}
	srv := NewWithRetriever(cfg, retriever)

	hitsBefore := testutil.ToFloat64(metrics.CertCacheHits)
	missesBefore := testutil.ToFloat64(metrics.CertCacheMisses)

	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/pins?domain=example.com", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: expected %d, got %d", i+1, http.StatusOK, w.Code)
		}
	}

	if fetchCalls != 1 {
		t.Errorf("expected exactly 1 network fetch across two requests, got %d", fetchCalls)
	}
	if delta := testutil.ToFloat64(metrics.CertCacheMisses) - missesBefore; delta != 1 {
		t.Errorf("expected dynapins_cert_cache_misses_total to increase by 1, got %v", delta)
	}
	if delta := testutil.ToFloat64(metrics.CertCacheHits) - hitsBefore; delta != 1 {
		t.Errorf("expected dynapins_cert_cache_hits_total to increase by 1, got %v", delta)
	}
}

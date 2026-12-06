package server

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/Free-cat/dynapins-server/internal/crypto"
	"github.com/Free-cat/dynapins-server/internal/logger"
	"github.com/Free-cat/dynapins-server/internal/metrics"
	"github.com/Free-cat/dynapins-server/internal/models"
)

// signingKey is one entry of the public signing-key set.
type signingKey struct {
	KID  string `json:"kid"`
	Alg  string `json:"alg"`
	SPKI string `json:"spki"`
}

// signingKeysResponse is the payload of GET /.well-known/dsp-signing-keys.
type signingKeysResponse struct {
	Keys []signingKey `json:"keys"`
}

// handleGetPins handles GET /v1/pins?domain=example.com
func (s *Server) handleGetPins(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	rec := newStatusRecorder(w)
	defer func() {
		metrics.PinsRequestsTotal.WithLabelValues(strconv.Itoa(rec.status)).Inc()
		metrics.PinsRequestDuration.Observe(time.Since(start).Seconds())
	}()

	// Rate limit before doing any work. Only /v1/pins is limited; health,
	// readiness and metrics must stay reachable during a flood.
	if s.rateLimiter != nil {
		if allowed, retryAfter := s.rateLimiter.allow(clientIP(r, s.trustedProxies)); !allowed {
			metrics.PinsRateLimited.Inc()
			rec.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
			writeError(rec, "Rate limit exceeded", http.StatusTooManyRequests)
			logger.Warn("Request rate limited",
				"method", r.Method,
				"path", r.URL.Path,
				"remote_addr", r.RemoteAddr)
			return
		}
	}

	// Only allow GET requests
	if r.Method != http.MethodGet {
		writeError(rec, "Method not allowed", http.StatusMethodNotAllowed)
		logger.Info("Request completed",
			"method", r.Method,
			"path", r.URL.Path,
			"status", http.StatusMethodNotAllowed,
			"duration_ms", time.Since(start).Milliseconds())
		return
	}

	// Get domain from query parameter
	domain := r.URL.Query().Get("domain")
	if domain == "" {
		writeError(rec, "Missing required query parameter: domain", http.StatusBadRequest)
		logger.Info("Request completed",
			"method", r.Method,
			"path", r.URL.Path,
			"status", http.StatusBadRequest,
			"error", "missing_domain",
			"duration_ms", time.Since(start).Milliseconds())
		return
	}

	// Validate domain format (basic validation for malformed domains)
	if len(domain) == 0 || len(domain) > 253 {
		writeError(rec, "Invalid domain parameter", http.StatusBadRequest)
		return
	}

	// include-backup-pins is deprecated and ignored: leaf + intermediate are always returned.
	// ?fallback=1 signs with the long-lived FALLBACK_LIFETIME for baking into the app.
	fallbackParam := r.URL.Query().Get("fallback")
	isFallback := fallbackParam == "1" || fallbackParam == "true"

	ttl := s.config.SignatureLifetime
	if isFallback {
		ttl = s.config.FallbackLifetime
	}

	logger.Info("Processing pins request", "domain", domain, "remote_addr", r.RemoteAddr)

	// Validate domain is in whitelist
	if !s.validator.IsAllowed(domain) {
		logger.Warn("Domain not in whitelist", "domain", domain)
		writeError(rec, "Domain not found in whitelist", http.StatusForbidden)
		logger.Info("Request completed",
			"method", r.Method,
			"path", r.URL.Path,
			"domain", domain,
			"status", http.StatusForbidden,
			"error", "domain_not_allowed",
			"duration_ms", time.Since(start).Milliseconds())
		return
	}

	// Retrieve certificates for the domain
	certs, err := s.retriever.GetCertificates(r.Context(), domain)
	if err != nil {
		logger.Error("Failed to retrieve certificates", "domain", domain, "error", err)
		writeError(rec, "Failed to retrieve certificate for domain", http.StatusUnprocessableEntity)
		logger.Info("Request completed",
			"method", r.Method,
			"path", r.URL.Path,
			"domain", domain,
			"status", http.StatusUnprocessableEntity,
			"error", "cert_retrieval_failed",
			"duration_ms", time.Since(start).Milliseconds())
		return
	}

	// Never sign a token with no certificate pins.
	if len(certs) == 0 {
		logger.Warn("Certificate chain is empty", "domain", domain)
		writeError(rec, "Failed to retrieve certificate for domain", http.StatusUnprocessableEntity)
		return
	}

	// Never sign a token that can outlive the leaf certificate.
	ttl, err = tokenTTL(ttl, certs)
	if err != nil {
		logger.Warn("Certificate cannot support a token lifetime", "domain", domain, "error", err)
		writeError(rec, "Failed to retrieve certificate for domain", http.StatusUnprocessableEntity)
		logger.Info("Request completed",
			"method", r.Method,
			"path", r.URL.Path,
			"domain", domain,
			"status", http.StatusUnprocessableEntity,
			"error", "cert_retrieval_failed",
			"duration_ms", time.Since(start).Milliseconds())
		return
	}

	// Always pin leaf + intermediate (when present). Root is never pinned.
	var certsForPinning []*x509.Certificate
	if len(certs) > 1 {
		certsForPinning = certs[:2]
	} else if len(certs) > 0 {
		certsForPinning = certs[:1]
	}

	// Generate SPKI hashes: base64(SHA256(SPKI))
	pins := crypto.GenerateSPKIHashes(certsForPinning)

	// Create JWS token
	jwsToken, err := crypto.CreateJWS(
		s.config.PrivateKey,
		s.keyID,
		domain,
		pins,
		ttl,
	)
	if err != nil {
		logger.Error("Failed to create JWS token", "domain", domain, "error", err)
		writeError(rec, "Failed to generate signed token", http.StatusInternalServerError)
		logger.Info("Request completed",
			"method", r.Method,
			"path", r.URL.Path,
			"domain", domain,
			"status", http.StatusInternalServerError,
			"error", "jws_creation_failed",
			"duration_ms", time.Since(start).Milliseconds())
		return
	}

	// Create JWS response
	response := map[string]string{
		"jws": jwsToken,
	}

	// Write response. max-age keeps caches slightly short of the token expiry
	// so a cached response is never served past the signature's validity.
	maxAge := ttl - minDuration(time.Minute, ttl/10)
	if maxAge < 0 {
		maxAge = 0
	}
	rec.Header().Set("Content-Type", "application/json")
	rec.Header().Set("Cache-Control", fmt.Sprintf("max-age=%d", int(maxAge.Seconds())))
	rec.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(rec).Encode(response); err != nil {
		logger.Error("Failed to encode response", "error", err)
	}

	logger.Info("Request completed",
		"method", r.Method,
		"path", r.URL.Path,
		"domain", domain,
		"status", http.StatusOK,
		"pin_count", len(pins),
		"fallback", isFallback,
		"duration_ms", time.Since(start).Milliseconds())
}

// certExpirySafetyMargin is subtracted from the leaf certificate's remaining
// validity so a signed token never outlives the certificate it pins.
const certExpirySafetyMargin = time.Minute

// tokenTTL caps the configured token lifetime by the leaf certificate's
// remaining validity minus a safety margin. An already-expired leaf, or one
// with too little validity left to cover the margin, returns an error.
//
// The margin is a full minute for normal certificates. For certificates that
// expire within two minutes it shrinks to half the remaining validity so short
// lived test/private leaves can still serve a token (with a shorter lifetime)
// instead of being rejected outright.
func tokenTTL(configured time.Duration, certs []*x509.Certificate) (time.Duration, error) {
	if configured <= 0 {
		return 0, fmt.Errorf("configured token lifetime must be positive, got %s", configured)
	}
	if len(certs) == 0 || certs[0] == nil {
		return configured, nil
	}

	leaf := certs[0]
	remaining := time.Until(leaf.NotAfter)
	if remaining <= 0 {
		return 0, fmt.Errorf("leaf certificate expired at %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}

	margin := certExpirySafetyMargin
	if remaining <= 2*margin {
		margin = remaining / 2
	}
	limit := remaining - margin
	if limit <= 0 {
		return 0, fmt.Errorf("leaf certificate expires in %s, too soon to issue a token", remaining.Round(time.Second))
	}
	if limit < configured {
		return limit, nil
	}
	return configured, nil
}

// minDuration returns the smaller of a and b.
func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// handleSigningKeys handles GET /.well-known/dsp-signing-keys.
// It publishes the active signing public key first, followed by any additional
// keys still trusted during a rotation. Public keys are public; no auth needed.
func (s *Server) handleSigningKeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if s.config.PublicKey == nil {
		writeError(w, "Signing keys not initialized", http.StatusServiceUnavailable)
		return
	}

	activeSPKI, err := x509.MarshalPKIXPublicKey(s.config.PublicKey)
	if err != nil {
		logger.Error("Failed to marshal active public key", "error", err)
		writeError(w, "Failed to encode signing keys", http.StatusInternalServerError)
		return
	}

	response := signingKeysResponse{
		Keys: make([]signingKey, 0, 1+len(s.config.AdditionalPublicKeys)),
	}
	response.Keys = append(response.Keys, signingKey{
		KID:  s.keyID,
		Alg:  "ES256",
		SPKI: base64.StdEncoding.EncodeToString(activeSPKI),
	})

	// Include additional trusted keys in a deterministic order.
	kids := make([]string, 0, len(s.config.AdditionalPublicKeys))
	for kid := range s.config.AdditionalPublicKeys {
		kids = append(kids, kid)
	}
	sort.Strings(kids)
	for _, kid := range kids {
		response.Keys = append(response.Keys, signingKey{
			KID:  kid,
			Alg:  "ES256",
			SPKI: s.config.AdditionalPublicKeys[kid],
		})
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(response); err != nil {
		logger.Error("Failed to encode signing keys response", "error", err)
	}
}

// handleHealth handles GET /health - basic liveness check
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]string{
		"status": "healthy",
	}); err != nil {
		logger.Error("Failed to encode health response", "error", err)
	}
}

// handleReadiness handles GET /readiness - readiness check with crypto validation
func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	// Verify crypto components are initialized
	if s.config.PrivateKey == nil || s.config.PublicKey == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		if err := json.NewEncoder(w).Encode(map[string]string{
			"status": "not ready",
			"reason": "crypto keys not initialized",
		}); err != nil {
			logger.Error("Failed to encode readiness error response", "error", err)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(map[string]interface{}{
		"status":          "ready",
		"allowed_domains": len(s.config.AllowedDomains),
		"key_id":          s.keyID,
	}); err != nil {
		logger.Error("Failed to encode readiness response", "error", err)
	}
}

// writeError writes an error response
func writeError(w http.ResponseWriter, message string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(models.Error{
		Error: message,
		Code:  code,
	}); err != nil {
		logger.Error("Failed to encode error response", "error", err)
	}
}

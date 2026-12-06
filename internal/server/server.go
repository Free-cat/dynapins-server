package server

import (
	"net"
	"net/http"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/Free-cat/dynapins-server/internal/cert"
	"github.com/Free-cat/dynapins-server/internal/config"
	"github.com/Free-cat/dynapins-server/internal/crypto"
	"github.com/Free-cat/dynapins-server/internal/domain"
)

// Server represents the HTTP server
type Server struct {
	config         *config.Config
	validator      *domain.Validator
	retriever      cert.CertRetriever
	keyID          string
	mux            *http.ServeMux
	rateLimiter    *ipRateLimiter
	trustedProxies []*net.IPNet
}

// New creates a new HTTP server
func New(cfg *config.Config) *Server {
	return NewWithRetriever(cfg, cert.NewRetriever(
		cfg.CertDialTimeout,
		cfg.CertCacheTTL,
		cfg.CertCacheMaxEntries,
		cfg.AllowPrivateIPs,
	))
}

// NewWithRetriever creates a new HTTP server with a custom certificate retriever
// This is useful for testing with fake retrievers
func NewWithRetriever(cfg *config.Config, retriever cert.CertRetriever) *Server {
	s := &Server{
		config:         cfg,
		validator:      domain.NewValidatorWithOptions(cfg.AllowedDomains, cfg.AllowIPLiterals),
		retriever:      retriever,
		keyID:          crypto.GenerateKeyID(cfg.PublicKey),
		mux:            http.NewServeMux(),
		rateLimiter:    newIPRateLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst),
		trustedProxies: cfg.TrustedProxyCIDRs,
	}

	// Register routes. /metrics is not rate limited: it is an operator
	// endpoint, scraped by Prometheus rather than by clients.
	s.mux.HandleFunc("/v1/pins", s.handleGetPins)
	s.mux.HandleFunc("/.well-known/dsp-signing-keys", s.handleSigningKeys)
	s.mux.HandleFunc("/health", s.handleHealth)
	s.mux.HandleFunc("/readiness", s.handleReadiness)
	s.mux.Handle("/metrics", promhttp.Handler())

	return s
}

// ServeHTTP implements http.Handler
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

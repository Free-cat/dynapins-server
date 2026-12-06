package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/Free-cat/dynapins-server/internal/config"
	"github.com/Free-cat/dynapins-server/internal/logger"
	"github.com/Free-cat/dynapins-server/internal/server"
)

// version is the build version, overridden at build time with
// -ldflags "-X main.version=<version>".
var version = "dev"

func main() {
	// Initialize logger with default level (will be reconfigured after loading config)
	logger.Init()
	logger.Info("Starting Dynapins server", "version", version)

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		logger.Error("Failed to load configuration", "error", err)
		os.Exit(1)
	}

	// Reinitialize logger with configured level
	logger.InitWithLevel(cfg.LogLevel)

	logger.Info("Configuration loaded successfully",
		"version", version,
		"port", cfg.Port,
		"allowed_domains_count", len(cfg.AllowedDomains),
		"signature_lifetime", cfg.SignatureLifetime.String(),
		"fallback_lifetime", cfg.FallbackLifetime.String(),
		"log_level", cfg.LogLevel,
		"read_timeout", cfg.ReadTimeout.String(),
		"write_timeout", cfg.WriteTimeout.String(),
		"read_header_timeout", cfg.ReadHeaderTimeout.String(),
		"max_header_bytes", cfg.MaxHeaderBytes,
		"cert_dial_timeout", cfg.CertDialTimeout.String(),
		"cert_cache_ttl", cfg.CertCacheTTL.String(),
		"cert_cache_max_entries", cfg.CertCacheMaxEntries,
		"rate_limit_rps", cfg.RateLimitRPS,
		"rate_limit_burst", cfg.RateLimitBurst,
		"allow_ip_literals", cfg.AllowIPLiterals,
		"allow_private_ips", cfg.AllowPrivateIPs,
		"trusted_proxy_cidrs_count", len(cfg.TrustedProxyCIDRs))

	// Create HTTP server
	srv := server.New(cfg)
	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           srv,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		MaxHeaderBytes:    cfg.MaxHeaderBytes,
	}

	// Start server in a goroutine
	go func() {
		logger.Info("Starting server", "address", httpServer.Addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("Server failed", "error", err)
			os.Exit(1)
		}
	}()

	// Wait for interrupt signal to gracefully shut down the server
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.Info("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := httpServer.Shutdown(ctx); err != nil {
		logger.Error("Server forced to shutdown", "error", err)
		os.Exit(1)
	}

	logger.Info("Server stopped")
}

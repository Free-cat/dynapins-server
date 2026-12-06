# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.3.1] - 2026-12-06

### Fixed
- Rate limiting now keys on the real client when the peer is in `TRUSTED_PROXY_CIDRS`
  (right-to-left `X-Forwarded-For`); untrusted peers still ignore the header.
- Signing keys must be ECDSA P-256; P-384/P-521 PEMs are rejected at startup instead of issuing
  tokens no client can verify.
- `ALLOW_IP_LITERALS` no longer disables the SSRF guard. `ALLOW_PRIVATE_IPS` is a separate,
  development-only switch; CGNAT and NAT64 ranges are blocked.
- Token and certificate-cache lifetimes are capped by the leaf's remaining validity, and
  `Cache-Control: max-age` is slightly shorter than the token TTL.
- Certificate retrieval is context-aware and coalesces concurrent misses with singleflight.
- Empty certificate chains are rejected instead of being signed into an empty pinset.

### Added
- `TRUSTED_PROXY_CIDRS`, `ALLOW_PRIVATE_IPS`, version logging via `-ldflags`, and a tag/VERSION
  check in the release workflow.

## [0.3.0] - 2026-12-06

### Added
- `GET /metrics` with Prometheus counters/histograms: request status, latency, certificate cache
  hit/miss, fetch errors and rate-limited requests. Domain names are deliberately not labels.
- Per-client-IP token-bucket rate limiting on `/v1/pins` (`RATE_LIMIT_RPS`, default `20`;
  `RATE_LIMIT_BURST`, default `40`; `<= 0` disables). Over-limit requests get `429` and
  `Retry-After`; the limiter map is bounded and evicts idle clients.
- `PRIVATE_KEY_FILE` as an alternative to `PRIVATE_KEY_PEM`, for Docker secrets, Kubernetes
  Secret mounts and secret managers.
- `dynapins_cert_expiry_days` histogram and ready-to-load Prometheus alert rules in
  `deploy/prometheus/dynapins-alerts.yml` (down, 5xx rate, fetch errors, rate limiting, p99
  latency, cache hit rate, near-expiry certificates).
- Tag-driven release workflow that publishes a multi-arch image to GHCR and creates a GitHub
  release.
- `CERT_CACHE_MAX_ENTRIES` (default `1024`): the certificate cache is now bounded (LRU) and purges expired entries.

### Changed
- Go module path is now `github.com/Free-cat/dynapins-server` (was `pinning-server`).

### Security
- SSRF guard for certificate retrieval: domains resolving to private, loopback, link-local, multicast or unspecified addresses are rejected, and the server dials the validated IP directly (no second DNS lookup).

## [0.2.1] - 2025-10-18

### Fixed
- Set TLS MinVersion to 1.2 for certificate retrieval (G402 security fix)
- Add proper error handling for JSON encoding in HTTP handlers (G104)
- Fix golangci-lint compatibility with Go 1.25
- Simplify CI security scanning to work on all GitHub plans

### Security
- Enhanced TLS security by enforcing minimum TLS 1.2 for external connections
- Improved error handling throughout HTTP handlers

## [0.2.0] - 2025-10-17

### Added
- Comprehensive performance testing suite with benchmarks, load tests, and stress tests
- Docker multi-platform support (linux/amd64, linux/arm64)
- Backup pins support via `include-backup-pins` query parameter
- Certificate caching with configurable TTL (`CERT_CACHE_TTL`)
- Health check endpoints (`/health` and `/readiness`)
- Structured JSON logging with configurable log levels
- Performance documentation and testing scripts
- Contributing guidelines and community standards

### Changed
- Improved documentation with detailed configuration examples
- Enhanced error messages for better debugging
- Optimized certificate retrieval with caching layer
- Updated README with production deployment examples

### Fixed
- Thread-safe certificate caching implementation
- Proper graceful shutdown handling
- Timeout configurations for all network operations

### Security
- Added IP literal blocking by default (`ALLOW_IP_LITERALS=false`)
- Implemented read header timeout protection against Slowloris attacks
- Enhanced domain validation with wildcard support
- Non-root Docker container execution (user 65532)

## [0.0.1] - 2025-01-17

### Added
- Initial release of Dynapins Server
- Core SSL pinning API with JWS (ES256) signature support
- Domain whitelist validation with wildcard patterns
- ECDSA P-256 cryptographic signing
- TLS certificate retrieval and SPKI hash generation
- Configurable timeouts and security settings
- Docker containerization with Alpine Linux base
- Comprehensive README documentation
- MIT License

### Technical Details
- Go 1.25+ compatibility
- Minimal dependencies (only lestrrat-go/jwx for JWS)
- Stateless architecture with no database requirements
- Environment variable-based configuration

[Unreleased]: https://github.com/Free-cat/dynapins-server/compare/v0.3.1...HEAD
[0.3.1]: https://github.com/Free-cat/dynapins-server/compare/v0.3.0...v0.3.1
[0.2.1]: https://github.com/Free-cat/dynapins-server/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/Free-cat/dynapins-server/compare/v0.0.1...v0.2.0
[0.0.1]: https://github.com/Free-cat/dynapins-server/releases/tag/v0.0.1


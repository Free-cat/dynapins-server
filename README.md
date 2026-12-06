# Dynapins Server

[![CI](https://github.com/Free-cat/dynapins-server/actions/workflows/ci.yml/badge.svg)](https://github.com/Free-cat/dynapins-server/actions/workflows/ci.yml)
[![GHCR](https://img.shields.io/badge/ghcr.io-dynapins--server-blue)](https://github.com/Free-cat/dynapins-server/pkgs/container/dynapins-server)
[![Go Report Card](https://goreportcard.com/badge/github.com/Free-cat/dynapins-server)](https://goreportcard.com/report/github.com/Free-cat/dynapins-server)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

A Go-based HTTP server that provides signed TLS certificate pins for dynamic SSL pinning. This server retrieves TLS certificates for whitelisted domains, generates SHA-256 hashes of their Subject Public Key Info (SPKI), and returns them in a JWS (JSON Web Signature) signed response.

## Features

- **Dynamic SSL Pinning**: Get certificate pins for domains without hardcoding them
- **Signature-Verified Trust**: All responses are signed with ECDSA P-256 (ES256) for verification
- **Certificate Caching**: Optional TTL-based caching to reduce TLS handshakes and improve performance
- **Domain Whitelist**: Only serves pins for explicitly allowed domains (supports wildcards)
- **Stateless**: No database required, fully stateless operation
- **High Performance**: Built in Go with minimal dependencies
- **Security Hardened**: Runs as non-root user, validates domains, configurable timeouts

## Prerequisites

- **Go 1.26+** (for local development)
- **Docker** (for containerized deployment)

## Configuration

The server is configured entirely via environment variables for maximum flexibility:

### Configuration Reference

| Variable | Description | Required | Default | Example |
|----------|-------------|----------|---------|---------|
| **Server Settings** |
| `PORT` | The port the server listens on | No | `8080` | `8080`, `3000` |
| `READ_TIMEOUT` | Maximum duration for reading the entire request | No | `10s` | `10s`, `30s`, `1m` |
| `WRITE_TIMEOUT` | Maximum duration before timing out writes of the response | No | `10s` | `10s`, `30s` |
| `READ_HEADER_TIMEOUT` | Maximum duration for reading request headers (Slowloris protection) | No | `5s` | `5s`, `10s` |
| `IDLE_TIMEOUT` | Maximum time to wait for the next request when keep-alives are enabled | No | `60s` | `60s`, `2m` |
| `SHUTDOWN_TIMEOUT` | Maximum time to wait for graceful server shutdown | No | `10s` | `10s`, `30s` |
| `MAX_HEADER_BYTES` | Maximum size of request headers in bytes | No | `1048576` (1MB) | `1048576`, `524288` |
| **Domain & Security** |
| `ALLOWED_DOMAINS` | Comma-separated list of domains and wildcards to allow | **Yes** | - | `"example.com,*.example.com,api.anotherexample.com"` |
| `SIGNATURE_LIFETIME` | The validity period of the generated JWS signature (capped by the leaf certificate's remaining validity) | No | `1h` | `1h`, `30m`, `2h30m` |
| `FALLBACK_LIFETIME` | Signature lifetime used when `?fallback=1` is requested (capped by the leaf certificate's remaining validity) | No | `720h` | `720h`, `2160h` |
| `PRIVATE_KEY_PEM` | The PEM-encoded ECDSA P-256 private key for signing | One of PEM/FILE | - | `"-----BEGIN PRIVATE KEY-----..."` |
| `PRIVATE_KEY_FILE` | Path to a PEM key file (Docker secret, K8s mount, secret manager). Used when `PRIVATE_KEY_PEM` is empty | One of PEM/FILE | - | `/run/secrets/dynapins-signing-key` |
| `ADDITIONAL_PUBLIC_KEYS` | JSON object mapping `kid` to base64-encoded SPKI public keys still trusted during rotation | No | `{}` | `{"a1b2c3d4":"MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE..."}` |
| `ALLOW_IP_LITERALS` | Allow IP addresses as request domains in the whitelist validator (for development only) | No | `false` | `true`, `false` |
| `ALLOW_PRIVATE_IPS` | **Development only.** Disable private/loopback/CGNAT/NAT64 rejection during certificate retrieval. This defeats the SSRF guard; do not enable in production | No | `false` | `true`, `false` |
| **Certificate Retrieval & Caching** |
| `CERT_DIAL_TIMEOUT` | Maximum time to wait when connecting to retrieve certificates | No | `10s` | `10s`, `15s`, `30s` |
| `CERT_CACHE_TTL` | Certificate cache TTL (0 to disable caching); entries never outlive the leaf certificate minus one minute | No | `5m` | `5m`, `10m`, `0` (disabled) |
| `CERT_CACHE_MAX_ENTRIES` | Maximum number of cached domains (LRU eviction) | No | `1024` | `512`, `1024`, `4096` |
| **Rate Limiting** |
| `RATE_LIMIT_RPS` | Per-client-IP requests per second on `/v1/pins` (≤ 0 disables the per-instance limiter) | No | `20` | `20`, `50`, `0` (disabled) |
| `RATE_LIMIT_BURST` | Per-client-IP burst size on `/v1/pins` (non-positive derives a value from `RATE_LIMIT_RPS`) | No | `40` | `40`, `80` |
| `TRUSTED_PROXY_CIDRS` | Comma-separated CIDRs of proxies whose `X-Forwarded-For` is trusted for client-IP keying. Empty means XFF is ignored | No | empty | `"10.0.0.0/8,192.168.0.0/16"` |
| **Logging** |
| `LOG_LEVEL` | Logging level (debug, info, warn, error) | No | `info` | `info`, `debug`, `error` |

### Duration Format

Duration values support Go's duration format:
- `s` = seconds (e.g., `30s`)
- `m` = minutes (e.g., `5m`)
- `h` = hours (e.g., `2h`)
- Combined: `1h30m`, `2h30m45s`

### Generating an ECDSA P-256 Key Pair

To generate a new ECDSA P-256 key pair for signing:

```bash
# Generate private key (ECDSA P-256)
openssl ecparam -genkey -name prime256v1 -noout -out private_key.pem

# Extract public key
openssl ec -in private_key.pem -pubout -out public_key.pem

# Optional: Convert to PKCS#8 format
openssl pkcs8 -topk8 -nocrypt -in private_key.pem -out private_key_pkcs8.pem
```

## Running the Server

### Option 1: Pre-built Docker Image

Pull and run the pre-built image:

```bash
docker pull ghcr.io/free-cat/dynapins-server:latest

docker run -p 8080:8080 \
  -e ALLOWED_DOMAINS="example.com,*.example.com" \
  -e PRIVATE_KEY_PEM="$(cat private_key.pem)" \
  ghcr.io/free-cat/dynapins-server:latest
```

### Option 2: Build from Source

1. **Build the Docker image:**

   ```bash
   docker build -t dynapins-server .
   # or use make
   make docker-build
   ```

2. **Run the container:**

   Replace the example values with your actual configuration.

   ```bash
   docker run -p 8080:8080 \
     -e PORT=8080 \
     -e ALLOWED_DOMAINS="example.com,*.example.com" \
     -e SIGNATURE_LIFETIME="1h" \
     -e PRIVATE_KEY_PEM="$(cat private_key.pem)" \
     dynapins-server
   ```

3. **Run with custom timeouts (optional):**

   ```bash
   docker run -p 8080:8080 \
     -e PORT=8080 \
     -e ALLOWED_DOMAINS="example.com,*.example.com" \
     -e SIGNATURE_LIFETIME="1h" \
     -e READ_TIMEOUT="15s" \
     -e WRITE_TIMEOUT="15s" \
     -e IDLE_TIMEOUT="120s" \
     -e CERT_DIAL_TIMEOUT="15s" \
     -e LOG_LEVEL="debug" \
     -e PRIVATE_KEY_PEM="$(cat private_key.pem)" \
     dynapins-server
   ```

### Option 2: Local Development

1. **Set environment variables:**

   ```bash
   export PORT=8080
   export ALLOWED_DOMAINS="google.com,*.google.com"
   export SIGNATURE_LIFETIME="1h"
   export PRIVATE_KEY_PEM=$(cat private_key.pem)
   ```

2. **Run the server:**

   ```bash
   go run ./cmd/server
   ```

## Configuration Examples

### Production Configuration

For production deployments with stricter timeouts and info logging:

```bash
export PORT=8080
export ALLOWED_DOMAINS="api.example.com,*.api.example.com,example.com"
export SIGNATURE_LIFETIME="30m"
export READ_TIMEOUT="5s"
export WRITE_TIMEOUT="5s"
export IDLE_TIMEOUT="30s"
export CERT_DIAL_TIMEOUT="10s"
export SHUTDOWN_TIMEOUT="15s"
export LOG_LEVEL="info"
export PRIVATE_KEY_PEM=$(cat /path/to/production-key.pem)
```

### Development Configuration

For local development with relaxed timeouts and debug logging:

```bash
export PORT=3000
export ALLOWED_DOMAINS="*.local,localhost,google.com,*.google.com"
export SIGNATURE_LIFETIME="1h"
export READ_TIMEOUT="30s"
export WRITE_TIMEOUT="30s"
export IDLE_TIMEOUT="120s"
export CERT_DIAL_TIMEOUT="30s"
export LOG_LEVEL="debug"
export PRIVATE_KEY_PEM=$(cat ./dev-key.pem)
```

### High-Traffic Configuration

For high-traffic scenarios with optimized timeouts:

```bash
export PORT=8080
export ALLOWED_DOMAINS="api.example.com"
export SIGNATURE_LIFETIME="15m"
export READ_TIMEOUT="3s"
export WRITE_TIMEOUT="3s"
export IDLE_TIMEOUT="20s"
export CERT_DIAL_TIMEOUT="5s"
export SHUTDOWN_TIMEOUT="30s"
export LOG_LEVEL="warn"
export PRIVATE_KEY_PEM=$(cat /path/to/key.pem)
```

## API Usage

### Get Certificate Pins

Retrieve signed certificate pins for a domain.

**Endpoint:** `GET /v1/pins`

**Query Parameters:**
- `domain` (required): The fully qualified domain name to get pins for
- `fallback` (optional): `1`/`true` signs with the long-lived `FALLBACK_LIFETIME` (default: `false`)
- `include-backup-pins` (optional): deprecated and ignored. The leaf and intermediate pins are always returned (up to two); clients must authorize on the leaf only.

**Example Request:**

```bash
# Standard short-lived signed pin set
curl "http://localhost:8080/v1/pins?domain=example.com"

# Long-lived signed pin set for baking into an app (FALLBACK_LIFETIME)
curl "http://localhost:8080/v1/pins?domain=example.com&fallback=1"
```

**Example Response (200 OK):**

```json
{
  "jws": "eyJhbGciOiJFUzI1NiIsImtpZCI6ImExYjJjM2Q0In0.eyJkb21haW4iOiJleGFtcGxlLmNvbSIsInBpbnMiOlsiYXY4UTEwblBQMWQzRmV0azJ1SUNyNDVsU20wMytYTjFiQzZtY01jd212ST0iXSwiaWF0IjoxNzI5NTg4ODAwLCJleHAiOjE3Mjk1OTI0MDAsInR0bF9zZWNvbmRzIjozNjAwfQ.MEQCIG3..."
}
```

The `Cache-Control: max-age` value is always slightly shorter than the token TTL.

**JWS Token Contents** (when decoded):

Header:
```json
{
  "alg": "ES256",
  "kid": "a1b2c3d4"
}
```

Payload:
```json
{
  "domain": "example.com",
  "pins": [
    "av8Q10nPP1d3Fetk2uICr45lSm03+XN1bC6mcMcwmvI="
  ],
  "iat": 1729588800,
  "exp": 1729592400,
  "ttl_seconds": 3600
}
```

Pins are base64-encoded SHA-256 hashes of the certificate SPKI (44 characters including the
trailing `=`). When an intermediate certificate is present, a second pin is included as a
backup for rotation; clients must only authorize on the leaf pin.

**Error Responses:**

- **400 Bad Request**: Missing or invalid `domain` parameter
- **403 Forbidden**: Domain not in whitelist
- **422 Unprocessable Entity**: Failed to retrieve the certificate, or the leaf expires too soon to issue a valid token
- **429 Too Many Requests**: Per-client-IP rate limit exceeded (includes `Retry-After`)

### Signing Key Discovery

**Endpoint:** `GET /.well-known/dsp-signing-keys`

Publishes the signing public keys as base64-encoded SPKI. The first entry is the active
signing key (matching the `kid` in JWS headers); additional entries are previously trusted
keys still accepted during a rotation. Clients should fetch this set to bootstrap or rotate
their trusted public keys.

```bash
curl "http://localhost:8080/.well-known/dsp-signing-keys"
```

```json
{
  "keys": [
    {"kid": "a1b2c3d4", "alg": "ES256", "spki": "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE..."}
  ]
}
```

### Health Check Endpoints

#### Liveness Check

**Endpoint:** `GET /health`

Simple liveness check for Kubernetes/Docker health monitoring.

```bash
curl "http://localhost:8080/health"
```

**Response (200 OK):**
```json
{
  "status": "healthy"
}
```

#### Readiness Check

**Endpoint:** `GET /readiness`

Readiness check that verifies crypto components are initialized.

```bash
curl "http://localhost:8080/readiness"
```

**Response (200 OK):**
```json
{
  "status": "ready",
  "allowed_domains": 3,
  "key_id": "a1b2c3d4"
}
```

**Response (503 Service Unavailable):**
```json
{
  "status": "not ready",
  "reason": "crypto keys not initialized"
}
```

### Metrics

**Endpoint:** `GET /metrics`

Prometheus metrics are exposed in the standard text exposition format. This
endpoint is not rate limited. Series (no domain names are used as labels, so
cardinality stays bounded):

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `dynapins_pins_requests_total` | counter | `status` | `/v1/pins` requests by HTTP status code |
| `dynapins_pins_request_duration_seconds` | histogram | - | `/v1/pins` request duration |
| `dynapins_cert_cache_hits_total` | counter | - | Certificate cache hits |
| `dynapins_cert_cache_misses_total` | counter | - | Certificate cache misses (including uncached lookups) |
| `dynapins_cert_fetch_errors_total` | counter | - | Certificate retrieval failures |
| `dynapins_cert_expiry_days` | histogram | - | Remaining validity of the fetched leaf certificate, in days |
| `dynapins_pins_rate_limited_total` | counter | - | `/v1/pins` requests rejected by the rate limiter |

Example Prometheus scrape configuration:

```yaml
scrape_configs:
  - job_name: dynapins
    metrics_path: /metrics
    static_configs:
      - targets: ["dynapins-server:8080"]
```

Ready-to-load alert rules live in
[`deploy/prometheus/dynapins-alerts.yml`](deploy/prometheus/dynapins-alerts.yml):
server down, 5xx error rate, certificate-fetch errors, rate limiting, p99 latency, low cache
hit rate, and certificates close to expiry.

```yaml
rule_files:
  - /etc/prometheus/dynapins-alerts.yml
```

### Rate Limiting

`/v1/pins` is limited with a token bucket per client IP (`RATE_LIMIT_RPS`,
`RATE_LIMIT_BURST`). Over-limit requests receive `429` with a `Retry-After`
header. `/health`, `/readiness` and `/metrics` are never limited so operators
can still observe and restart a server under load.

By default the client key is the host portion of `RemoteAddr` and
`X-Forwarded-For` is ignored, because it is attacker-controlled unless a
trusted proxy rewrites it.

If the server runs behind a proxy you control, set `TRUSTED_PROXY_CIDRS` (for
example `"10.0.0.0/8,192.168.0.0/16"`). Only peers whose `RemoteAddr` falls
inside one of those CIDRs have `X-Forwarded-For` honored. The header is walked
right-to-left (closest hop to the server first), trusted proxy addresses are
skipped, and the first untrusted address is used as the rate-limit key. This
right-to-left walk prevents a client from spoofing a leftmost address. A
malformed header, or one containing only trusted proxies, falls back to
`RemoteAddr`.

> **This is a per-instance cap, not the primary defense.** Put a rate limiter
> at the edge (ingress controller, load balancer or reverse proxy) to enforce a
> global policy across all replicas. The in-process limiter only protects a
> single instance's certificate cache and outbound dial budget.

Size the edge limiter to the expected refresh rate. For example, 100,000 clients
refreshing once per hour is about **28 rps on average** (100,000 / 3,600); keep
burst headroom for synchronized refresh storms. When the edge already enforces
the policy, set `RATE_LIMIT_RPS=0` to disable the in-process limiter entirely.

## Documentation

### API Specification

Full OpenAPI 3.0 specification: [api/openapi.yaml](api/openapi.yaml)

Browse the interactive API docs:
- [OpenAPI Viewer](https://redocly.github.io/redoc/?url=https://raw.githubusercontent.com/Free-cat/dynapins-server/main/api/openapi.yaml)

### Deployment Examples

Ready-to-use configurations:
- **[Docker Compose](examples/docker-compose/)** - Simple setup for single-server deployments
- **[Kubernetes](examples/kubernetes/)** - Production-ready K8s manifests with health checks

### Additional Resources

- **[CHANGELOG.md](CHANGELOG.md)** - Version history and release notes
- **[CONTRIBUTING.md](CONTRIBUTING.md)** - How to contribute to the project
- **[SECURITY.md](SECURITY.md)** - Security policy and best practices

## Development

### Using Make

The project includes a `Makefile` for common development tasks:

```bash
# Show all available commands
make help

# Build the server
make build

# Run tests
make test

# Run tests with coverage report
make test-coverage

# Format code
make fmt

# Run linters
make lint

# Build Docker image
make docker-build

# Clean build artifacts
make clean
```

## Testing

Run the test suite:

```bash
# Run all tests
go test ./...

# Run tests with coverage
go test -cover ./...

# Run tests with verbose output
go test -v ./...
```

## Domain Whitelist

The `ALLOWED_DOMAINS` configuration supports:

- **Exact matches**: `example.com` only allows `example.com`
- **Single-level wildcards**: `*.example.com` allows `api.example.com`, `www.example.com`, etc.
  - Does NOT match `api.v2.example.com` (too many levels)
  - Does NOT match `example.com` (base domain)

**Example:**

```bash
ALLOWED_DOMAINS="example.com,*.api.example.com,google.com"
```

This allows:
- `example.com` (exact)
- `v1.api.example.com` (wildcard)
- `v2.api.example.com` (wildcard)
- `google.com` (exact)

This does NOT allow:
- `www.example.com` (not in whitelist)
- `api.example.com` (wildcard requires one more level)
- `prod.v1.api.example.com` (too many levels for wildcard)

## Docker Images

Pre-built multi-platform images: [ghcr.io/free-cat/dynapins-server](https://github.com/Free-cat/dynapins-server/pkgs/container/dynapins-server)

**Platforms:** `linux/amd64`, `linux/arm64`

```bash
docker pull ghcr.io/free-cat/dynapins-server:latest

# Or specific version
docker pull ghcr.io/free-cat/dynapins-server:0.3.0
```

### Build Your Own

```bash
docker build -t dynapins-server .
docker run -p 8080:8080 \
  -e ALLOWED_DOMAINS="example.com" \
  -e PRIVATE_KEY_PEM="$(cat private_key.pem)" \
  dynapins-server
```

## Architecture

```
pinning-server/
├── cmd/
│   └── server/          # Application entry point
│       └── main.go
├── internal/
│   ├── config/          # Configuration loading
│   ├── logger/          # Structured logging
│   ├── models/          # API data models
│   ├── domain/          # Domain validation
│   ├── cert/            # Certificate retrieval
│   ├── crypto/          # Cryptographic operations
│   └── server/          # HTTP server and handlers
├── Dockerfile
└── README.md
```

## Client Integration

### Verifying JWS Signatures

Clients **must** verify the JWS signature before trusting the pins. Here's how:

#### iOS (Swift)

```swift
import CryptoKit

// Your server's public key (extract with: openssl ec -in private_key.pem -pubout)
let publicKeyPEM = """
-----BEGIN PUBLIC KEY-----
MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE...
-----END PUBLIC KEY-----
"""

// Parse and verify JWS using CryptoKit or a library like JOSESwift
// The dynapins-ios SDK handles this automatically
```

#### Android (Kotlin)

```kotlin
import java.security.KeyFactory
import java.security.spec.X509EncodedKeySpec
import java.util.Base64

// Your server's public key
val publicKeyPEM = """
    -----BEGIN PUBLIC KEY-----
    MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE...
    -----END PUBLIC KEY-----
""".trimIndent()

// Parse and verify JWS
// The dynapins-android SDK handles this automatically
```

### Caching Strategy

- **Server-side caching**: Enabled by default (`CERT_CACHE_TTL=5m`)
  - Reduces TLS handshake overhead
  - Improves response time and reduces load
  
- **Client-side caching**: Based on signature expiry (`exp` claim in JWS)
  - Clients should cache pins until signature expires
  - Refresh pins before expiry to avoid gaps

## Security Considerations

1. **Private Key Protection**: Keep your ECDSA P-256 private key secure. Never commit it to version control.
2. **HTTPS Only**: This server should be deployed behind a reverse proxy with TLS termination.
3. **Whitelist Management**: Only add trusted domains to the whitelist.
4. **Signature Verification**: Clients **must** verify the JWS signature using the public key before trusting pins.
5. **Certificate Validation**: The server validates certificates during retrieval (no `InsecureSkipVerify`).
6. **IP Literal Blocking**: By default, IP addresses are rejected (`ALLOW_IP_LITERALS=false` for production).
7. **Private Address Blocking**: Certificate retrieval refuses private, loopback, link-local, CGNAT (`100.64.0.0/10`) and NAT64 (`64:ff9b::/96`) destinations. `ALLOW_PRIVATE_IPS` is development-only and defeats this guard.
8. **Non-root Execution**: Docker image runs as user 65532 (non-root) for security.

## 📄 License

MIT License - see [LICENSE](LICENSE) for details.

Copyright (c) 2025 Artem Melnikov

Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.


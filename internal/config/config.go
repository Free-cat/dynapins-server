package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds the application configuration
type Config struct {
	// Server configuration
	Port              int
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	ReadHeaderTimeout time.Duration
	MaxHeaderBytes    int

	// Domain and security configuration
	AllowedDomains    []string
	SignatureLifetime time.Duration
	FallbackLifetime  time.Duration
	PrivateKey        *ecdsa.PrivateKey
	PublicKey         *ecdsa.PublicKey
	AllowIPLiterals   bool
	// AllowPrivateIPs disables private/loopback address rejection during
	// certificate retrieval. Development only: it defeats the SSRF guard.
	AllowPrivateIPs bool

	// AdditionalPublicKeys maps kid -> base64-encoded SPKI public key.
	// These keys are still trusted during a rotation; the active signing key
	// is always PublicKey.
	AdditionalPublicKeys map[string]string

	// Certificate retrieval configuration
	CertDialTimeout     time.Duration
	CertCacheTTL        time.Duration
	CertCacheMaxEntries int

	// Rate limiting configuration for /v1/pins. A non-positive RateLimitRPS
	// disables per-instance limiting.
	RateLimitRPS   float64
	RateLimitBurst int

	// TrustedProxyCIDRs lists proxy networks whose X-Forwarded-For header is
	// trusted when deriving the rate-limiting client IP. Empty means XFF is
	// always ignored.
	TrustedProxyCIDRs []*net.IPNet

	// Logging configuration
	LogLevel string
}

// Load reads configuration from environment variables
func Load() (*Config, error) {
	cfg := &Config{}

	// Server configuration
	var err error
	cfg.Port, err = getEnvInt("PORT", 8080)
	if err != nil {
		return nil, fmt.Errorf("invalid PORT: %w", err)
	}

	cfg.ReadTimeout, err = getEnvDuration("READ_TIMEOUT", 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("invalid READ_TIMEOUT: %w", err)
	}

	cfg.WriteTimeout, err = getEnvDuration("WRITE_TIMEOUT", 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("invalid WRITE_TIMEOUT: %w", err)
	}

	cfg.IdleTimeout, err = getEnvDuration("IDLE_TIMEOUT", 60*time.Second)
	if err != nil {
		return nil, fmt.Errorf("invalid IDLE_TIMEOUT: %w", err)
	}

	cfg.ShutdownTimeout, err = getEnvDuration("SHUTDOWN_TIMEOUT", 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("invalid SHUTDOWN_TIMEOUT: %w", err)
	}

	cfg.ReadHeaderTimeout, err = getEnvDuration("READ_HEADER_TIMEOUT", 5*time.Second)
	if err != nil {
		return nil, fmt.Errorf("invalid READ_HEADER_TIMEOUT: %w", err)
	}

	cfg.MaxHeaderBytes, err = getEnvInt("MAX_HEADER_BYTES", 1<<20) // 1MB default
	if err != nil {
		return nil, fmt.Errorf("invalid MAX_HEADER_BYTES: %w", err)
	}

	// Domain and security configuration
	allowedDomainsStr := os.Getenv("ALLOWED_DOMAINS")
	if allowedDomainsStr == "" {
		return nil, errors.New("ALLOWED_DOMAINS environment variable is required")
	}
	cfg.AllowedDomains = strings.Split(allowedDomainsStr, ",")
	for i := range cfg.AllowedDomains {
		cfg.AllowedDomains[i] = strings.TrimSpace(cfg.AllowedDomains[i])
	}

	cfg.SignatureLifetime, err = getEnvDuration("SIGNATURE_LIFETIME", 1*time.Hour)
	if err != nil {
		return nil, fmt.Errorf("invalid SIGNATURE_LIFETIME: %w", err)
	}
	if cfg.SignatureLifetime <= 0 {
		return nil, fmt.Errorf("SIGNATURE_LIFETIME must be positive, got %s", cfg.SignatureLifetime)
	}

	cfg.FallbackLifetime, err = getEnvDuration("FALLBACK_LIFETIME", 720*time.Hour)
	if err != nil {
		return nil, fmt.Errorf("invalid FALLBACK_LIFETIME: %w", err)
	}
	if cfg.FallbackLifetime <= 0 {
		return nil, fmt.Errorf("FALLBACK_LIFETIME must be positive, got %s", cfg.FallbackLifetime)
	}

	privateKeyPEM := os.Getenv("PRIVATE_KEY_PEM")
	if privateKeyPEM == "" {
		// Allow secret managers / Docker secrets / K8s mounts to provide the key
		// as a file instead of an environment variable.
		if path := os.Getenv("PRIVATE_KEY_FILE"); path != "" {
			data, readErr := os.ReadFile(path) // #nosec G304 G703 -- operator-supplied secret mount, never request input
			if readErr != nil {
				return nil, fmt.Errorf("failed to read PRIVATE_KEY_FILE: %w", readErr)
			}
			privateKeyPEM = string(data)
			if privateKeyPEM == "" {
				return nil, errors.New("PRIVATE_KEY_FILE is empty")
			}
		}
	}
	if privateKeyPEM == "" {
		return nil, errors.New("PRIVATE_KEY_PEM or PRIVATE_KEY_FILE environment variable is required")
	}

	privateKey, err := parsePrivateKey(privateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("failed to parse private key: %w", err)
	}
	cfg.PrivateKey = privateKey
	cfg.PublicKey = &privateKey.PublicKey

	cfg.AllowIPLiterals = getEnvBool("ALLOW_IP_LITERALS", false)
	cfg.AllowPrivateIPs = getEnvBool("ALLOW_PRIVATE_IPS", false)

	cfg.TrustedProxyCIDRs, err = parseTrustedProxyCIDRs(os.Getenv("TRUSTED_PROXY_CIDRS"))
	if err != nil {
		return nil, fmt.Errorf("invalid TRUSTED_PROXY_CIDRS: %w", err)
	}

	cfg.AdditionalPublicKeys, err = parseAdditionalPublicKeys(os.Getenv("ADDITIONAL_PUBLIC_KEYS"))
	if err != nil {
		return nil, fmt.Errorf("invalid ADDITIONAL_PUBLIC_KEYS: %w", err)
	}

	// Certificate retrieval configuration
	cfg.CertDialTimeout, err = getEnvDuration("CERT_DIAL_TIMEOUT", 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("invalid CERT_DIAL_TIMEOUT: %w", err)
	}

	cfg.CertCacheTTL, err = getEnvDuration("CERT_CACHE_TTL", 5*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("invalid CERT_CACHE_TTL: %w", err)
	}

	cfg.CertCacheMaxEntries, err = getEnvInt("CERT_CACHE_MAX_ENTRIES", 1024)
	if err != nil {
		return nil, fmt.Errorf("invalid CERT_CACHE_MAX_ENTRIES: %w", err)
	}
	// A non-positive cap would either mean "unbounded" (unsafe) or silently
	// disable caching; fall back to the safe default instead.
	if cfg.CertCacheMaxEntries <= 0 {
		cfg.CertCacheMaxEntries = 1024
	}

	// Rate limiting configuration (/v1/pins only). RATE_LIMIT_RPS <= 0
	// disables the per-instance limiter; a proxy-level limit is still the
	// primary defense.
	cfg.RateLimitRPS, err = getEnvFloat("RATE_LIMIT_RPS", 20)
	if err != nil {
		return nil, fmt.Errorf("invalid RATE_LIMIT_RPS: %w", err)
	}

	cfg.RateLimitBurst, err = getEnvInt("RATE_LIMIT_BURST", 40)
	if err != nil {
		return nil, fmt.Errorf("invalid RATE_LIMIT_BURST: %w", err)
	}
	// A zero burst would reject every request; derive a safe burst from the
	// configured rate instead.
	if cfg.RateLimitRPS > 0 && cfg.RateLimitBurst <= 0 {
		cfg.RateLimitBurst = int(math.Ceil(cfg.RateLimitRPS))
		if cfg.RateLimitBurst < 1 {
			cfg.RateLimitBurst = 1
		}
	}

	// Logging configuration
	cfg.LogLevel = getEnvString("LOG_LEVEL", "info")

	return cfg, nil
}

// getEnvString retrieves a string environment variable with a default value
func getEnvString(key, defaultValue string) string {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	return value
}

// getEnvInt retrieves an integer environment variable with a default value
func getEnvInt(key string, defaultValue int) (int, error) {
	valueStr := os.Getenv(key)
	if valueStr == "" {
		return defaultValue, nil
	}
	value, err := strconv.Atoi(valueStr)
	if err != nil {
		return 0, err
	}
	return value, nil
}

// getEnvFloat retrieves a floating-point environment variable with a default value
func getEnvFloat(key string, defaultValue float64) (float64, error) {
	valueStr := os.Getenv(key)
	if valueStr == "" {
		return defaultValue, nil
	}
	value, err := strconv.ParseFloat(valueStr, 64)
	if err != nil {
		return 0, err
	}
	return value, nil
}

// getEnvDuration retrieves a duration environment variable with a default value
func getEnvDuration(key string, defaultValue time.Duration) (time.Duration, error) {
	valueStr := os.Getenv(key)
	if valueStr == "" {
		return defaultValue, nil
	}
	value, err := time.ParseDuration(valueStr)
	if err != nil {
		return 0, err
	}
	return value, nil
}

// getEnvBool retrieves a boolean environment variable with a default value
func getEnvBool(key string, defaultValue bool) bool {
	valueStr := os.Getenv(key)
	if valueStr == "" {
		return defaultValue
	}
	// Accept: true/false, 1/0, yes/no, on/off (case insensitive)
	valueStr = strings.ToLower(strings.TrimSpace(valueStr))
	switch valueStr {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	default:
		return defaultValue
	}
}

// parseAdditionalPublicKeys parses ADDITIONAL_PUBLIC_KEYS, a JSON object mapping
// a kid to a base64-encoded DER SubjectPublicKeyInfo (SPKI) ECDSA P-256 key.
// Unset/empty means no additional trusted keys.
func parseAdditionalPublicKeys(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]string{}, nil
	}

	keys := map[string]string{}
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return nil, fmt.Errorf("must be a JSON object mapping kid to base64 SPKI: %w", err)
	}
	if keys == nil {
		return nil, errors.New("must be a JSON object mapping kid to base64 SPKI")
	}

	for kid, encoded := range keys {
		if strings.TrimSpace(kid) == "" {
			return nil, errors.New("key id must not be empty")
		}

		der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil {
			return nil, fmt.Errorf("key %q: spki is not valid base64: %w", kid, err)
		}

		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, fmt.Errorf("key %q: spki is not a valid PKIX public key: %w", kid, err)
		}

		publicKey, ok := parsed.(*ecdsa.PublicKey)
		if !ok || publicKey.Curve != elliptic.P256() {
			return nil, fmt.Errorf("key %q: spki must be an ECDSA P-256 public key", kid)
		}
	}

	return keys, nil
}

// parseTrustedProxyCIDRs parses TRUSTED_PROXY_CIDRS, a comma-separated list of
// CIDR blocks. Unset/empty means no proxy is trusted and X-Forwarded-For is
// always ignored.
func parseTrustedProxyCIDRs(raw string) ([]*net.IPNet, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	var networks []*net.IPNet
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		_, network, err := net.ParseCIDR(entry)
		if err != nil {
			return nil, fmt.Errorf("%q is not a valid CIDR: %w", entry, err)
		}
		networks = append(networks, network)
	}
	return networks, nil
}

// parsePrivateKey parses an ECDSA P-256 private key from PEM format
func parsePrivateKey(pemData string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemData))
	if block == nil {
		return nil, errors.New("failed to decode PEM block")
	}

	// Try parsing as PKCS8 (preferred format)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err == nil {
		ecdsaKey, ok := key.(*ecdsa.PrivateKey)
		if !ok {
			return nil, errors.New("private key is not ECDSA")
		}
		if ecdsaKey.Curve != elliptic.P256() {
			return nil, fmt.Errorf("private key curve %q is not supported: ECDSA P-256 required", curveName(ecdsaKey))
		}
		return ecdsaKey, nil
	}

	// Try parsing as SEC1 EC private key
	ecKey, err := x509.ParseECPrivateKey(block.Bytes)
	if err == nil {
		if ecKey.Curve != elliptic.P256() {
			return nil, fmt.Errorf("private key curve %q is not supported: ECDSA P-256 required", curveName(ecKey))
		}
		return ecKey, nil
	}

	return nil, fmt.Errorf("unsupported private key format (expected ECDSA P-256): %w", err)
}

// curveName returns a readable curve name for error messages.
func curveName(key *ecdsa.PrivateKey) string {
	if key == nil || key.Curve == nil || key.Curve.Params() == nil {
		return "unknown"
	}
	return key.Curve.Params().Name
}

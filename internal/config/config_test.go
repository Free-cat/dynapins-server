package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad_Success(t *testing.T) {
	// Generate a test ECDSA P-256 key pair
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}

	// Marshal the private key to PKCS8 format
	privateKeyBytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("Failed to marshal private key: %v", err)
	}

	privateKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: privateKeyBytes,
	})

	// Set up environment variables
	os.Setenv("PORT", "9090")
	os.Setenv("ALLOWED_DOMAINS", "example.com, *.example.org")
	os.Setenv("SIGNATURE_LIFETIME", "2h")
	os.Setenv("PRIVATE_KEY_PEM", string(privateKeyPEM))
	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("ALLOWED_DOMAINS")
		os.Unsetenv("SIGNATURE_LIFETIME")
		os.Unsetenv("PRIVATE_KEY_PEM")
	}()

	// Load configuration
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	// Validate configuration
	if cfg.Port != 9090 {
		t.Errorf("Expected port 9090, got %d", cfg.Port)
	}

	if len(cfg.AllowedDomains) != 2 {
		t.Errorf("Expected 2 allowed domains, got %d", len(cfg.AllowedDomains))
	}

	if cfg.AllowedDomains[0] != "example.com" {
		t.Errorf("Expected first domain 'example.com', got '%s'", cfg.AllowedDomains[0])
	}

	if cfg.AllowedDomains[1] != "*.example.org" {
		t.Errorf("Expected second domain '*.example.org', got '%s'", cfg.AllowedDomains[1])
	}

	if cfg.SignatureLifetime != 2*time.Hour {
		t.Errorf("Expected signature lifetime 2h, got %v", cfg.SignatureLifetime)
	}

	if cfg.PrivateKey == nil {
		t.Error("Private key should not be nil")
	}

	if cfg.PublicKey == nil {
		t.Error("Public key should not be nil")
	}

	// Validate default timeouts
	if cfg.ReadTimeout != 10*time.Second {
		t.Errorf("Expected default read timeout 10s, got %v", cfg.ReadTimeout)
	}

	if cfg.CertDialTimeout != 10*time.Second {
		t.Errorf("Expected default cert dial timeout 10s, got %v", cfg.CertDialTimeout)
	}
}

func TestLoad_MissingAllowedDomains(t *testing.T) {
	os.Setenv("PORT", "8080")
	os.Setenv("SIGNATURE_LIFETIME", "1h")
	os.Setenv("PRIVATE_KEY_PEM", "dummy")
	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("SIGNATURE_LIFETIME")
		os.Unsetenv("PRIVATE_KEY_PEM")
	}()

	_, err := Load()
	if err == nil {
		t.Error("Expected error for missing ALLOWED_DOMAINS")
	}
}

func TestLoad_MissingPrivateKey(t *testing.T) {
	os.Setenv("PORT", "8080")
	os.Setenv("ALLOWED_DOMAINS", "example.com")
	os.Setenv("SIGNATURE_LIFETIME", "1h")
	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("ALLOWED_DOMAINS")
		os.Unsetenv("SIGNATURE_LIFETIME")
	}()

	_, err := Load()
	if err == nil {
		t.Error("Expected error for missing PRIVATE_KEY_PEM")
	}
}

func TestLoad_InvalidPort(t *testing.T) {
	os.Setenv("PORT", "invalid")
	os.Setenv("ALLOWED_DOMAINS", "example.com")
	os.Setenv("SIGNATURE_LIFETIME", "1h")
	os.Setenv("PRIVATE_KEY_PEM", "dummy")
	defer func() {
		os.Unsetenv("PORT")
		os.Unsetenv("ALLOWED_DOMAINS")
		os.Unsetenv("SIGNATURE_LIFETIME")
		os.Unsetenv("PRIVATE_KEY_PEM")
	}()

	_, err := Load()
	if err == nil {
		t.Error("Expected error for invalid PORT")
	}
}

func TestLoad_Defaults(t *testing.T) {
	// Generate a test ECDSA P-256 key pair
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}

	privateKeyBytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("Failed to marshal private key: %v", err)
	}

	privateKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: privateKeyBytes,
	})

	os.Setenv("ALLOWED_DOMAINS", "example.com")
	os.Setenv("PRIVATE_KEY_PEM", string(privateKeyPEM))
	defer func() {
		os.Unsetenv("ALLOWED_DOMAINS")
		os.Unsetenv("PRIVATE_KEY_PEM")
	}()

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	if cfg.Port != 8080 {
		t.Errorf("Expected default port 8080, got %d", cfg.Port)
	}

	if cfg.SignatureLifetime != 1*time.Hour {
		t.Errorf("Expected default signature lifetime 1h, got %v", cfg.SignatureLifetime)
	}

	if cfg.CertCacheMaxEntries != 1024 {
		t.Errorf("Expected default cert cache max entries 1024, got %d", cfg.CertCacheMaxEntries)
	}
}

func TestLoad_CertCacheMaxEntries(t *testing.T) {
	privateKeyPEM := generateTestPrivateKeyPEM(t)

	tests := []struct {
		name    string
		value   string
		want    int
		wantErr bool
	}{
		{name: "default when unset", value: "", want: 1024},
		{name: "custom value", value: "42", want: 42},
		{name: "zero falls back to default", value: "0", want: 1024},
		{name: "negative falls back to default", value: "-5", want: 1024},
		{name: "invalid value errors", value: "not-a-number", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ALLOWED_DOMAINS", "example.com")
			t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)
			t.Setenv("CERT_CACHE_MAX_ENTRIES", tt.value)

			cfg, err := Load()
			if tt.wantErr {
				if err == nil {
					t.Fatal("Expected error for invalid CERT_CACHE_MAX_ENTRIES")
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to load config: %v", err)
			}
			if cfg.CertCacheMaxEntries != tt.want {
				t.Errorf("Expected CertCacheMaxEntries %d, got %d", tt.want, cfg.CertCacheMaxEntries)
			}
		})
	}
}

func TestLoad_AdditionalPublicKeys(t *testing.T) {
	privateKeyPEM := generateTestPrivateKeyPEM(t)

	// An extra ECDSA P-256 public key, as base64-encoded SPKI.
	otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}
	otherDER, err := x509.MarshalPKIXPublicKey(&otherKey.PublicKey)
	if err != nil {
		t.Fatalf("Failed to marshal public key: %v", err)
	}
	otherSPKI := base64.StdEncoding.EncodeToString(otherDER)

	payload, err := json.Marshal(map[string]string{"deadbeef": otherSPKI})
	if err != nil {
		t.Fatalf("Failed to marshal ADDITIONAL_PUBLIC_KEYS: %v", err)
	}

	t.Setenv("ALLOWED_DOMAINS", "example.com")
	t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)
	t.Setenv("ADDITIONAL_PUBLIC_KEYS", string(payload))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}

	if len(cfg.AdditionalPublicKeys) != 1 {
		t.Fatalf("Expected 1 additional key, got %d", len(cfg.AdditionalPublicKeys))
	}
	if got := cfg.AdditionalPublicKeys["deadbeef"]; got != otherSPKI {
		t.Errorf("Expected additional key spki %q, got %q", otherSPKI, got)
	}
}

func TestLoad_AdditionalPublicKeys_DefaultEmpty(t *testing.T) {
	t.Setenv("ALLOWED_DOMAINS", "example.com")
	t.Setenv("PRIVATE_KEY_PEM", generateTestPrivateKeyPEM(t))
	t.Setenv("ADDITIONAL_PUBLIC_KEYS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Failed to load config: %v", err)
	}
	if cfg.AdditionalPublicKeys == nil {
		t.Fatal("Expected empty non-nil AdditionalPublicKeys map")
	}
	if len(cfg.AdditionalPublicKeys) != 0 {
		t.Errorf("Expected no additional keys, got %d", len(cfg.AdditionalPublicKeys))
	}
}

func TestLoad_InvalidAdditionalPublicKeys(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "invalid json", value: `{"kid":`},
		{name: "not an object", value: `["kid"]`},
		{name: "json null", value: `null`},
		{name: "non-base64 spki", value: `{"kid":"not-base64!!!"}`},
		{name: "empty kid", value: `{"":"AAAA"}`},
		{name: "base64 but not a public key", value: `{"kid":"AAAA"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ALLOWED_DOMAINS", "example.com")
			t.Setenv("PRIVATE_KEY_PEM", generateTestPrivateKeyPEM(t))
			t.Setenv("ADDITIONAL_PUBLIC_KEYS", tt.value)

			if _, err := Load(); err == nil {
				t.Fatalf("Expected error for ADDITIONAL_PUBLIC_KEYS %q", tt.value)
			}
		})
	}
}

func TestLoad_RateLimit(t *testing.T) {
	privateKeyPEM := generateTestPrivateKeyPEM(t)

	tests := []struct {
		name      string
		rps       string
		burst     string
		wantRPS   float64
		wantBurst int
		wantErr   bool
	}{
		{name: "defaults when unset", rps: "", burst: "", wantRPS: 20, wantBurst: 40},
		{name: "custom values", rps: "5", burst: "10", wantRPS: 5, wantBurst: 10},
		{name: "zero rps disables limiting", rps: "0", burst: "10", wantRPS: 0, wantBurst: 10},
		{name: "negative rps disables limiting", rps: "-1", burst: "10", wantRPS: -1, wantBurst: 10},
		{name: "zero burst derives from rps", rps: "5", burst: "0", wantRPS: 5, wantBurst: 5},
		{name: "invalid rps errors", rps: "not-a-number", burst: "10", wantErr: true},
		{name: "invalid burst errors", rps: "5", burst: "not-a-number", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ALLOWED_DOMAINS", "example.com")
			t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)
			t.Setenv("RATE_LIMIT_RPS", tt.rps)
			t.Setenv("RATE_LIMIT_BURST", tt.burst)

			cfg, err := Load()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Expected error for RATE_LIMIT_RPS=%q RATE_LIMIT_BURST=%q", tt.rps, tt.burst)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to load config: %v", err)
			}
			if cfg.RateLimitRPS != tt.wantRPS {
				t.Errorf("Expected RateLimitRPS %v, got %v", tt.wantRPS, cfg.RateLimitRPS)
			}
			if cfg.RateLimitBurst != tt.wantBurst {
				t.Errorf("Expected RateLimitBurst %d, got %d", tt.wantBurst, cfg.RateLimitBurst)
			}
		})
	}
}

// generateTestPrivateKeyPEM returns a PKCS8-encoded ECDSA P-256 key in PEM form.
// generateTestPrivateKeyPEM returns a PKCS8-encoded ECDSA P-256 key in PEM form.
func generateTestPrivateKeyPEM(t *testing.T) string {
	t.Helper()

	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}

	privateKeyBytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("Failed to marshal private key: %v", err)
	}

	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: privateKeyBytes,
	}))
}

func TestLoad_PrivateKeyFromFile(t *testing.T) {
	keyPEM := generateTestPrivateKeyPEM(t)
	path := filepath.Join(t.TempDir(), "signing.pem")
	if err := os.WriteFile(path, []byte(keyPEM), 0o600); err != nil {
		t.Fatalf("failed to write key file: %v", err)
	}

	t.Setenv("PRIVATE_KEY_PEM", "")
	t.Setenv("PRIVATE_KEY_FILE", path)
	t.Setenv("ALLOWED_DOMAINS", "example.com")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() with PRIVATE_KEY_FILE failed: %v", err)
	}
	if cfg.PrivateKey == nil || cfg.PublicKey == nil {
		t.Fatal("expected key pair to be loaded from file")
	}
}

func TestLoad_MissingPrivateKeyFile(t *testing.T) {
	t.Setenv("PRIVATE_KEY_PEM", "")
	t.Setenv("PRIVATE_KEY_FILE", filepath.Join(t.TempDir(), "missing.pem"))
	t.Setenv("ALLOWED_DOMAINS", "example.com")

	if _, err := Load(); err == nil {
		t.Fatal("expected an error for a missing PRIVATE_KEY_FILE")
	}
}

func TestLoad_TrustedProxyCIDRs(t *testing.T) {
	privateKeyPEM := generateTestPrivateKeyPEM(t)

	t.Run("default empty", func(t *testing.T) {
		t.Setenv("ALLOWED_DOMAINS", "example.com")
		t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() failed: %v", err)
		}
		if len(cfg.TrustedProxyCIDRs) != 0 {
			t.Errorf("expected no trusted proxies by default, got %d", len(cfg.TrustedProxyCIDRs))
		}
	})

	t.Run("parsed", func(t *testing.T) {
		t.Setenv("ALLOWED_DOMAINS", "example.com")
		t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)
		t.Setenv("TRUSTED_PROXY_CIDRS", " 10.0.0.0/8 , 192.168.0.0/16 ,, ")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() failed: %v", err)
		}
		if len(cfg.TrustedProxyCIDRs) != 2 {
			t.Fatalf("expected 2 trusted networks, got %d", len(cfg.TrustedProxyCIDRs))
		}
		if !cfg.TrustedProxyCIDRs[0].Contains(net.ParseIP("10.1.2.3")) {
			t.Error("expected 10.0.0.0/8 to contain 10.1.2.3")
		}
		if !cfg.TrustedProxyCIDRs[1].Contains(net.ParseIP("192.168.9.9")) {
			t.Error("expected 192.168.0.0/16 to contain 192.168.9.9")
		}
	})

	t.Run("invalid", func(t *testing.T) {
		t.Setenv("ALLOWED_DOMAINS", "example.com")
		t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)
		t.Setenv("TRUSTED_PROXY_CIDRS", "10.0.0.0/8,not-a-cidr")

		if _, err := Load(); err == nil {
			t.Fatal("expected an error for invalid TRUSTED_PROXY_CIDRS")
		}
	})
}

func TestLoad_AllowPrivateIPs(t *testing.T) {
	privateKeyPEM := generateTestPrivateKeyPEM(t)

	t.Run("default false", func(t *testing.T) {
		t.Setenv("ALLOWED_DOMAINS", "example.com")
		t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() failed: %v", err)
		}
		if cfg.AllowPrivateIPs {
			t.Error("expected AllowPrivateIPs to default to false")
		}
	})

	t.Run("enabled", func(t *testing.T) {
		t.Setenv("ALLOWED_DOMAINS", "example.com")
		t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)
		t.Setenv("ALLOW_PRIVATE_IPS", "true")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() failed: %v", err)
		}
		if !cfg.AllowPrivateIPs {
			t.Error("expected AllowPrivateIPs to be true")
		}
	})
}

func TestLoad_RejectsNonPositiveLifetimes(t *testing.T) {
	privateKeyPEM := generateTestPrivateKeyPEM(t)

	tests := []struct {
		name string
		env  string
		val  string
	}{
		{name: "signature zero", env: "SIGNATURE_LIFETIME", val: "0"},
		{name: "signature negative", env: "SIGNATURE_LIFETIME", val: "-1h"},
		{name: "fallback zero", env: "FALLBACK_LIFETIME", val: "0s"},
		{name: "fallback negative", env: "FALLBACK_LIFETIME", val: "-30m"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ALLOWED_DOMAINS", "example.com")
			t.Setenv("PRIVATE_KEY_PEM", privateKeyPEM)
			t.Setenv(tt.env, tt.val)

			if _, err := Load(); err == nil {
				t.Fatalf("expected error for %s=%s", tt.env, tt.val)
			}
		})
	}
}

func TestLoad_RejectsP384PrivateKey(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate P-384 key: %v", err)
	}

	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("Failed to marshal PKCS8 key: %v", err)
	}
	sec1, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("Failed to marshal SEC1 key: %v", err)
	}

	tests := []struct {
		name string
		pem  string
	}{
		{
			name: "pkcs8",
			pem:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})),
		},
		{
			name: "sec1",
			pem:  string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: sec1})),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ALLOWED_DOMAINS", "example.com")
			t.Setenv("PRIVATE_KEY_PEM", tt.pem)

			_, err := Load()
			if err == nil {
				t.Fatal("expected P-384 key to be rejected")
			}
			if !strings.Contains(err.Error(), "P-256") {
				t.Errorf("expected error to mention P-256, got: %v", err)
			}
		})
	}
}

func TestLoad_AcceptsP256PrivateKey(t *testing.T) {
	t.Setenv("ALLOWED_DOMAINS", "example.com")
	t.Setenv("PRIVATE_KEY_PEM", generateTestPrivateKeyPEM(t))

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() failed for a P-256 key: %v", err)
	}
	if cfg.PrivateKey == nil || cfg.PrivateKey.Curve != elliptic.P256() {
		t.Fatal("expected a P-256 private key")
	}
}

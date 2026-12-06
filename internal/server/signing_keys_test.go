package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Free-cat/dynapins-server/internal/cert"
	"github.com/Free-cat/dynapins-server/internal/config"
	"github.com/Free-cat/dynapins-server/internal/crypto"
)

func TestHandleSigningKeys_ActiveKey(t *testing.T) {
	server, _ := createTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/.well-known/dsp-signing-keys", nil)
	w := httptest.NewRecorder()

	server.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected status %d, got %d", http.StatusOK, w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Expected Content-Type application/json, got %q", ct)
	}

	var resp signingKeysResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}
	if len(resp.Keys) != 1 {
		t.Fatalf("Expected 1 key, got %d", len(resp.Keys))
	}

	active := resp.Keys[0]
	if want := crypto.GenerateKeyID(server.config.PublicKey); active.KID != want {
		t.Errorf("Expected active kid %q, got %q", want, active.KID)
	}
	if active.Alg != "ES256" {
		t.Errorf("Expected alg ES256, got %q", active.Alg)
	}

	wantDER, err := x509.MarshalPKIXPublicKey(server.config.PublicKey)
	if err != nil {
		t.Fatalf("Failed to marshal active public key: %v", err)
	}
	if want := base64.StdEncoding.EncodeToString(wantDER); active.SPKI != want {
		t.Errorf("Expected active spki %q, got %q", want, active.SPKI)
	}

	// The published SPKI must round-trip back to the active public key.
	gotDER, err := base64.StdEncoding.DecodeString(active.SPKI)
	if err != nil {
		t.Fatalf("Failed to decode spki: %v", err)
	}
	parsed, err := x509.ParsePKIXPublicKey(gotDER)
	if err != nil {
		t.Fatalf("Failed to parse spki: %v", err)
	}
	gotKey, ok := parsed.(*ecdsa.PublicKey)
	if !ok {
		t.Fatal("Published spki is not an ECDSA public key")
	}
	if !gotKey.Equal(server.config.PublicKey) {
		t.Error("Published spki does not match the active public key")
	}
}

func TestHandleSigningKeys_AdditionalKeys(t *testing.T) {
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate key: %v", err)
	}

	newAdditionalSPKI := func() string {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("Failed to generate key: %v", err)
		}
		der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
		if err != nil {
			t.Fatalf("Failed to marshal public key: %v", err)
		}
		return base64.StdEncoding.EncodeToString(der)
	}

	spkiB := newAdditionalSPKI()
	spkiA := newAdditionalSPKI()

	cfg := &config.Config{
		Port:              8080,
		AllowedDomains:    []string{"example.com"},
		SignatureLifetime: 1 * time.Hour,
		FallbackLifetime:  48 * time.Hour,
		PrivateKey:        privateKey,
		PublicKey:         &privateKey.PublicKey,
		AdditionalPublicKeys: map[string]string{
			"bbbbbbbb": spkiB,
			"aaaaaaaa": spkiA,
		},
		LogLevel: "error",
	}
	server := NewWithRetriever(cfg, cert.NewFakeRetriever())

	req := httptest.NewRequest(http.MethodGet, "/.well-known/dsp-signing-keys", nil)
	w := httptest.NewRecorder()

	server.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected status %d, got %d", http.StatusOK, w.Code)
	}

	var resp signingKeysResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("Failed to decode response: %v", err)
	}
	if len(resp.Keys) != 3 {
		t.Fatalf("Expected 3 keys, got %d", len(resp.Keys))
	}

	// Active key first.
	if resp.Keys[0].KID != crypto.GenerateKeyID(cfg.PublicKey) {
		t.Errorf("Expected active kid first, got %q", resp.Keys[0].KID)
	}

	// Additional keys follow, sorted by kid for deterministic output.
	want := []signingKey{
		{KID: "aaaaaaaa", Alg: "ES256", SPKI: spkiA},
		{KID: "bbbbbbbb", Alg: "ES256", SPKI: spkiB},
	}
	for i, wantKey := range want {
		got := resp.Keys[i+1]
		if got != wantKey {
			t.Errorf("Key %d: expected %+v, got %+v", i+1, wantKey, got)
		}
	}
}

func TestHandleSigningKeys_MethodNotAllowed(t *testing.T) {
	server, _ := createTestServer(t)

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			req := httptest.NewRequest(method, "/.well-known/dsp-signing-keys", nil)
			w := httptest.NewRecorder()

			server.ServeHTTP(w, req)

			if w.Code != http.StatusMethodNotAllowed {
				t.Errorf("Expected status %d, got %d", http.StatusMethodNotAllowed, w.Code)
			}
			if allow := w.Header().Get("Allow"); allow != http.MethodGet {
				t.Errorf("Expected Allow header %q, got %q", http.MethodGet, allow)
			}
		})
	}
}

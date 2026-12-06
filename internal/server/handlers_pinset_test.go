package server

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Free-cat/dynapins-server/internal/cert"
)

func decodeJWSPayload(t *testing.T, jws string) map[string]interface{} {
	t.Helper()
	parts := strings.Split(jws, ".")
	if len(parts) != 3 {
		t.Fatalf("invalid JWS: %d parts", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("parse payload: %v", err)
	}
	return payload
}

// TestHandleGetPins_FallbackExp verifies ?fallback=1 signs with FALLBACK_LIFETIME.
func TestHandleGetPins_FallbackExp(t *testing.T) {
	server, retriever := createTestServerWithFakeRetriever(t, []string{"example.com"})
	certificate, err := cert.GenerateTestCertificate("example.com")
	if err != nil {
		t.Fatalf("generate cert: %v", err)
	}
	retriever.SetCertificates("example.com", []*x509.Certificate{certificate})

	cases := []struct {
		name      string
		target    string
		wantDelta float64
	}{
		{"normal", "/v1/pins?domain=example.com", 3600},
		{"fallback", "/v1/pins?domain=example.com&fallback=1", 48 * 3600},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			server.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.target, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", w.Code)
			}
			var resp map[string]string
			if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			payload := decodeJWSPayload(t, resp["jws"])
			iat, _ := payload["iat"].(float64)
			exp, _ := payload["exp"].(float64)
			if exp-iat != tc.wantDelta {
				t.Errorf("exp-iat = %v, want %v", exp-iat, tc.wantDelta)
			}
		})
	}
}

// TestHandleGetPins_CacheControl verifies max-age tracks the token lifetime.
func TestHandleGetPins_CacheControl(t *testing.T) {
	server, retriever := createTestServerWithFakeRetriever(t, []string{"example.com"})
	certificate, err := cert.GenerateTestCertificate("example.com")
	if err != nil {
		t.Fatalf("generate cert: %v", err)
	}
	retriever.SetCertificates("example.com", []*x509.Certificate{certificate})

	cases := []struct {
		name   string
		target string
		want   string
	}{
		{"normal", "/v1/pins?domain=example.com", "max-age=3600"},
		{"fallback", "/v1/pins?domain=example.com&fallback=1", "max-age=172800"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			server.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.target, nil))
			if got := w.Header().Get("Cache-Control"); got != tc.want {
				t.Errorf("Cache-Control = %q, want %q", got, tc.want)
			}
		})
	}
}

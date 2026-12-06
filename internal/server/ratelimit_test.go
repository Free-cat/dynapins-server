package server

import (
	"net"
	"net/http/httptest"
	"testing"
)

func mustCIDRs(t *testing.T, cidrs ...string) []*net.IPNet {
	t.Helper()
	networks := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatalf("ParseCIDR(%q): %v", cidr, err)
		}
		networks = append(networks, network)
	}
	return networks
}

func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		trusted    []string
		want       string
	}{
		{
			name:       "default ignores spoofed xff",
			remoteAddr: "203.0.113.9:1234",
			xff:        "1.2.3.4",
			trusted:    nil,
			want:       "203.0.113.9",
		},
		{
			name:       "untrusted peer ignores xff",
			remoteAddr: "198.51.100.20:443",
			xff:        "10.0.0.5",
			trusted:    []string{"10.0.0.0/8"},
			want:       "198.51.100.20",
		},
		{
			name:       "trusted proxy uses forwarded client",
			remoteAddr: "10.0.0.5:443",
			xff:        "198.51.100.7",
			trusted:    []string{"10.0.0.0/8"},
			want:       "198.51.100.7",
		},
		{
			name:       "trusted peer without port uses forwarded client",
			remoteAddr: "10.0.0.5",
			xff:        "198.51.100.7",
			trusted:    []string{"10.0.0.0/8"},
			want:       "198.51.100.7",
		},
		{
			name:       "two proxies picks first untrusted",
			remoteAddr: "10.0.0.5:443",
			xff:        "198.51.100.7, 10.0.0.6",
			trusted:    []string{"10.0.0.0/8"},
			want:       "198.51.100.7",
		},
		{
			name:       "client forwarded through ipv6 proxy",
			remoteAddr: "[fd00::1]:443",
			xff:        "203.0.113.4, fd00::2",
			trusted:    []string{"fd00::/8"},
			want:       "203.0.113.4",
		},
		{
			name:       "forwarded hop with port",
			remoteAddr: "10.0.0.5:443",
			xff:        "198.51.100.7:5555",
			trusted:    []string{"10.0.0.0/8"},
			want:       "198.51.100.7",
		},
		{
			name:       "malformed xff falls back to remote addr",
			remoteAddr: "10.0.0.5:443",
			xff:        "not-an-ip, 10.0.0.6",
			trusted:    []string{"10.0.0.0/8"},
			want:       "10.0.0.5",
		},
		{
			name:       "empty xff falls back to remote addr",
			remoteAddr: "10.0.0.5:443",
			xff:        "",
			trusted:    []string{"10.0.0.0/8"},
			want:       "10.0.0.5",
		},
		{
			name:       "all forwarded hops trusted falls back",
			remoteAddr: "10.0.0.5:443",
			xff:        "10.0.0.6, 10.0.0.7",
			trusted:    []string{"10.0.0.0/8"},
			want:       "10.0.0.5",
		},
		{
			name:       "remote addr without port",
			remoteAddr: "203.0.113.9",
			xff:        "1.2.3.4",
			trusted:    nil,
			want:       "203.0.113.9",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/v1/pins", nil)
			req.RemoteAddr = tt.remoteAddr
			if tt.xff != "" {
				req.Header.Set("X-Forwarded-For", tt.xff)
			}

			var trusted []*net.IPNet
			if len(tt.trusted) > 0 {
				trusted = mustCIDRs(t, tt.trusted...)
			}

			if got := clientIP(req, trusted); got != tt.want {
				t.Errorf("clientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

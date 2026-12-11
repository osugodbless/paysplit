package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClientInfo(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, remote, ua, wantIP string
		wantUALen                int
	}{
		{"ipv4", "203.0.113.7:51234", "curl/8.9", "203.0.113.7", len("curl/8.9")},
		{"ipv6", "[2001:db8::1]:443", "Mozilla/5.0", "2001:db8::1", len("Mozilla/5.0")},
		{"ipv4-mapped ipv6 is unmapped", "[::ffff:198.51.100.9]:80", "", "198.51.100.9", 0},
		{"no port", "198.51.100.10", "", "198.51.100.10", 0},
		{"garbage address", "not-an-ip", "", "invalid IP", 0},
		{"long user agent is cut", "203.0.113.7:1", strings.Repeat("a", 600), "203.0.113.7", MaxUserAgentLen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got Client
			var ok bool
			h := ClientInfo(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, ok = ClientFrom(r.Context())
			}))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remote
			req.Header.Set("User-Agent", tt.ua)
			req.Header.Set("X-Forwarded-For", "6.6.6.6") // never trusted
			h.ServeHTTP(httptest.NewRecorder(), req)

			if !ok {
				t.Fatal("ClientFrom found nothing")
			}
			if got.IP.String() != tt.wantIP {
				t.Errorf("IP = %s, want %s", got.IP, tt.wantIP)
			}
			if len(got.UserAgent) != tt.wantUALen {
				t.Errorf("UserAgent length = %d, want %d", len(got.UserAgent), tt.wantUALen)
			}
		})
	}
}

// net/http accepts bytes from 0x80 up in header values; PostgreSQL text
// rejects invalid UTF-8, so a hostile user agent could make every audit
// insert fail.
func TestClientInfoRepairsInvalidUTF8(t *testing.T) {
	t.Parallel()
	for _, ua := range []string{"Mozilla\xff", "\xc3", "ok\xe2\x82", strings.Repeat("\xff", 600), "Mozilla\x00", "\x00"} {
		var got Client
		h := ClientInfo(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got, _ = ClientFrom(r.Context())
		}))
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		req.Header.Set("User-Agent", ua)
		h.ServeHTTP(httptest.NewRecorder(), req)
		if !utf8.ValidString(got.UserAgent) || strings.Contains(got.UserAgent, "\x00") ||
			len(got.UserAgent) > MaxUserAgentLen || got.UserAgent == "" {
			t.Errorf("User-Agent %q became %q", ua, got.UserAgent)
		}
	}
}

func TestClientFromOutsideRequest(t *testing.T) {
	t.Parallel()
	if _, ok := ClientFrom(t.Context()); ok {
		t.Error("ClientFrom(empty context) reported a client")
	}
}

func TestTruncateKeepsUTF8Valid(t *testing.T) {
	t.Parallel()
	s := strings.Repeat("a", 510) + "ọ̀ọ̀" // multi-byte characters across the 512 cut
	got := truncate(s, MaxUserAgentLen)
	if len(got) > MaxUserAgentLen || !utf8.ValidString(got) {
		t.Errorf("truncate gave %d bytes, valid=%v", len(got), utf8.ValidString(got))
	}
	if truncate("short", 512) != "short" {
		t.Error("short string changed")
	}
}

package httpx

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"unicode/utf8"
)

const MaxUserAgentLen = 512

// Client identifies who sent a request.
type Client struct {
	// IP is the connection's peer, so behind a proxy it is the proxy's.
	// X-Forwarded-For is ignored because clients can forge it.
	IP netip.Addr
	// UserAgent is valid UTF-8 without NUL (PostgreSQL rejects both), cut
	// to MaxUserAgentLen bytes. Client-supplied: never trust it.
	UserAgent string
}

type clientKey struct{}

// ClientInfo stores the request's Client in its context for ClientFrom.
func ClientInfo(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua := strings.ReplaceAll(strings.ToValidUTF8(r.UserAgent(), "\uFFFD"), "\x00", "\uFFFD")
		c := Client{UserAgent: truncate(ua, MaxUserAgentLen)}
		if addr, err := netip.ParseAddr(remoteIP(r)); err == nil {
			c.IP = addr.Unmap()
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientKey{}, c)))
	})
}

// ClientFrom returns false outside an HTTP request.
func ClientFrom(ctx context.Context) (Client, bool) {
	c, ok := ctx.Value(clientKey{}).(Client)
	return c, ok
}

// truncate cuts s to at most n bytes without splitting a UTF-8 character.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

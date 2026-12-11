package httpx

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"unicode/utf8"
)

// MaxUserAgentLen bounds the user agent kept for a request, in bytes.
const MaxUserAgentLen = 512

// Client is what the server knows about who sent a request.
type Client struct {
	// IP is the address of the connection's peer. Behind a proxy or load
	// balancer this is the proxy's address; forwarded headers are not
	// trusted, since any client can set them.
	IP netip.Addr
	// UserAgent is the User-Agent header with invalid UTF-8 and NUL
	// replaced by U+FFFD (net/http accepts any byte from 0x80 up in a
	// header, and PostgreSQL text rejects both; net/http rejects a NUL
	// today, but nothing here should depend on that), cut to MaxUserAgentLen bytes on
	// a character boundary. It is client-supplied: never trust it.
	UserAgent string
}

type clientKey struct{}

// ClientInfo stores the request's Client in its context; read it with
// ClientFrom. Audit records use it.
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

// ClientFrom returns the Client stored by ClientInfo, and false if there is
// none (outside an HTTP request, such as a background job).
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

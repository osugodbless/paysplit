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
	// IP is the connection's peer, or behind trusted proxies the address
	// they forwarded (see ClientInfo).
	IP netip.Addr
	// UserAgent is valid UTF-8 without NUL (PostgreSQL rejects both), cut
	// to MaxUserAgentLen bytes. Client-supplied: never trust it.
	UserAgent string
}

type clientKey struct{}

// ClientInfo stores the request's Client in its context for ClientFrom.
//
// With hops 0 the client is the connection's peer and X-Forwarded-For is
// ignored, since anyone can send it. Behind hops proxies that each append
// the address they received from, and only when the peer is a loopback or
// private address (the nearest proxy), the client is the hops-th address
// from the right. A client can only add addresses further left, so it
// can't choose its own. A missing, short or unreadable header falls back
// to the peer.
func ClientInfo(hops int) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ua := strings.ReplaceAll(strings.ToValidUTF8(r.UserAgent(), "\uFFFD"), "\x00", "\uFFFD")
			c := Client{UserAgent: truncate(ua, MaxUserAgentLen)}
			if addr, err := netip.ParseAddr(remoteIP(r)); err == nil {
				c.IP = addr.Unmap()
			}
			if hops > 0 && (c.IP.IsLoopback() || c.IP.IsPrivate()) {
				if fwd, ok := forwardedFor(r, hops); ok {
					c.IP = fwd
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientKey{}, c)))
		})
	}
}

// forwardedFor is the hops-th address from the right across every
// X-Forwarded-For header.
func forwardedFor(r *http.Request, hops int) (netip.Addr, bool) {
	var entries []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for e := range strings.SplitSeq(v, ",") {
			entries = append(entries, strings.TrimSpace(e))
		}
	}
	if len(entries) < hops {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(entries[len(entries)-hops])
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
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

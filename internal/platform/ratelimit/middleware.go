package ratelimit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// Route limits one route by client IP and, when the JSON body has an email,
// by that email too, so one address can't be hammered from many IPs.
type Route struct {
	// Pattern is "METHOD /path", matched exactly.
	Pattern string
	PerIP   Rule
	// PerEmail is skipped when Burst is 0.
	PerEmail Rule
}

type limited struct {
	ip, email *Limiter
}

// Middleware answers 429 rate_limited with a Retry-After header, in whole
// seconds, once a client or an email is over a route's limit. Requests to
// other routes pass straight through.
func Middleware(res *httpx.Responder, clock contracts.Clock, routes ...Route) (httpx.Middleware, error) {
	table := make(map[string]limited, len(routes))
	for _, rt := range routes {
		var (
			l   limited
			err error
		)
		if l.ip, err = New(rt.PerIP, clock); err != nil {
			return nil, fmt.Errorf("%s per IP: %w", rt.Pattern, err)
		}
		if rt.PerEmail.Burst > 0 {
			if l.email, err = New(rt.PerEmail, clock); err != nil {
				return nil, fmt.Errorf("%s per email: %w", rt.Pattern, err)
			}
		}
		table[rt.Pattern] = l
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			l, ok := table[r.Method+" "+r.URL.Path]
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			ip := ""
			if c, ok := httpx.ClientFrom(r.Context()); ok && c.IP.IsValid() {
				ip = c.IP.String()
			}
			if allowed, wait := l.ip.Allow(ip); !allowed {
				tooMany(w, r, res, wait)
				return
			}
			if l.email != nil {
				if email := peekEmail(r); email != "" {
					if allowed, wait := l.email.Allow(email); !allowed {
						tooMany(w, r, res, wait)
						return
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}, nil
}

func tooMany(w http.ResponseWriter, r *http.Request, res *httpx.Responder, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	res.Error(w, r, contracts.ErrTooManyRequests)
}

// peekEmail reads the body's "email" field, lowercased, and puts the body
// back for the handler. A body that is too large or not JSON gives "", and
// the handler rejects it.
func peekEmail(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, httpx.MaxBodyBytes+1))
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
	if err != nil || len(body) > httpx.MaxBodyBytes {
		return ""
	}
	var v struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(body, &v) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(v.Email))
}

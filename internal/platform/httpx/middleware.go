package httpx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"time"
)

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain wraps h in mws. The first middleware is the outermost: it sees the
// request first and the response last.
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// statusRecorder remembers the status and size of a response. Unwrap lets
// http.ResponseController reach the real writer (Flush, deadlines).
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 && code >= http.StatusOK {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// statusClientClosed is logged when the client went away before a response
// was written (nginx's convention; it is never sent).
const statusClientClosed = 499

// AccessLog logs one line per request: method, path, status, bytes,
// duration, client IP and request id. It logs the path only, never the
// query string, which can carry tokens.
func AccessLog(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)

			status := rec.status
			if status == 0 {
				status = http.StatusOK // net/http sends 200 when a handler writes nothing
				if r.Context().Err() != nil {
					status = statusClientClosed
				}
			}
			log.InfoContext(r.Context(), "http request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", status,
				"bytes", rec.bytes,
				"duration_ms", time.Since(start).Milliseconds(),
				"remote_ip", clientIP(r),
				"request_id", RequestIDFrom(r.Context()),
			)
		})
	}
}

// clientIP is the address ClientInfo settled on, or the peer without it.
func clientIP(r *http.Request) string {
	if c, ok := ClientFrom(r.Context()); ok && c.IP.IsValid() {
		return c.IP.String()
	}
	return remoteIP(r)
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Recover turns a panic in a handler into a logged 500 error envelope and
// closes the connection. If the response had already started, it can only
// log. http.ErrAbortHandler is re-raised, as net/http expects.
func Recover(res *Responder) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := &statusRecorder{ResponseWriter: w}
			defer res.recoverPanic(rec, r)
			next.ServeHTTP(rec, r)
		})
	}
}

// recoverPanic is deferred by Recover; it must be the deferred call itself
// for recover to work.
func (res *Responder) recoverPanic(rec *statusRecorder, r *http.Request) {
	v := recover()
	if v == nil {
		return
	}
	if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
		panic(v)
	}
	res.log.ErrorContext(r.Context(), "panic serving request",
		"panic", fmt.Sprint(v),
		"stack", string(debug.Stack()),
		"method", r.Method,
		"path", r.URL.Path,
		"request_id", RequestIDFrom(r.Context()),
	)
	if rec.status != 0 {
		return // the response has started; all we can do is log
	}
	rec.Header().Set("Connection", "close")
	res.writeError(rec.ResponseWriter, r, http.StatusInternalServerError, internalBody)
}

// Timeout gives every request a deadline of d on its context. Handlers and
// everything they call must pass r.Context() on, so a slow database call
// stops at the deadline; the handler then answers 503 timeout through
// Responder.Error. It does not stop a handler that ignores its context.
func Timeout(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// SecurityHeaders sets headers for a JSON API that browsers must never
// render, frame or cache, and must reach over HTTPS only.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		next.ServeHTTP(w, r)
	})
}

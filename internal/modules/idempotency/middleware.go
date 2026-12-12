package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

const (
	// retention is how long a key is remembered after its first use.
	retention = 24 * time.Hour
	// claimLease outlives any request, so only an abandoned claim (the
	// process died mid-request) is ever taken over.
	claimLease = time.Minute
	// cleanupTimeout bounds the writes that run after the request's
	// context may have ended.
	cleanupTimeout = 5 * time.Second
	maxKeyLength   = 255
	// ReplayedHeader marks a response served from a stored result.
	ReplayedHeader = "Idempotent-Replayed"
)

var (
	errNotKept = errors.New("response is not kept")
	errLost    = errors.New("idempotency claim was taken over")
)

// Middleware is the contracts.Idempotency for authenticated routes.
type Middleware struct {
	store keyStore
	uow   contracts.UnitOfWork
	clock contracts.Clock
	newID contracts.IDGenerator
	res   *httpx.Responder
	log   *slog.Logger
}

var _ contracts.Idempotency = (*Middleware)(nil)

// Wrap runs next at most once per user and Idempotency-Key:
//
//   - a repeat with the same method, path and body gets the stored status
//     and body, with Idempotent-Replayed: true
//   - the same key with a different request gets 422 idempotency_key_reused
//   - a repeat while the first is still running gets 409
//     idempotency_in_progress
//
// next runs in one unit of work, and its response is stored in the same
// transaction, so its writes and the stored response commit together. A 5xx
// rolls back and frees the key for a retry. Keys last 24 hours.
func (m *Middleware) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := httpx.PrincipalFrom(r.Context())
		if !ok {
			m.res.Error(w, r, contracts.ErrUnauthenticated)
			return
		}
		key := r.Header.Get(contracts.IdempotencyKeyHeader)
		if !validKey(key) {
			m.res.Error(w, r, contracts.ErrIdempotencyKeyRequired)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, httpx.MaxBodyBytes+1))
		if err != nil {
			m.res.Error(w, r, contracts.ErrInvalidInput)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if len(body) > httpx.MaxBodyBytes {
			// The handler rejects it as too large without doing anything.
			next.ServeHTTP(w, r)
			return
		}

		now := m.clock.Now().UTC()
		id, err := m.newID()
		if err != nil {
			m.res.Error(w, r, err)
			return
		}
		claim := record{
			ID: id, UserID: p.UserID, Key: key, RequestHash: requestHash(r, body),
			CreatedAt: now, LockedUntil: now.Add(claimLease), ExpiresAt: now.Add(retention),
		}
		claimed, existing, err := m.store.claim(r.Context(), claim)
		if errors.Is(err, errRaced) {
			claimed, existing, err = m.store.claim(r.Context(), claim)
		}
		switch {
		case err != nil:
			m.res.Error(w, r, err)
		case claimed:
			m.run(w, r, next, claim.ID)
		case !bytes.Equal(existing.RequestHash, claim.RequestHash):
			m.res.Error(w, r, contracts.ErrIdempotencyKeyReused)
		case existing.Status == statusInFlight:
			w.Header().Set("Retry-After", "1")
			m.res.Error(w, r, contracts.ErrIdempotencyInProgress)
		default:
			replay(w, response{Status: existing.ResponseStatus, ContentType: existing.ContentType, Body: existing.ResponseBody})
		}
	})
}

func (m *Middleware) run(w http.ResponseWriter, r *http.Request, next http.Handler, id uuid.UUID) {
	release := func(ctx context.Context) {
		ctx, cancel := detached(ctx)
		defer cancel()
		if err := m.store.release(ctx, id); err != nil {
			m.log.Error("release idempotency key", "error", err)
		}
	}
	defer func(ctx context.Context) {
		if v := recover(); v != nil {
			release(ctx)
			panic(v)
		}
	}(r.Context())

	buf := newBufferedWriter()
	var (
		res        response
		storeFault bool
	)
	err := m.uow.Do(r.Context(), func(ctx context.Context) error {
		next.ServeHTTP(buf, r.WithContext(ctx))
		res = buf.response()
		if res.Status >= http.StatusInternalServerError {
			return errNotKept
		}
		ok, err := m.store.complete(ctx, id, res)
		if err != nil {
			storeFault = true
			return err
		}
		if !ok {
			return errLost
		}
		return nil
	})
	switch {
	case err == nil:
		buf.flushTo(w)
	case errors.Is(err, errNotKept):
		release(r.Context())
		buf.flushTo(w)
	case storeFault && res.Status >= http.StatusBadRequest:
		// The handler's own failure aborted the transaction, so it had no
		// effect to commit: keep its answer outside the transaction.
		ctx, cancel := detached(r.Context())
		defer cancel()
		if ok, err := m.store.complete(ctx, id, res); err != nil || !ok {
			release(ctx)
			m.res.Error(w, r, errors.Join(errLost, err))
			return
		}
		buf.flushTo(w)
	default:
		release(r.Context())
		m.res.Error(w, r, err)
	}
}

// detached outlives ctx's cancellation, for writes that must happen after
// the request's deadline.
func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

func replay(w http.ResponseWriter, res response) {
	if res.ContentType != "" {
		w.Header().Set("Content-Type", res.ContentType)
	}
	w.Header().Set(ReplayedHeader, "true")
	w.WriteHeader(res.Status)
	_, _ = w.Write(res.Body)
}

func validKey(k string) bool {
	if k == "" || len(k) > maxKeyLength {
		return false
	}
	for i := range len(k) {
		if k[i] < '!' || k[i] > '~' {
			return false
		}
	}
	return true
}

func requestHash(r *http.Request, body []byte) []byte {
	h := sha256.New()
	h.Write([]byte(r.Method))
	h.Write([]byte{0})
	h.Write([]byte(r.URL.Path))
	h.Write([]byte{0})
	h.Write(body)
	return h.Sum(nil)
}

// bufferedWriter holds a response until the transaction commits.
type bufferedWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedWriter() *bufferedWriter { return &bufferedWriter{header: http.Header{}} }

func (b *bufferedWriter) Header() http.Header { return b.header }

func (b *bufferedWriter) WriteHeader(code int) {
	if b.status == 0 {
		b.status = code
	}
}

func (b *bufferedWriter) Write(p []byte) (int, error) {
	b.WriteHeader(http.StatusOK)
	return b.body.Write(p)
}

func (b *bufferedWriter) response() response {
	status := b.status
	if status == 0 {
		status = http.StatusOK
	}
	return response{Status: status, ContentType: b.header.Get("Content-Type"), Body: bytes.Clone(b.body.Bytes())}
}

func (b *bufferedWriter) flushTo(w http.ResponseWriter) {
	for k, v := range b.header {
		w.Header()[k] = v
	}
	res := b.response()
	w.WriteHeader(res.Status)
	_, _ = w.Write(res.Body)
}

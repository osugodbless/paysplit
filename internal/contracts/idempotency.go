package contracts

import "net/http"

// IdempotencyKeyHeader names the client's key for a request that must run
// at most once.
const IdempotencyKeyHeader = "Idempotency-Key"

// Idempotency makes a route safe to retry. Wrap goes inside the auth
// middleware, since keys belong to the signed-in user.
type Idempotency interface {
	Wrap(next http.Handler) http.Handler
}

var (
	ErrIdempotencyKeyRequired = NewError(ErrInvalidInput, "idempotency_key_required",
		"send an Idempotency-Key header: 1 to 255 visible ASCII characters, unique per operation")
	ErrIdempotencyKeyReused = NewError(ErrBusinessRule, "idempotency_key_reused",
		"this Idempotency-Key was already used for a different request")
	ErrIdempotencyInProgress = NewError(ErrConflict, "idempotency_in_progress",
		"a request with this Idempotency-Key is still running; retry shortly")
)

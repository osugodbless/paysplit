package contracts

import "errors"

// Error kinds. Every domain error belongs to exactly one kind, and the HTTP
// layer maps kinds (not individual errors) to status codes, so adding a new
// domain error never needs a new case in the mapper.
//
// Match a kind with errors.Is(err, contracts.ErrNotFound). An error whose
// chain holds no kind is an internal error (500). Kinds are *Error values
// themselves, so an error that is only a kind still has a Code for clients.
var (
	// ErrUnauthenticated: no valid session or credentials (401).
	ErrUnauthenticated = newKind("unauthenticated", "unauthenticated")
	// ErrForbidden: authenticated, but not allowed to do this (403).
	ErrForbidden = newKind("forbidden", "forbidden")
	// ErrRateLimited: the caller sent too many requests (429).
	ErrRateLimited = newKind("rate_limited", "rate limited")
	// ErrInvalidInput: the request is malformed or fails field validation (400).
	ErrInvalidInput = newKind("invalid_input", "invalid input")
	// ErrNotFound: the resource does not exist or is not visible to the caller (404).
	ErrNotFound = newKind("not_found", "not found")
	// ErrConflict: the request clashes with current state, such as a duplicate (409).
	ErrConflict = newKind("conflict", "conflict")
	// ErrBusinessRule: the request is well formed but a product rule forbids it (422).
	ErrBusinessRule = newKind("business_rule_violated", "business rule violated")
	// ErrUnavailable: a service PaySplit depends on can't answer right now;
	// the caller can only try again later (503).
	ErrUnavailable = newKind("unavailable", "unavailable")
)

// kinds lists every kind in the order KindOf checks them. Access control and
// throttling come first, so a joined error never answers a caller who is not
// allowed in with details about their input or the resource.
var kinds = [...]error{
	ErrUnauthenticated,
	ErrForbidden,
	ErrRateLimited,
	ErrInvalidInput,
	ErrNotFound,
	ErrConflict,
	ErrBusinessRule,
	ErrUnavailable,
}

// Kinds returns every error kind in KindOf order. The slice is a copy;
// changing it has no effect.
func Kinds() []error {
	out := make([]error, len(kinds))
	copy(out, kinds[:])
	return out
}

// KindOf returns the kind sentinel found in err's chain, or nil when err is
// nil or carries no kind (an internal error). If a joined error carries more
// than one kind, the first in Kinds order wins.
func KindOf(err error) error {
	if err == nil {
		return nil
	}
	for _, k := range kinds {
		if errors.Is(err, k) {
			return k
		}
	}
	return nil
}

// Error is a domain error: a stable machine-readable code for API clients, a
// message that is safe to show to them, and the kind it belongs to.
//
// Declare each one once as a package-level sentinel with NewError and compare
// with errors.Is, which matches by identity. The fields are unexported and
// have no setters; never copy over a sentinel's value (*ErrX = ...).
type Error struct {
	kind    *Error // nil for a kind itself
	code    string
	message string
}

// newKind declares a kind: an Error that belongs to no other kind.
func newKind(code, message string) *Error {
	return &Error{code: code, message: message}
}

// NewError declares a domain error of the given kind. kind must be one of the
// sentinels returned by Kinds; the contracts tests enforce this for every
// sentinel declared in this package.
func NewError(kind *Error, code, message string) *Error {
	return &Error{kind: kind, code: code, message: message}
}

// Error returns the client-safe message.
func (e *Error) Error() string { return e.message }

// Unwrap returns the kind, so errors.Is(err, ErrNotFound) matches every
// not-found domain error. A kind unwraps to nil.
func (e *Error) Unwrap() error {
	if e.kind == nil {
		return nil
	}
	return e.kind
}

// Code returns the stable snake_case code that API clients can switch on.
func (e *Error) Code() string { return e.code }

// Kind returns the kind sentinel this error belongs to. For a kind, that is
// the kind itself.
func (e *Error) Kind() error {
	if e.kind == nil {
		return e
	}
	return e.kind
}

// Auth errors.
//
// ErrUserNotFound is a not-found error for lookups by id or email. Login must
// never let it reach a client: an unknown email has to answer exactly like a
// wrong password (ErrInvalidCredentials), or the API reveals which emails
// have accounts.
var (
	ErrUserNotFound       = NewError(ErrNotFound, "user_not_found", "user not found")
	ErrUserAlreadyExists  = NewError(ErrConflict, "email_already_in_use", "email already in use")
	ErrInvalidCredentials = NewError(ErrUnauthenticated, "invalid_credentials", "invalid email or password")
	ErrEmailNotVerified   = NewError(ErrForbidden, "email_not_verified", "verify your email to continue")
	ErrInvalidSession     = NewError(ErrUnauthenticated, "invalid_session", "the session is invalid or has expired; log in again")

	// Verification failures share one error, so they can't be told apart.
	ErrInvalidVerificationCode = NewError(ErrInvalidInput, "invalid_verification_code",
		"the code is wrong or has expired; request a new one")
	// ErrInvalidResetCode covers an unknown email and a wrong, expired, used
	// or burned reset code alike.
	ErrInvalidResetCode = NewError(ErrInvalidInput, "invalid_reset_code",
		"the code is wrong or has expired; request a new one")

	// The token errors are for stores and never reach a client.
	ErrTokenNotFound   = NewError(ErrNotFound, "token_not_found", "token not found")
	ErrLiveTokenExists = NewError(ErrConflict, "live_token_exists", "a live token already exists")
	ErrSessionNotFound = NewError(ErrNotFound, "session_not_found", "session not found")
)

// Notification errors. Another user's notification is not found either.
var ErrNotificationNotFound = NewError(ErrNotFound, "notification_not_found", "notification not found")

// ErrTooManyRequests answers a client over a rate limit.
// ErrPasswordAttemptsLocked: the password was entered wrong too often, so
// no password is accepted until the lockout ends.
var ErrPasswordAttemptsLocked = NewError(ErrRateLimited, "too_many_password_attempts",
	"too many wrong passwords; try again in 15 minutes")

var ErrTooManyRequests = NewError(ErrRateLimited, "too_many_requests", "too many requests; try again after the Retry-After delay")

// Package httpx is the HTTP plumbing shared by every module: the response
// envelope, mapping errors to status codes, strict JSON decoding, the
// router, middleware and health checks. It holds no business rules.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
)

// Responder writes the API's JSON responses. Every body is an envelope:
//
//	{"data": ...}                                     on success
//	{"error": {"code", "message", "request_id", "fields"}}  on failure
type Responder struct {
	log *slog.Logger
}

// NewResponder returns a Responder that logs server errors to log.
func NewResponder(log *slog.Logger) *Responder {
	return &Responder{log: log}
}

// ErrorBody is the value of "error" in a failure response.
type ErrorBody struct {
	// Code is stable and machine-readable; clients switch on it.
	Code string `json:"code" example:"invalid_input"`
	// Message is safe to show to the client. It may change; never match on it.
	Message string `json:"message" example:"one or more fields are invalid"`
	// RequestID matches the X-Request-ID response header and the server logs.
	RequestID string `json:"request_id,omitempty" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e6f"`
	// Fields holds per-field validation messages (400 invalid_input only).
	Fields map[string]string `json:"fields,omitempty"`
}

// Envelope is a success response body. API docs name the payload type,
// e.g. httpx.Envelope[contracts.SignupResponse].
type Envelope[T any] struct {
	Data T `json:"data"`
}

// ErrorEnvelope is a failure response body.
type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

// Data writes {"data": data} with the given status. Set any extra headers
// on w before calling. If data cannot be encoded, nothing has been sent yet,
// so the client gets a 500 error envelope instead.
func (res *Responder) Data(w http.ResponseWriter, r *http.Request, status int, data any) {
	payload, err := json.Marshal(Envelope[any]{Data: data})
	if err != nil {
		res.Error(w, r, err)
		return
	}
	res.write(w, r, status, payload)
}

// Error answers err with the status, code and message that ErrorStatus and
// errorBody derive from it. Server errors (5xx) are logged with the request
// id; client errors are not, the access log already has them. If the client
// has gone away (its request context was cancelled), nothing is written.
func (res *Responder) Error(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
		return
	}
	status, body := classify(err)
	if status >= http.StatusInternalServerError {
		res.log.ErrorContext(r.Context(), "request failed",
			"error", err.Error(),
			"status", status,
			"method", r.Method,
			"path", r.URL.Path,
			"request_id", RequestIDFrom(r.Context()),
		)
	}
	res.writeError(w, r, status, body)
}

// writeError sends body as an error envelope, filling in the request id.
func (res *Responder) writeError(w http.ResponseWriter, r *http.Request, status int, body ErrorBody) {
	body.RequestID = RequestIDFrom(r.Context())
	// An ErrorBody holds only strings, so encoding cannot fail.
	payload, _ := json.Marshal(ErrorEnvelope{Error: body})
	res.write(w, r, status, payload)
}

func (res *Responder) write(w http.ResponseWriter, r *http.Request, status int, payload []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(append(payload, '\n')); err != nil {
		// The status is already sent; usually the client went away.
		res.log.DebugContext(r.Context(), "write response body", "error", err.Error())
	}
}

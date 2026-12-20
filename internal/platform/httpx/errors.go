package httpx

import (
	"context"
	"errors"
	"net/http"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// kindStatus maps every contracts error kind to its HTTP status. A test
// fails if a kind is added to contracts without a status here.
var kindStatus = map[error]int{
	contracts.ErrUnauthenticated: http.StatusUnauthorized,
	contracts.ErrForbidden:       http.StatusForbidden,
	contracts.ErrRateLimited:     http.StatusTooManyRequests,
	contracts.ErrInvalidInput:    http.StatusBadRequest,
	contracts.ErrNotFound:        http.StatusNotFound,
	contracts.ErrConflict:        http.StatusConflict,
	contracts.ErrBusinessRule:    http.StatusUnprocessableEntity,
	contracts.ErrUnavailable:     http.StatusServiceUnavailable,
}

// Bodies for errors that carry no client-safe message of their own.
var (
	internalBody = ErrorBody{Code: "internal_error", Message: "the server encountered a problem and could not process the request"}
	timeoutBody  = ErrorBody{Code: "timeout", Message: "the server took too long to process the request"}
	invalidBody  = ErrorBody{Code: "invalid_input", Message: "one or more fields are invalid"}
)

// ErrorStatus returns the HTTP status Responder.Error sends for err.
func ErrorStatus(err error) int {
	status, _ := classify(err)
	return status
}

// classify picks the status and body for err, in this order:
//
//  1. a request body problem (*bodyError): its own status, code and message
//  2. field validation (*validator.Validator): 400 invalid_input with fields
//  3. a contracts kind: the kind's status, with the code and message of the
//     domain error of that kind (KindOf decides the kind of a joined error)
//  4. a deadline: 503 timeout
//  5. anything else: 500, with a generic message; the detail is only logged
func classify(err error) (int, ErrorBody) {
	var be *bodyError
	if errors.As(err, &be) {
		return be.status, ErrorBody{Code: be.code, Message: be.message}
	}

	var v *validator.Validator
	if errors.As(err, &v) {
		body := invalidBody
		body.Fields = v.Errors
		return http.StatusBadRequest, body
	}

	if kind := contracts.KindOf(err); kind != nil {
		status, ok := kindStatus[kind]
		if !ok {
			return http.StatusInternalServerError, internalBody
		}
		e := domainError(err, kind)
		return status, ErrorBody{Code: e.Code(), Message: e.Error()}
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusServiceUnavailable, timeoutBody
	}
	return http.StatusInternalServerError, internalBody
}

// domainError finds the first *contracts.Error in err's tree that belongs to
// kind. One always exists when KindOf(err) == kind: the kind itself is a
// *contracts.Error of its own kind.
func domainError(err error, kind error) *contracts.Error {
	var found *contracts.Error
	walk(err, func(e error) bool {
		if ce, ok := e.(*contracts.Error); ok && ce.Kind() == kind { //nolint:errorlint // walk visits each error in the tree
			found = ce
			return true
		}
		return false
	})
	return found
}

// walk visits err's tree depth first, like errors.Is, until visit returns
// true.
func walk(err error, visit func(error) bool) bool {
	for err != nil {
		if visit(err) {
			return true
		}
		switch u := err.(type) { //nolint:errorlint // inspecting the Unwrap methods themselves
		case interface{ Unwrap() []error }:
			for _, e := range u.Unwrap() {
				if walk(e, visit) {
					return true
				}
			}
			return false
		case interface{ Unwrap() error }:
			err = u.Unwrap()
		default:
			return false
		}
	}
	return false
}

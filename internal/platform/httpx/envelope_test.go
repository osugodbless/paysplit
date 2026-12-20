package httpx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// Test-only domain errors, declared the way modules declare theirs.
var (
	errAccountMissing = contracts.NewError(contracts.ErrNotFound, "account_not_found", "account not found")
	errDuplicateRule  = contracts.NewError(contracts.ErrConflict, "rule_exists", "a rule with this name exists")
	errOverAllocated  = contracts.NewError(contracts.ErrBusinessRule, "over_allocated", "rules exceed 100%")
	errNotOwner       = contracts.NewError(contracts.ErrForbidden, "not_owner", "you do not own this wallet")
)

func TestEveryKindHasAStatus(t *testing.T) {
	t.Parallel()
	for _, k := range contracts.Kinds() {
		status, ok := kindStatus[k]
		if !ok {
			t.Errorf("kind %v has no HTTP status in kindStatus", k)
			continue
		}
		// Only a dependency being down is the server's side; it is still a
		// known answer, never a 500.
		want4xx := k != contracts.ErrUnavailable
		if want4xx && (status < 400 || status > 499) || !want4xx && status != http.StatusServiceUnavailable {
			t.Errorf("kind %v maps to %d", k, status)
		}
	}
	if len(kindStatus) != len(contracts.Kinds()) {
		t.Errorf("kindStatus has %d entries, contracts has %d kinds", len(kindStatus), len(contracts.Kinds()))
	}
}

func TestClassify(t *testing.T) {
	t.Parallel()
	internal := errors.New("pq: relation users does not exist (secret detail)")
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantMsg    string
		wantFields map[string]string
	}{
		{"unauthenticated", contracts.ErrInvalidCredentials, 401, "invalid_credentials", "invalid email or password", nil},
		{"forbidden", errNotOwner, 403, "not_owner", "you do not own this wallet", nil},
		{"rate limited kind", contracts.ErrRateLimited, 429, "rate_limited", "rate limited", nil},
		{"not found", contracts.ErrUserNotFound, 404, "user_not_found", "user not found", nil},
		{"conflict", contracts.ErrUserAlreadyExists, 409, contracts.ErrUserAlreadyExists.Code(), contracts.ErrUserAlreadyExists.Error(), nil},
		{"business rule", errOverAllocated, 422, "over_allocated", "rules exceed 100%", nil},
		{"provider down, cause hidden", fmt.Errorf("%w: paystack: HTTP 429 (secret detail)", contracts.ErrProviderUnavailable), 503,
			"provider_unavailable", "the payment provider isn't available right now; try again later", nil},
		{"invalid input kind", contracts.ErrInvalidInput, 400, "invalid_input", "invalid input", nil},
		{"wrapped keeps domain code", fmt.Errorf("store: get: %w", errAccountMissing), 404, "account_not_found", "account not found", nil},
		{"wrapped twice", fmt.Errorf("svc: %w", fmt.Errorf("store: %w", errDuplicateRule)), 409, "rule_exists", "a rule with this name exists", nil},
		{
			"validation", validator.NewValidatorError(map[string]string{"email": "Email address is not valid"}),
			400, "invalid_input", "one or more fields are invalid", map[string]string{"email": "Email address is not valid"},
		},
		{"wrapped validation", fmt.Errorf("svc: %w", validator.NewValidatorError(map[string]string{"a": "b"})), 400, "invalid_input", "one or more fields are invalid", map[string]string{"a": "b"}},
		{"body error", malformed("body must not be empty"), 400, "malformed_body", "body must not be empty", nil},
		{"internal", internal, 500, "internal_error", internalBody.Message, nil},
		{"wrapped internal", fmt.Errorf("svc: %w", internal), 500, "internal_error", internalBody.Message, nil},
		{"deadline", fmt.Errorf("query: %w", context.DeadlineExceeded), 503, "timeout", timeoutBody.Message, nil},
		{"cancelled but request alive", context.Canceled, 500, "internal_error", internalBody.Message, nil},
		// KindOf order: access control wins over details about the resource.
		{"joined: forbidden beats not found", errors.Join(errAccountMissing, errNotOwner), 403, "not_owner", "you do not own this wallet", nil},
		{"joined: kind beats internal", errors.Join(internal, errDuplicateRule), 409, "rule_exists", "a rule with this name exists", nil},
		{"joined: kind beats deadline", errors.Join(context.DeadlineExceeded, errAccountMissing), 404, "account_not_found", "account not found", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			status, body := classify(tt.err)
			if status != tt.wantStatus || body.Code != tt.wantCode || body.Message != tt.wantMsg {
				t.Errorf("classify = %d %q %q, want %d %q %q", status, body.Code, body.Message, tt.wantStatus, tt.wantCode, tt.wantMsg)
			}
			if fmt.Sprint(body.Fields) != fmt.Sprint(tt.wantFields) {
				t.Errorf("fields = %v, want %v", body.Fields, tt.wantFields)
			}
			if strings.Contains(body.Message, "secret detail") {
				t.Error("internal detail leaked into the message")
			}
			if got := ErrorStatus(tt.err); got != status {
				t.Errorf("ErrorStatus = %d, classify = %d", got, status)
			}
		})
	}
}

func withRequestID(r *http.Request, id string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id))
}

func TestResponderData(t *testing.T) {
	t.Parallel()
	res, _ := newTestResponder()
	rec := httptest.NewRecorder()
	rec.Header().Set("Location", "/v1/users/1")

	res.Data(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), http.StatusCreated, map[string]int64{"amount": 500000})

	if rec.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201", rec.Code)
	}
	if rec.Header().Get("Location") != "/v1/users/1" {
		t.Error("headers set before Data were lost")
	}
	if got, want := rec.Body.String(), "{\"data\":{\"amount\":500000}}\n"; got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
	decodeBody(t, rec)
}

func TestResponderDataNilIsNull(t *testing.T) {
	t.Parallel()
	res, _ := newTestResponder()
	rec := httptest.NewRecorder()
	res.Data(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), http.StatusOK, nil)
	if got := rec.Body.String(); got != "{\"data\":null}\n" {
		t.Errorf("body = %q", got)
	}
}

func TestResponderDataEncodeFailureIs500(t *testing.T) {
	t.Parallel()
	res, logs := newTestResponder()
	rec := httptest.NewRecorder()
	req := withRequestID(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), "rid-1")

	res.Data(rec, req, http.StatusOK, make(chan int))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	env := decodeBody(t, rec)
	if env.Error == nil || env.Error.Code != "internal_error" || env.Error.RequestID != "rid-1" {
		t.Errorf("error = %+v", env.Error)
	}
	if !strings.Contains(logs.String(), "unsupported type") {
		t.Errorf("encode failure not logged: %s", logs)
	}
}

func TestResponderError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		err     error
		status  int
		logged  bool
		logText string
	}{
		{"client error is not logged", contracts.ErrUserNotFound, 404, false, ""},
		{"server error is logged with detail", errors.New("db exploded"), 500, true, "db exploded"},
		{"timeout is logged", context.DeadlineExceeded, 503, true, "deadline exceeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, logs := newTestResponder()
			rec := httptest.NewRecorder()
			req := withRequestID(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x?token=abc", nil), "rid-42")

			res.Error(rec, req, tt.err)

			if rec.Code != tt.status {
				t.Errorf("status = %d, want %d", rec.Code, tt.status)
			}
			env := decodeBody(t, rec)
			if env.Error == nil || env.Error.RequestID != "rid-42" {
				t.Fatalf("error body = %+v, want request_id rid-42", env.Error)
			}
			lines := logs.lines(t)
			if !tt.logged {
				if len(lines) != 0 {
					t.Errorf("logged %v, want nothing", lines)
				}
				return
			}
			if len(lines) != 1 {
				t.Fatalf("logged %d lines, want 1", len(lines))
			}
			l := lines[0]
			if l["level"] != "ERROR" || l["request_id"] != "rid-42" || l["path"] != "/v1/x" ||
				!strings.Contains(fmt.Sprint(l["error"]), tt.logText) {
				t.Errorf("log line = %v", l)
			}
			if strings.Contains(logs.String(), "token=abc") {
				t.Error("query string logged")
			}
		})
	}
}

func TestResponderErrorClientGone(t *testing.T) {
	t.Parallel()
	res, logs := newTestResponder()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil).WithContext(ctx)
	rec := httptest.NewRecorder()

	res.Error(rec, req, fmt.Errorf("query: %w", context.Canceled))

	if rec.Body.Len() != 0 || len(rec.Header()) != 0 {
		t.Errorf("wrote a response to a client that went away: %q", rec.Body.String())
	}
	if logs.String() != "" {
		t.Errorf("logged %s", logs)
	}
}

// failingWriter accepts headers but fails every body write, like a client
// that disconnected mid-response.
type failingWriter struct{ *httptest.ResponseRecorder }

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestResponderWriteFailureIsLoggedAtDebug(t *testing.T) {
	t.Parallel()
	res, logs := newTestResponder()
	w := failingWriter{httptest.NewRecorder()}
	res.Data(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), http.StatusOK, "x")
	lines := logs.lines(t)
	if len(lines) != 1 || lines[0]["level"] != "DEBUG" || lines[0]["error"] != "broken pipe" {
		t.Errorf("logs = %v", lines)
	}
}

package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestRequestID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		incoming string
		keep     bool // the incoming id is used as is
	}{
		{"none sent", "", false},
		{"safe token kept", "req-123_abc.DEF:9", true},
		{"uuid kept", "0193f0a2-7c1e-7b55-9d2a-3f4e5a6b7c8d", true},
		{"64 chars kept", strings.Repeat("a", 64), true},
		{"65 chars replaced", strings.Repeat("a", 65), false},
		{"space replaced", "abc def", false},
		{"newline replaced", "abc\nlevel=error", false},
		{"quote replaced", `abc"`, false},
		{"non-ascii replaced", "abcé", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var seen string
			h := RequestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				seen = RequestIDFrom(r.Context())
			}))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			if tt.incoming != "" {
				req.Header.Set(RequestIDHeader, tt.incoming)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if got := rec.Header().Get(RequestIDHeader); got != seen {
				t.Errorf("header %q != context %q", got, seen)
			}
			if tt.keep {
				if seen != tt.incoming {
					t.Errorf("id = %q, want the incoming %q", seen, tt.incoming)
				}
				return
			}
			if _, err := uuid.Parse(seen); err != nil {
				t.Errorf("id = %q, want a generated UUID", seen)
			}
		})
	}
}

func TestRequestIDsAreUnique(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	h := RequestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen[RequestIDFrom(r.Context())] = true
	}))
	for range 100 {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	}
	if len(seen) != 100 {
		t.Errorf("100 requests got %d distinct ids", len(seen))
	}
}

func TestRequestIDFromEmptyContext(t *testing.T) {
	t.Parallel()
	if got := RequestIDFrom(t.Context()); got != "" {
		t.Errorf("RequestIDFrom(no id) = %q, want empty", got)
	}
}

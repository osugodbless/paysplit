package httpx

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// legacyFailingWriter accepts headers but fails every body write, like a client
// that disconnected.
type legacyFailingWriter struct {
	*httptest.ResponseRecorder
	err error
}

func (f legacyFailingWriter) Write([]byte) (int, error) { return 0, f.err }

func TestWriteJSON(t *testing.T) {
	t.Parallel()
	res := NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	gone := errors.New("broken pipe")

	tests := []struct {
		name     string
		w        func() http.ResponseWriter
		data     any
		wantErr  error
		wantBody string
	}{
		{
			name:     "writes status, content type and body",
			w:        func() http.ResponseWriter { return httptest.NewRecorder() },
			data:     EnvelopeJSON{"ok": true},
			wantBody: "{\"ok\":true}\n",
		},
		{
			name:    "returns the body write error",
			w:       func() http.ResponseWriter { return legacyFailingWriter{httptest.NewRecorder(), gone} },
			data:    EnvelopeJSON{"ok": true},
			wantErr: gone,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := tc.w()
			headers := http.Header{"X-Test": []string{"1"}}
			err := res.WriteJSON(w, http.StatusTeapot, tc.data, headers)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("WriteJSON() = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("WriteJSON() = %v", err)
			}
			rec := w.(*httptest.ResponseRecorder)
			if rec.Code != http.StatusTeapot {
				t.Errorf("status = %d, want %d", rec.Code, http.StatusTeapot)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("X-Test"); got != "1" {
				t.Errorf("X-Test = %q, want 1", got)
			}
			if got := rec.Body.String(); got != tc.wantBody {
				t.Errorf("body = %q, want %q", got, tc.wantBody)
			}
		})
	}
}

func TestWriteJSONEncodeErrorWritesNothing(t *testing.T) {
	t.Parallel()
	res := NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec := httptest.NewRecorder()
	if err := res.WriteJSON(rec, http.StatusOK, make(chan int), nil); err == nil {
		t.Fatal("WriteJSON(chan) = nil, want an encoding error")
	}
	if rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != "" {
		t.Errorf("wrote a response on encode error: body=%q", rec.Body.String())
	}
}

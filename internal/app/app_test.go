package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"
)

func testApp(t *testing.T, h http.Handler) (*App, net.Listener) {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return &App{logger: slog.New(slog.DiscardHandler), server: &http.Server{Handler: h, ReadHeaderTimeout: time.Second}}, ln
}

// A stop signal lets an in-flight request finish, then serve returns nil.
func TestServeShutsDownGracefully(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	a, ln := testApp(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "finished")
	}))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- a.serve(ctx, ln) }()

	body := make(chan string, 1)
	go func() {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			body <- "error: " + err.Error()
			return
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		body <- string(b)
	}()

	<-started
	cancel() // the stop signal arrives mid-request
	select {
	case err := <-done:
		t.Fatalf("serve returned %v before the in-flight request finished", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)

	if got := <-body; got != "finished" {
		t.Errorf("in-flight request got %q, want it to finish", got)
	}
	if err := <-done; err != nil {
		t.Errorf("serve() = %v, want nil after a clean shutdown", err)
	}
	// New connections are refused once shut down.
	d := net.Dialer{Timeout: time.Second}
	if c, err := d.DialContext(t.Context(), "tcp", ln.Addr().String()); err == nil {
		_ = c.Close()
		t.Error("server still accepts connections after shutdown")
	}
}

// If the server fails on its own, serve returns that error without a signal.
func TestServeReturnsServeError(t *testing.T) {
	t.Parallel()
	a, ln := testApp(t, http.NotFoundHandler())
	_ = ln.Close() // Serve fails at once on a closed listener
	err := a.serve(t.Context(), ln)
	if err == nil || errors.Is(err, http.ErrServerClosed) {
		t.Errorf("serve() = %v, want the listener error", err)
	}
}

func TestRunListenError(t *testing.T) {
	t.Parallel()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	a := &App{logger: slog.New(slog.DiscardHandler), server: &http.Server{Addr: ln.Addr().String(), ReadHeaderTimeout: time.Second}}
	if err := a.Run(t.Context()); err == nil {
		t.Error("Run() on a taken port = nil, want a listen error")
	}
}

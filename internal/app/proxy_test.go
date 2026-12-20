package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// TRUSTED_PROXY_HOPS reaches the router: behind one proxy the access log
// records the address the proxy appended, and without the setting the
// header is ignored.
func TestTrustedProxyHopsReachTheRouter(t *testing.T) {
	t.Parallel()
	for hops, want := range map[int]string{0: "::1", 1: "198.51.100.9"} {
		var logs bytes.Buffer
		log := slog.New(slog.NewJSONHandler(&logs, nil))
		h, err := routes(config.ServerConfig{TrustedProxyHops: hops}, log, httpx.NewResponder(log), nil)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/healthz", nil)
		req.RemoteAddr = "[::1]:5000"
		req.Header.Set("X-Forwarded-For", "6.6.6.6, 198.51.100.9")
		h.ServeHTTP(httptest.NewRecorder(), req)
		if !strings.Contains(logs.String(), `"remote_ip":"`+want+`"`) {
			t.Errorf("hops %d: %s, want remote_ip %s", hops, logs.String(), want)
		}
	}
}

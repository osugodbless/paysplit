package dojah

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	testApp = "app_test_123"
	testKey = "test_sk_secret"
	bvn     = "22222222229"
)

func newClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	c, err := New(testApp, testKey, srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	c.http = srv.Client()
	return c
}

func TestNewRefusesIncompleteSettings(t *testing.T) {
	t.Parallel()
	for _, args := range [][3]string{{"", testKey, "https://x"}, {testApp, "", "https://x"}, {testApp, testKey, "http://x"}} {
		if _, err := New(args[0], args[1], args[2]); err == nil {
			t.Errorf("New%v accepted", args)
		}
	}
}

func TestAllowlistMatchesDocs(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../../docs/integrations/dojah-endpoints.md")
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile(`(?m)^\| (GET|POST|PUT|DELETE|PATCH) \| (/\S*) \|`)
	var documented, allowed []string
	for _, m := range row.FindAllStringSubmatch(string(doc), -1) {
		documented = append(documented, m[1]+" "+m[2])
	}
	for ep := range allowlist {
		allowed = append(allowed, ep)
	}
	slices.Sort(documented)
	slices.Sort(allowed)
	if !slices.Equal(documented, allowed) {
		t.Errorf("documented %v, allowlisted %v", documented, allowed)
	}
	for m, l := range lookups {
		if !allowlist["GET "+l.path] {
			t.Errorf("%s looks up an endpoint that isn't allowlisted", m)
		}
	}
}

func TestLookupIdentity(t *testing.T) {
	t.Parallel()
	for method, param := range map[string]string{contracts.KYCMethodBVN: "bvn", contracts.KYCMethodNIN: "nin"} {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v1/kyc/"+param || r.URL.Query().Get(param) != bvn ||
				r.Header.Get("Authorization") != "Bearer "+testKey || r.Header.Get("AppId") != testApp {
				t.Errorf("request %s %s?%s auth %q app %q", r.Method, r.URL.Path, r.URL.RawQuery,
					r.Header.Get("Authorization"), r.Header.Get("AppId"))
			}
			_, _ = fmt.Fprintf(w, `{"entity": {%q: %q, "first_name": " JOHN ", "last_name": "DOE", "middle_name": "OLU",
				"phone_number1": "08012345678", "date_of_birth": "1990-05-15"}}`, param, bvn)
		})
		got, err := c.LookupIdentity(t.Context(), method, bvn)
		want := contracts.IdentityRecord{FirstName: "JOHN", MiddleName: "OLU", LastName: "DOE"}
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v", method, got, err)
		}
	}
}

func TestLookupFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		status    int
		body      string
		notFound  bool
		wantInErr string
	}{
		{"no record", 404, `{"status":"error","message":"BVN ` + bvn + ` not found","code":"NOT_FOUND"}`, true, ""},
		{"refused number", 400, `{"status":"error","message":"invalid bvn ` + bvn + `"}`, true, ""},
		{"empty entity", 200, `{"entity": {}}`, true, ""},
		{"bad credentials", 401, `{"status":"error","message":"Unauthorized ` + bvn + `","code":"AUTH"}`, false, "HTTP 401 AUTH"},
		{"rate limited", 429, `{"status":"error","message":"slow down"}`, false, "HTTP 429"},
		{"server error", 502, `<html>bad gateway</html>`, false, "HTTP 502"},
		{"garbage", 200, `{"entity":`, false, "decode"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			_, err := c.LookupIdentity(t.Context(), contracts.KYCMethodBVN, bvn)
			if errors.Is(err, contracts.ErrIdentityNotFound) != tt.notFound || err == nil {
				t.Fatalf("err = %v, not found want %v", err, tt.notFound)
			}
			if !strings.Contains(err.Error(), tt.wantInErr) {
				t.Errorf("err %q lacks %q", err, tt.wantInErr)
			}
			if strings.Contains(err.Error(), bvn) || strings.Contains(err.Error(), testKey) {
				t.Errorf("error leaks the number or key: %v", err)
			}
		})
	}
}

func TestTransportErrorsHideTheNumber(t *testing.T) {
	t.Parallel()
	c := newClient(t, func(http.ResponseWriter, *http.Request) {})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.LookupIdentity(ctx, contracts.KYCMethodNIN, bvn)
	if err == nil || strings.Contains(err.Error(), bvn) {
		t.Errorf("err = %v", err)
	}
	if _, err := c.LookupIdentity(t.Context(), "passport", bvn); err == nil {
		t.Error("unknown method looked up")
	}
}

package dojah

import (
	"context"
	"errors"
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
	number  = "22222222229"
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

func claim(method, first, last string) contracts.IdentityClaim {
	return contracts.IdentityClaim{Method: method, Identifier: number, FirstName: first, LastName: last}
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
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
}

func TestVerifyBVN(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, body string
		want       contracts.IdentityMatch
	}{
		{"both match", `{"entity": {"bvn": {"value": "2*****29", "status": true}, "first_name": {"confidence_value": 100, "status": true}, "last_name": {"confidence_value": 96, "status": true}}}`,
			contracts.IdentityMatch{FirstName: true, LastName: true}},
		{"last differs", `{"entity": {"first_name": {"confidence_value": 100, "status": true}, "last_name": {"confidence_value": 20, "status": false}}}`,
			contracts.IdentityMatch{FirstName: true}},
		{"no statuses", `{"entity": {"bvn": {"status": true}}}`, contracts.IdentityMatch{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/kyc/bvn" || q.Get("bvn") != number ||
					q.Get("first_name") != "Ada" || q.Get("last_name") != "Lovelace" ||
					r.Header.Get("Authorization") != testKey || r.Header.Get("AppId") != testApp {
					t.Errorf("request %s %s?%s auth %q app %q", r.Method, r.URL.Path, r.URL.RawQuery,
						r.Header.Get("Authorization"), r.Header.Get("AppId"))
				}
				_, _ = w.Write([]byte(tt.body))
			})
			got, err := c.VerifyIdentity(t.Context(), claim(contracts.KYCMethodBVN, "Ada", "Lovelace"))
			if err != nil || got != tt.want || got.Matched() != (tt.want.FirstName && tt.want.LastName) {
				t.Errorf("got %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestVerifyNIN(t *testing.T) {
	t.Parallel()
	const record = `{"entity": {"first_name": "Ada", "middle_name": "Augusta", "last_name": "LOVELACE", "phone_number": "08012345678", "date_of_birth": "1815-12-10"}}`
	tests := []struct {
		first, last string
		matched     bool
	}{
		{"Ada", "Lovelace", true},
		{"  ada ", "lovelace", true},
		{"Augusta", "Lovelace", true},
		{"Lovelace", "Ada", true},
		{"Lovelace", "Augusta", true},
		{"Ada", "Byron", false},
		{"Grace", "Lovelace", false},
		{"Ada Augusta", "Lovelace", false},
	}
	for _, tt := range tests {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/kyc/nin" || r.URL.Query().Get("nin") != number || len(r.URL.Query()) != 1 {
				t.Errorf("request %s?%s", r.URL.Path, r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(record))
		})
		got, err := c.VerifyIdentity(t.Context(), claim(contracts.KYCMethodNIN, tt.first, tt.last))
		if err != nil || got.Matched() != tt.matched {
			t.Errorf("%s %s: %+v, %v; want matched %v", tt.first, tt.last, got, err, tt.matched)
		}
	}
}

func TestVerifyFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		method    string
		h         http.HandlerFunc
		notFound  bool
		wantInErr string
	}{
		{"no record", "nin", respond(404, `{"status":"error","message":"NIN `+number+` not found"}`), true, ""},
		{"unknown bvn", "bvn", respond(400, `{"error": "BVN not found"}`), true, ""},
		{"empty entity", "nin", respond(200, `{"entity": {}}`), true, ""},
		{"no entity", "bvn", respond(200, `{}`), true, ""},
		{"bad credentials", "bvn", respond(401, `{"message":"Unauthorized `+number+`","code":"AUTH"}`), false, "HTTP 401 AUTH"},
		{"rate limited", "nin", respond(429, `{"message":"slow down"}`), false, "HTTP 429"},
		{"upstream down", "bvn", respond(424, `{}`), false, "HTTP 424"},
		{"server error", "bvn", respond(502, `<html>bad gateway</html>`), false, "HTTP 502"},
		{"garbage", "nin", respond(200, `{"entity":`), false, "decode"},
		{"wrong shape", "bvn", respond(200, `{"entity": {"first_name": "ADA"}}`), false, "decode entity"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newClient(t, tt.h)
			_, err := c.VerifyIdentity(t.Context(), claim(tt.method, "Ada", "Lovelace"))
			if err == nil || errors.Is(err, contracts.ErrIdentityNotFound) != tt.notFound {
				t.Fatalf("err = %v, not found want %v", err, tt.notFound)
			}
			if !strings.Contains(err.Error(), tt.wantInErr) {
				t.Errorf("err %q lacks %q", err, tt.wantInErr)
			}
			for _, secret := range []string{number, testKey, "Lovelace"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks %q: %v", secret, err)
				}
			}
		})
	}
}

func TestBadClaimsNeverLeaveTheProcess(t *testing.T) {
	t.Parallel()
	c := newClient(t, func(http.ResponseWriter, *http.Request) { t.Error("request sent") })
	for _, cl := range []contracts.IdentityClaim{claim("passport", "Ada", "Lovelace"), claim("bvn", "", "Lovelace"),
		claim("nin", "Ada", "  ")} {
		if _, err := c.VerifyIdentity(t.Context(), cl); err == nil {
			t.Errorf("%+v accepted", cl)
		}
	}
}

func TestTransportErrorsHideTheClaim(t *testing.T) {
	t.Parallel()
	c := newClient(t, func(http.ResponseWriter, *http.Request) {})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.VerifyIdentity(ctx, claim(contracts.KYCMethodBVN, "Ada", "Lovelace"))
	if err == nil || strings.Contains(err.Error(), number) || strings.Contains(err.Error(), "Lovelace") {
		t.Errorf("err = %v", err)
	}
}

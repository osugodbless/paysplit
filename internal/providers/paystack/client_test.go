package paystack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/test/fakes"
)

var start = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

const testKey = "sk_test_0000000000000000"

// newClient points a client at handler instead of Paystack.
func newClient(t *testing.T, handler http.HandlerFunc) (*Client, *fakes.Clock) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	clk := fakes.NewClock(start)
	c, err := New(testKey, clk)
	if err != nil {
		t.Fatal(err)
	}
	c.baseURL = srv.URL
	return c, clk
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestNewRefusesLiveKeys(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"", "sk_live_123", "pk_test_123", "SK_TEST_123", "sk_test"} {
		if _, err := New(key, fakes.NewClock(start)); err == nil {
			t.Errorf("New(%q) accepted the key", key)
		}
	}
}

func TestAllowlistIsEnforced(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); reply(w, 200, `{"status":true}`) })
	for _, ep := range [][2]string{{"POST", "/transfer/finalize_transfer"}, {"GET", "/transaction"}, {"DELETE", "/transferrecipient"}, {"GET", "/bank/"}} {
		if _, err := c.do(t.Context(), ep[0], ep[1], nil, nil); !errors.Is(err, errNotAllowed) {
			t.Errorf("%s %s: %v", ep[0], ep[1], err)
		}
	}
	if calls.Load() != 0 {
		t.Errorf("%d requests reached the server", calls.Load())
	}
}

// TestAllowlistMatchesDocs keeps the allowlist and the endpoint record in
// docs/integrations/paystack-endpoints.md the same.
func TestAllowlistMatchesDocs(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../../docs/integrations/paystack-endpoints.md")
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile(`(?m)^\| (GET|POST|PUT|DELETE|PATCH) \| (/\S*) \|`)
	var documented []string
	for _, m := range row.FindAllStringSubmatch(string(doc), -1) {
		documented = append(documented, m[1]+" "+m[2])
	}
	var allowed []string
	for ep := range allowlist {
		allowed = append(allowed, ep)
	}
	slices.Sort(documented)
	slices.Sort(allowed)
	if !slices.Equal(documented, allowed) {
		t.Errorf("documented %v, allowlisted %v", documented, allowed)
	}
}

func TestListBanks(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	c, clk := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.Path != "/bank" || r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("request %s %s auth %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		q := r.URL.Query()
		if q.Get("country") != "nigeria" || q.Get("currency") != "NGN" || q.Get("use_cursor") != "true" || q.Get("perPage") != "100" {
			t.Errorf("query %v", q)
		}
		bank := func(name, code string, extra string) string {
			return fmt.Sprintf(`{"name":%q,"code":%q,"active":true,"is_deleted":false,"supports_transfer":true,"currency":"NGN","type":"nuban"%s}`, name, code, extra)
		}
		switch q.Get("next") {
		case "":
			reply(w, 200, `{"status":true,"message":"Banks retrieved","data":[`+
				bank("Zenith Bank", "057", "")+`,`+bank("Access Bank", "044", "")+`,`+
				bank("Closed Bank", "999", `,"active":false`)+`,`+bank("Deleted Bank", "998", `,"is_deleted":true`)+`,`+
				bank("Pay Only", "997", `,"supports_transfer":false`)+`],"meta":{"next":"cGFnZTI=","previous":null,"perPage":100}}`)
		case "cGFnZTI=":
			reply(w, 200, `{"status":true,"message":"Banks retrieved","data":[`+
				bank("Guaranty Trust Bank", "058", "")+`,`+bank("Access Bank", "044", "")+`],"meta":{"next":null,"previous":"x","perPage":100}}`)
		default:
			t.Errorf("unexpected cursor %q", q.Get("next"))
		}
	})
	want := []contracts.Bank{{Name: "Access Bank", Code: "044"}, {Name: "Guaranty Trust Bank", Code: "058"}, {Name: "Zenith Bank", Code: "057"}}
	got, err := c.ListBanks(t.Context())
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ListBanks = %v, %v; want %v", got, err, want)
	}
	got[0].Name = "changed by the caller"
	if again, _ := c.ListBanks(t.Context()); again[0].Name != "Access Bank" || calls.Load() != 2 {
		t.Errorf("cached list: %v after %d calls", again, calls.Load())
	}
	clk.Advance(bankCacheTTL)
	if _, err := c.ListBanks(t.Context()); err != nil || calls.Load() != 4 {
		t.Errorf("refresh after the TTL: %v after %d calls", err, calls.Load())
	}
}

func TestListBanksFailures(t *testing.T) {
	t.Parallel()
	// Paystack down is "try again later"; an answer we can't read is ours
	// to look at.
	tests := []struct {
		name        string
		status      int
		body        string
		unavailable bool
	}{
		{"server error", 500, `{"status":false,"message":"oops"}`, true},
		{"status false", 200, `{"status":false,"message":"nope"}`, false},
		{"not json", 502, `<html>bad gateway</html>`, true},
		{"bad data", 200, `{"status":true,"data":{"not":"a list"}}`, false},
	}
	for _, tt := range tests {
		c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, tt.status, tt.body) })
		banks, err := c.ListBanks(t.Context())
		if err == nil || banks != nil || errors.Is(err, contracts.ErrProviderUnavailable) != tt.unavailable ||
			!tt.unavailable && contracts.KindOf(err) != nil {
			t.Errorf("%s: %v, %v", tt.name, banks, err)
		}
	}
	endless, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, `{"status":true,"data":[],"meta":{"next":"again"}}`)
	})
	if _, err := endless.ListBanks(t.Context()); err == nil || !strings.Contains(err.Error(), "pages") {
		t.Errorf("endless cursor: %v", err)
	}
}

func TestResolveAccount(t *testing.T) {
	t.Parallel()
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path != "/bank/resolve":
			t.Errorf("path %s", r.URL.Path)
		case q.Get("account_number") == "0022728151" && q.Get("bank_code") == "063":
			reply(w, 200, `{"status":true,"message":"Account number resolved","data":{"account_number":"0022728151","account_name":"WES GIBBONS"}}`)
		case q.Get("account_number") == "0000000000":
			reply(w, 422, `{"status":false,"message":"Could not resolve account name. Check parameters or try again.","type":"validation_error","code":"invalid_bank_code"}`)
		case q.Get("account_number") == "1111111111":
			reply(w, 401, `{"status":false,"message":"Invalid key"}`)
		case q.Get("account_number") == "2222222222":
			reply(w, 429, `{"status":false,"message":"slow down"}`)
		default:
			reply(w, 503, `{"status":false,"message":"down"}`)
		}
	})
	got, err := c.ResolveAccount(t.Context(), "0022728151", "063")
	if err != nil || got != (contracts.ResolvedAccount{AccountNumber: "0022728151", AccountName: "WES GIBBONS"}) {
		t.Fatalf("resolve: %+v, %v", got, err)
	}
	tests := []struct {
		account  string
		sentinel error
	}{
		{"0000000000", contracts.ErrAccountNotResolved},
		{"1111111111", nil},
		{"2222222222", contracts.ErrProviderUnavailable},
		{"3333333333", contracts.ErrProviderUnavailable},
	}
	for _, tt := range tests {
		_, err := c.ResolveAccount(t.Context(), tt.account, "058")
		if err == nil || (contracts.KindOf(err) != nil) != (tt.sentinel != nil) || (tt.sentinel != nil && !errors.Is(err, tt.sentinel)) {
			t.Errorf("%s: %v", tt.account, err)
		}
		if err != nil && strings.Contains(err.Error(), tt.account) {
			t.Errorf("%s: the error leaks the account number: %v", tt.account, err)
		}
	}
	if _, err := c.ResolveAccount(t.Context(), "", "058"); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("no account number: %v", err)
	}
}

func TestCreateRecipient(t *testing.T) {
	t.Parallel()
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/transferrecipient" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %s %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		var got map[string]string
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		want := map[string]string{"type": "nuban", "name": "Tolu Robert", "account_number": "01000000010", "bank_code": "058", "currency": "NGN", "description": "Rent"}
		switch got["account_number"] {
		case "9999999999":
			reply(w, 400, `{"status":false,"message":"Account number is invalid"}`)
			return
		case "0000000000":
			reply(w, 403, `{"status":false,"message":"Sorry, We can't make the transfer to this recipient at the moment","meta":{"nextStep":"Try again later"},"type":"api_error","code":"unknown"}`)
			return
		case "1111111111":
			reply(w, 401, `{"status":false,"message":"Invalid key"}`)
			return
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("body %s = %q, want %q", k, got[k], v)
			}
		}
		reply(w, 201, `{"status":true,"message":"Transfer recipient created successfully","data":{"active":true,"createdAt":"2021-11-05T11:27:53.131Z","currency":"NGN","domain":"test","id":20317609,"integration":463433,"name":"Tolu Robert","recipient_code":"RCP_m7ljkv8leesep7p","type":"nuban","updatedAt":"2021-11-05T11:27:53.131Z","is_deleted":false,"details":{"authorization_code":null,"account_number":"01000000010","account_name":"Tolu Robert","bank_code":"058","bank_name":"Guaranty Trust Bank"}}}`)
	})
	got, err := c.CreateRecipient(t.Context(), contracts.RecipientInput{Name: "Tolu Robert", AccountNumber: "01000000010", BankCode: "058", Description: "Rent"})
	want := contracts.Recipient{Code: "RCP_m7ljkv8leesep7p", AccountName: "Tolu Robert", AccountNumber: "01000000010", BankCode: "058", BankName: "Guaranty Trust Bank"}
	if err != nil || got != want {
		t.Fatalf("create: %+v, %v", got, err)
	}
	if _, err := c.CreateRecipient(t.Context(), contracts.RecipientInput{Name: "X", AccountNumber: "9999999999", BankCode: "058"}); !errors.Is(err, contracts.ErrAccountNotResolved) {
		t.Errorf("refused account: %v", err)
	}
	_, err = c.CreateRecipient(t.Context(), contracts.RecipientInput{Name: "Test", AccountNumber: "0000000000", BankCode: "057"})
	if !errors.Is(err, contracts.ErrRecipientRefused) || !strings.Contains(err.Error(), "can't make the transfer") {
		t.Errorf("refused recipient: %v", err)
	}
	// Our own key being refused is a server problem, not the user's account.
	_, err = c.CreateRecipient(t.Context(), contracts.RecipientInput{Name: "X", AccountNumber: "1111111111", BankCode: "058"})
	if err == nil || errors.Is(err, contracts.ErrRecipientRefused) || errors.Is(err, contracts.ErrAccountNotResolved) {
		t.Errorf("bad key: %v", err)
	}
	if _, err := c.CreateRecipient(t.Context(), contracts.RecipientInput{AccountNumber: "1", BankCode: "058"}); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("no name: %v", err)
	}
}

func TestMissingRecipientCodeIsAnError(t *testing.T) {
	t.Parallel()
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, `{"status":true,"data":{"name":"X","details":{}}}`)
	})
	if _, err := c.CreateRecipient(t.Context(), contracts.RecipientInput{Name: "X", AccountNumber: "1", BankCode: "058"}); err == nil {
		t.Error("accepted a recipient without a code")
	}
}

func TestTransportErrorsDontLeakTheQuery(t *testing.T) {
	t.Parallel()
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {})
	srv := httptest.NewServer(http.NotFoundHandler())
	c.baseURL = srv.URL
	srv.Close()
	_, err := c.ResolveAccount(t.Context(), "0123456789", "058")
	if err == nil || contracts.KindOf(err) != nil || strings.Contains(err.Error(), "0123456789") {
		t.Errorf("unreachable server: %v", err)
	}
}

func TestOpenDedicatedAccount(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var got map[string]string
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /customer":
			if got["email"] == "refused@example.com" {
				reply(w, 400, `{"status":false,"message":"Invalid email"}`)
				return
			}
			want := map[string]string{"email": "ada@example.com", "first_name": "Ada", "last_name": "Lovelace", "phone": "+2348012345678"}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("customer %s = %q, want %q", k, got[k], v)
				}
			}
			reply(w, 200, `{"status":true,"message":"Customer created","data":{"email":"ada@example.com","customer_code":"CUS_ez7aefryavegt88","id":424934421,"domain":"test"}}`)
		case "POST /dedicated_account":
			if got["customer"] != "CUS_ez7aefryavegt88" || got["preferred_bank"] != "test-bank" {
				t.Errorf("dedicated account body %v", got)
			}
			reply(w, 200, `{"status":true,"message":"NUBAN successfully created","data":{"bank":{"name":"Test Bank","id":24,"slug":"test-bank"},"account_name":"TEST-MANAGED-ACCOUNT","account_number":"1238602319","assigned":true,"currency":"NGN","active":true,"id":10364302,"customer":{"id":424934421,"customer_code":"CUS_ez7aefryavegt88"}}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	in := contracts.DedicatedAccountInput{Email: "ada@example.com", FirstName: "Ada", LastName: "Lovelace", Phone: "+2348012345678"}
	got, err := c.OpenDedicatedAccount(t.Context(), in)
	want := contracts.DedicatedAccount{CustomerCode: "CUS_ez7aefryavegt88", ProviderID: 10364302, AccountNumber: "1238602319",
		AccountName: "TEST-MANAGED-ACCOUNT", BankName: "Test Bank"}
	if err != nil || got != want {
		t.Fatalf("%+v, %v", got, err)
	}
	if calls.Load() != 2 {
		t.Errorf("%d calls", calls.Load())
	}
	refusedIn := in
	refusedIn.Email = "refused@example.com"
	if _, err := c.OpenDedicatedAccount(t.Context(), refusedIn); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("refused customer: %v", err)
	}
	for _, bad := range []contracts.DedicatedAccountInput{{FirstName: "A", LastName: "B", Phone: "+1"}, {Email: "a@b.c", LastName: "B", Phone: "+1"},
		{Email: "a@b.c", FirstName: "A", Phone: "+1"}, {Email: "a@b.c", FirstName: "A", LastName: "B"}} {
		before := calls.Load()
		if _, err := c.OpenDedicatedAccount(t.Context(), bad); !errors.Is(err, contracts.ErrInvalidInput) || calls.Load() != before {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestOpenDedicatedAccountFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		customer  string
		dedicated string
		status    int
		permanent bool
	}{
		{"server error is retryable", `{"status":true,"data":{"customer_code":"CUS_1"}}`, `{"status":false,"message":"Try again later"}`, 500, false},
		{"rate limit is retryable", `{"status":true,"data":{"customer_code":"CUS_1"}}`, `{"status":false,"message":"slow down"}`, 429, false},
		{"bank not available is refused", `{"status":true,"data":{"customer_code":"CUS_1"}}`, `{"status":false,"message":"test-bank is not available in test mode","type":"api_error","code":"unknown"}`, 400, true},
		{"no customer code", `{"status":true,"data":{}}`, ``, 200, false},
		{"no account number", `{"status":true,"data":{"customer_code":"CUS_1"}}`, `{"status":true,"data":{"id":1}}`, 200, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/customer" {
					reply(w, 200, tt.customer)
					return
				}
				reply(w, tt.status, tt.dedicated)
			})
			_, err := c.OpenDedicatedAccount(t.Context(), contracts.DedicatedAccountInput{Email: "a@b.c", FirstName: "A", LastName: "B", Phone: "+2348012345678"})
			if err == nil || errors.Is(err, contracts.ErrInvalidInput) != tt.permanent || contracts.KindOf(err) != nil && !tt.permanent {
				t.Errorf("%v", err)
			}
			if strings.Contains(err.Error(), "+2348012345678") || strings.Contains(err.Error(), "a@b.c") {
				t.Errorf("error leaks request data: %v", err)
			}
		})
	}
}

func TestDeactivateDedicatedAccount(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		status int
		body   string
		want   error // nil, ErrInvalidInput, or errAny for a retryable error
	}{
		{"unassigned", 200, `{"status":true,"message":"Managed Account Successfully Unassigned","data":{"account_number":"1238602986","assigned":false,"active":true,"id":10364430}}`, nil},
		{"still assigned", 200, `{"status":true,"data":{"assigned":true,"id":10364430}}`, errAny},
		{"another account", 200, `{"status":true,"data":{"assigned":false,"id":1}}`, errAny},
		{"refused", 400, `{"status":false,"message":"Dedicated account not found","type":"validation_error","code":"invalid_params"}`, contracts.ErrInvalidInput},
		{"server error is retryable", 500, `{"status":false,"message":"Try again later"}`, errAny},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete || r.URL.Path != "/dedicated_account/10364430" || r.ContentLength > 0 {
					t.Errorf("%s %s (%d bytes)", r.Method, r.URL.Path, r.ContentLength)
				}
				reply(w, tt.status, tt.body)
			})
			err := c.DeactivateDedicatedAccount(t.Context(), 10364430)
			switch {
			case tt.want == nil && err != nil:
				t.Errorf("err = %v", err)
			case tt.want == errAny && (err == nil || errors.Is(err, contracts.ErrInvalidInput)):
				t.Errorf("err = %v, want a retryable error", err)
			case tt.want == contracts.ErrInvalidInput && !errors.Is(err, contracts.ErrInvalidInput):
				t.Errorf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
	c, _ := newClient(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("called %s", r.URL.Path) })
	if err := c.DeactivateDedicatedAccount(t.Context(), 0); !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("no id: %v", err)
	}
}

var errAny = errors.New("any retryable error")

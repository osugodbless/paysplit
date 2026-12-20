package beneficiary

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// The provider being busy answers 503 provider_unavailable on every
// beneficiary route that calls it, and saves nothing.
func TestProviderUnavailable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	busy := fmt.Errorf("%w: paystack: HTTP 429: Test mode daily limit of 3 live bank resolves exceeded", contracts.ErrProviderUnavailable)
	p := user()
	refused := 0
	for _, op := range []string{"ListBanks", "ResolveAccount", "CreateRecipient"} {
		e.payments.Fail = func(got string) error {
			if got == op {
				return busy
			}
			return nil
		}
		for _, call := range []struct{ method, path, body string }{
			{http.MethodGet, "/v1/banks", ""},
			{http.MethodPost, "/v1/beneficiaries/resolve", `{"bank_code": "044", "account_number": "` + adaAccount + `"}`},
			{http.MethodPost, "/v1/beneficiaries", `{"name": "Mum", "category": "family", "bank_code": "044", "account_number": "` + adaAccount + `"}`},
		} {
			rec := e.send(p, call.method, call.path, call.body)
			if rec.Code == http.StatusOK || rec.Code == http.StatusCreated {
				continue // this route doesn't reach the failing call
			}
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			refused++
			if rec.Code != http.StatusServiceUnavailable || body.Error.Code != "provider_unavailable" {
				t.Errorf("%s failing, %s %s: %d %q", op, call.method, call.path, rec.Code, body.Error.Code)
			}
		}
	}
	// Banks failing stops all three routes, resolve failing two, the
	// recipient failing one.
	if refused != 6 {
		t.Errorf("%d refused calls, want 6", refused)
	}
	if list, _ := e.svc.List(t.Context(), p); len(list) != 0 || len(e.auditor.Events()) != 0 {
		t.Errorf("saved while the provider was down: %v", list)
	}
}

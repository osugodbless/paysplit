package beneficiary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// An account the provider resolves but won't pay is refused with 422
// recipient_refused, nothing is saved, and the provider's reason is logged
// for whoever runs the service, never shown to the user.
func TestRefusedRecipient(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var logs bytes.Buffer
	e.svc.log = slog.New(slog.NewTextHandler(&logs, nil))
	e.payments.Fail = func(op string) error {
		if op == "CreateRecipient" {
			return fmt.Errorf("%w: paystack: POST /transferrecipient: HTTP 403 unknown: Sorry, We can't make the transfer to this recipient at the moment",
				contracts.ErrRecipientRefused)
		}
		return nil
	}
	p := user()
	rec := e.send(p, http.MethodPost, "/v1/beneficiaries", `{"name": "Mum", "category": "family", "bank_code": "044", "account_number": "`+adaAccount+`"}`)
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusUnprocessableEntity || body.Error.Code != "recipient_refused" || strings.Contains(body.Error.Message, "Sorry") {
		t.Errorf("%d %+v", rec.Code, body.Error)
	}
	if list, _ := e.svc.List(t.Context(), p); len(list) != 0 || len(e.auditor.Events()) != 0 {
		t.Errorf("a refused account was saved: %v", list)
	}
	out := logs.String()
	if !strings.Contains(out, "refused a transfer recipient") || !strings.Contains(out, "can't make the transfer") ||
		strings.Contains(out, adaAccount) {
		t.Errorf("log: %s", out)
	}
}

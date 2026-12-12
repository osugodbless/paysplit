package paystack

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// paid is a charge.success transaction, shaped like the event sample.
const paid = `{"status":true,"message":"Verification successful","data":{"id":302961,"domain":"test","status":"success",
"reference":"ref/1 2","amount":50000000,"gateway_response":"Approved","paid_at":"2026-12-12T09:10:19.000Z",
"channel":"dedicated_nuban","currency":"NGN","customer":{"id":68324,"email":"ada@example.com","customer_code":"CUS_qo38as2hpsgk2r0"}}}`

func TestVerifyTransaction(t *testing.T) {
	t.Parallel()
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.EscapedPath() != "/transaction/verify/ref%2F1%202" || r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("request %s %s", r.Method, r.URL.EscapedPath())
		}
		reply(w, 200, paid)
	})
	got, err := c.VerifyTransaction(t.Context(), "ref/1 2")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 12, 9, 10, 19, 0, time.UTC)
	want := contracts.Transaction{Reference: "ref/1 2", ProviderID: 302961, Status: "success", Amount: 50000000, Currency: "NGN",
		Channel: "dedicated_nuban", CustomerCode: "CUS_qo38as2hpsgk2r0", PaidAt: &at}
	if got.PaidAt == nil || !got.PaidAt.Equal(at) {
		t.Fatalf("paid at %v", got.PaidAt)
	}
	got.PaidAt = &at
	if got != want {
		t.Errorf("got %+v", got)
	}
}

func TestVerifyTransactionFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		reference string
		status    int
		body      string
		want      error // nil: retryable, no contracts kind
	}{
		{"not found", "ref1", 400, `{"status":false,"message":"Transaction reference not found.","type":"validation_error","code":"transaction_not_found"}`, contracts.ErrPaymentNotFound},
		{"not found with 404", "ref1", 404, `{"status":false,"message":"Transaction reference not found.","code":"transaction_not_found"}`, contracts.ErrPaymentNotFound},
		{"server error", "ref1", 500, `{"status":false,"message":"Try again"}`, nil},
		{"rate limited", "ref1", 429, `{"status":false,"message":"slow down"}`, nil},
		{"another reference", "ref1", 200, `{"status":true,"data":{"reference":"ref2","status":"success","amount":1}}`, nil},
		{"bad json", "ref1", 200, `{"status":true,"data":[1]}`, nil},
		{"empty reference", "", 200, paid, contracts.ErrInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, tt.status, tt.body) })
			_, err := c.VerifyTransaction(t.Context(), tt.reference)
			if err == nil {
				t.Fatal("no error")
			}
			if tt.want == nil && contracts.KindOf(err) != nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("%v", err)
			}
		})
	}
}

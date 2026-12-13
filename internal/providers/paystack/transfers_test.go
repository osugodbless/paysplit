package paystack

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// queued is Paystack's answer to an accepted transfer, shaped like its sample.
const queued = `{"status":true,"message":"Transfer has been queued","data":{"domain":"test","amount":500000,"currency":"NGN",
"reference":"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1","source":"balance","reason":"Monthly upkeep","status":"success",
"failures":null,"transfer_code":"TRF_v5tip3zx8nna9o78","id":860703114,"recipient":56824902}}`

var transferIn = contracts.TransferInput{Reference: "0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1", RecipientCode: "RCP_gd9vgag7n5lr5ix",
	Amount: 500000, Reason: "Monthly upkeep"}

func TestInitiateTransfer(t *testing.T) {
	t.Parallel()
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/transfer" || r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		want := map[string]any{"source": "balance", "amount": 500000.0, "recipient": "RCP_gd9vgag7n5lr5ix",
			"reference": transferIn.Reference, "reason": "Monthly upkeep", "currency": "NGN"}
		if len(body) != len(want) {
			t.Errorf("body %v", body)
		}
		for k, v := range want {
			if body[k] != v {
				t.Errorf("%s = %v, want %v", k, body[k], v)
			}
		}
		reply(w, 200, queued)
	})
	got, err := c.InitiateTransfer(t.Context(), transferIn)
	if err != nil {
		t.Fatal(err)
	}
	want := contracts.TransferResult{Reference: transferIn.Reference, TransferCode: "TRF_v5tip3zx8nna9o78", Status: "success", Amount: 500000}
	if got != want {
		t.Errorf("got %+v", got)
	}
}

func TestInitiateTransferFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		in       contracts.TransferInput
		status   int
		body     string
		rejected bool // false: the outcome is unknown, no contracts kind
	}{
		{"invalid recipient", transferIn, 400, `{"status":false,"message":"Recipient specified is invalid","type":"validation_error","code":"invalid_transfer_recipient"}`, true},
		{"unauthorized", transferIn, 401, `{"status":false,"message":"Invalid key"}`, true},
		{"rate limited", transferIn, 429, `{"status":false,"message":"slow down"}`, false},
		{"server error", transferIn, 500, `{"status":false,"message":"Try again"}`, false},
		{"status false with 200", transferIn, 200, `{"status":false,"message":"Something went wrong"}`, false},
		{"another reference", transferIn, 200, `{"status":true,"data":{"reference":"other","transfer_code":"TRF_1","amount":500000}}`, false},
		{"another amount", transferIn, 200, `{"status":true,"data":{"reference":"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1","transfer_code":"TRF_1","amount":1}}`, false},
		{"no transfer code", transferIn, 200, `{"status":true,"data":{"reference":"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5ea1","amount":500000}}`, false},
		{"bad json", transferIn, 200, `{"status":true,"data":[1]}`, false},
		{"zero amount", contracts.TransferInput{Reference: "r", RecipientCode: "RCP_1"}, 200, queued, true},
		{"no recipient", contracts.TransferInput{Reference: "r", Amount: 1}, 200, queued, true},
		{"no reference", contracts.TransferInput{RecipientCode: "RCP_1", Amount: 1}, 200, queued, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, tt.status, tt.body) })
			_, err := c.InitiateTransfer(t.Context(), tt.in)
			if err == nil {
				t.Fatal("no error")
			}
			if got := errors.Is(err, contracts.ErrTransferRejected); got != tt.rejected {
				t.Errorf("rejected = %v: %v", got, err)
			}
			if !tt.rejected && contracts.KindOf(err) != nil {
				t.Errorf("an unknown outcome has a contracts kind: %v", err)
			}
		})
	}
}

// retrieved is Paystack's answer for a known transfer, shaped like its sample.
const retrieved = `{"status":true,"message":"Transfer retrieved","data":{"amount":500000,"currency":"NGN","domain":"test",
"failures":null,"id":860670817,"reason":"Monthly upkeep","reference":"ref/1 2","source":"balance","status":"reversed",
"transfer_code":"TRF_8opchtrhtjlfz90n","recipient":{"recipient_code":"RCP_gd9vgag7n5lr5ix","type":"nuban",
"details":{"account_number":"9876543210","bank_code":"044","bank_name":"Access Bank"}},"fee_charged":1000}}`

func TestVerifyTransfer(t *testing.T) {
	t.Parallel()
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.EscapedPath() != "/transfer/verify/ref%2F1%202" || r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("request %s %s", r.Method, r.URL.EscapedPath())
		}
		reply(w, 200, retrieved)
	})
	got, err := c.VerifyTransfer(t.Context(), "ref/1 2")
	if err != nil {
		t.Fatal(err)
	}
	want := contracts.TransferResult{Reference: "ref/1 2", TransferCode: "TRF_8opchtrhtjlfz90n", Status: "reversed", Amount: 500000}
	if got != want {
		t.Errorf("got %+v", got)
	}
}

func TestVerifyTransferFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		reference string
		status    int
		body      string
		want      error // nil: retryable, no contracts kind
	}{
		{"not found", "ref1", 404, `{"status":false,"message":"Transfer not found"}`, contracts.ErrTransferNotFound},
		{"server error", "ref1", 500, `{"status":false,"message":"Try again"}`, nil},
		{"rate limited", "ref1", 429, `{"status":false,"message":"slow down"}`, nil},
		{"another reference", "ref1", 200, `{"status":true,"data":{"reference":"ref2","status":"success","amount":1}}`, nil},
		{"bad json", "ref1", 200, `{"status":true,"data":[1]}`, nil},
		{"empty reference", "", 200, retrieved, contracts.ErrInvalidInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, tt.status, tt.body) })
			_, err := c.VerifyTransfer(t.Context(), tt.reference)
			if err == nil {
				t.Fatal("no error")
			}
			if tt.want == nil && contracts.KindOf(err) != nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("%v", err)
			}
		})
	}
}

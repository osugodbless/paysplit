package paystack

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func chargeReply(ref, status string) string {
	return `{"status":true,"message":"Charge attempted","data":{"reference":"` + ref + `","status":"` + status + `"}}`
}

func TestChargeTestPayin(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var calls []string
	var bodies []map[string]any
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		bodies = append(bodies, body)
		n := len(calls)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Error("no key")
		}
		// As in test mode: OTP, OTP again, then paid.
		status := map[int]string{1: "send_otp", 2: "send_otp", 3: "success"}[n]
		reply(w, 200, chargeReply("payin-1", status))
	})
	got, err := c.ChargeTestPayin(t.Context(), contracts.TestPayinInput{Email: "ada@example.com", Amount: 50000000, Reference: "payin-1"})
	if err != nil || got != (contracts.TestPayinResult{Reference: "payin-1", Status: "success"}) {
		t.Fatalf("%+v %v", got, err)
	}
	want := []string{"POST /charge", "POST /charge/submit_otp", "POST /charge/submit_otp"}
	if len(calls) != len(want) {
		t.Fatalf("calls %v", calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call %d = %s, want %s", i, calls[i], want[i])
		}
	}
	first := bodies[0]
	bank, _ := first["bank"].(map[string]any)
	if first["email"] != "ada@example.com" || first["amount"] != float64(50000000) || first["reference"] != "payin-1" ||
		bank["code"] != testBankCode || bank["account_number"] != testAccountNumber || first["birthday"] != testBirthday {
		t.Errorf("charge body %v", first)
	}
	if bodies[1]["otp"] != testOTP || bodies[1]["reference"] != "payin-1" {
		t.Errorf("otp body %v", bodies[1])
	}
}

func TestChargeTestPayinStopsAskingForOTPs(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	n := 0
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		reply(w, 200, chargeReply("payin-1", "send_otp"))
	})
	got, err := c.ChargeTestPayin(t.Context(), contracts.TestPayinInput{Email: "a@b.co", Amount: 100, Reference: "payin-1"})
	if err != nil || got.Status != "send_otp" || n != 1+maxOTPRounds {
		t.Errorf("%+v %v after %d calls", got, err, n)
	}
}

func TestChargeTestPayinFailures(t *testing.T) {
	t.Parallel()
	ok := contracts.TestPayinInput{Email: "a@b.co", Amount: 100, Reference: "payin-1"}
	for _, tt := range []struct {
		name   string
		in     contracts.TestPayinInput
		status int
		body   string
		want   error // nil: outcome unknown, no contracts kind
	}{
		{"refused", ok, 400, `{"status":false,"message":"Invalid amount","type":"validation_error","code":"invalid_params"}`, contracts.ErrBusinessRule},
		{"server error", ok, 500, `{"status":false,"message":"Try again"}`, nil},
		{"rate limited", ok, 429, `{"status":false,"message":"slow down"}`, nil},
		{"another reference", ok, 200, chargeReply("payin-2", "success"), nil},
		{"no status", ok, 200, chargeReply("payin-1", ""), nil},
		{"bad json", ok, 200, `{"status":true,"data":[1]}`, nil},
		{"no email", contracts.TestPayinInput{Amount: 100, Reference: "r"}, 200, "", contracts.ErrInvalidInput},
		{"no amount", contracts.TestPayinInput{Email: "a@b.co", Reference: "r"}, 200, "", contracts.ErrInvalidInput},
		{"no reference", contracts.TestPayinInput{Email: "a@b.co", Amount: 1}, 200, "", contracts.ErrInvalidInput},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, tt.status, tt.body) })
			_, err := c.ChargeTestPayin(t.Context(), tt.in)
			if err == nil {
				t.Fatal("no error")
			}
			if tt.want == nil && contracts.KindOf(err) != nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("%v", err)
			}
		})
	}
}

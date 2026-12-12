package paystack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	chargeEndpoint    = "/charge"
	submitOTPEndpoint = "/charge/submit_otp"

	// Paystack's test bank account and its fixed test birthday and OTP.
	testBankCode      = "057"
	testAccountNumber = "0000000000"
	testBirthday      = "1995-12-23"
	testOTP           = "123456"
	// The test bank asks for an OTP twice; stop asking after this many.
	maxOTPRounds = 3
)

type chargeData struct {
	Reference string `json:"reference"`
	Status    string `json:"status"`
}

// ChargeTestPayin charges the customer with this email from Paystack's test
// bank account and answers the test OTP until the charge settles. Paystack
// then sends charge.success, as for a real salary payment. A request
// Paystack refuses outright is ErrBusinessRule; any other error leaves the
// outcome unknown.
func (c *Client) ChargeTestPayin(ctx context.Context, in contracts.TestPayinInput) (contracts.TestPayinResult, error) {
	if in.Email == "" || in.Amount <= 0 || in.Reference == "" || len(in.Reference) > 100 {
		return contracts.TestPayinResult{}, fmt.Errorf("paystack: test charge: %w", contracts.ErrInvalidInput)
	}
	d, err := c.charge(ctx, chargeEndpoint, map[string]any{
		"email": in.Email, "amount": in.Amount, "reference": in.Reference, "birthday": testBirthday,
		"bank": map[string]string{"code": testBankCode, "account_number": testAccountNumber},
	}, in.Reference)
	for round := 0; err == nil && d.Status == "send_otp" && round < maxOTPRounds; round++ {
		d, err = c.charge(ctx, submitOTPEndpoint, map[string]string{"otp": testOTP, "reference": in.Reference}, in.Reference)
	}
	if err != nil {
		return contracts.TestPayinResult{}, err
	}
	return contracts.TestPayinResult{Reference: d.Reference, Status: d.Status}, nil
}

func (c *Client) charge(ctx context.Context, endpoint string, body any, reference string) (chargeData, error) {
	env, err := c.do(ctx, "POST", endpoint, nil, body)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.permanent() {
			return chargeData{}, fmt.Errorf("%w: %w", contracts.ErrBusinessRule, err)
		}
		return chargeData{}, err
	}
	var d chargeData
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return chargeData{}, fmt.Errorf("paystack: POST %s: decode: %w", endpoint, err)
	}
	if d.Reference != reference || d.Status == "" {
		return chargeData{}, fmt.Errorf("paystack: POST %s: the response is for another charge", endpoint)
	}
	return d, nil
}

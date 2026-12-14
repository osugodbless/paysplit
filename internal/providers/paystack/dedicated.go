package paystack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// deactivateEndpoint takes the dedicated account's integer id.
const deactivateEndpoint = "/dedicated_account/{id}"

// testBank is the only dedicated account provider Paystack offers in test
// mode; the providers it lists for live mode are refused there.
const testBank = "test-bank"

type customerRequest struct {
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Phone     string `json:"phone"`
}

type customerData struct {
	CustomerCode string `json:"customer_code"`
}

type dedicatedRequest struct {
	Customer      string `json:"customer"`
	PreferredBank string `json:"preferred_bank"`
}

type dedicatedData struct {
	ID            int64  `json:"id"`
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
	Bank          struct {
		Name string `json:"name"`
	} `json:"bank"`
	Customer struct {
		CustomerCode string `json:"customer_code"`
	} `json:"customer"`
}

// OpenDedicatedAccount creates (or finds, by email) the Paystack customer,
// then creates (or finds) the customer's dedicated account at the test
// bank. Paystack refusing either request is ErrInvalidInput; anything
// else may pass on retry.
func (c *Client) OpenDedicatedAccount(ctx context.Context, in contracts.DedicatedAccountInput) (contracts.DedicatedAccount, error) {
	if in.Email == "" || in.FirstName == "" || in.LastName == "" || in.Phone == "" {
		return contracts.DedicatedAccount{}, fmt.Errorf("paystack: open dedicated account: %w: email, names and phone are required", contracts.ErrInvalidInput)
	}
	env, err := c.do(ctx, "POST", "/customer", nil, customerRequest(in))
	if err != nil {
		return contracts.DedicatedAccount{}, refused(err)
	}
	var cust customerData
	if err := json.Unmarshal(env.Data, &cust); err != nil {
		return contracts.DedicatedAccount{}, fmt.Errorf("paystack: POST /customer: decode: %w", err)
	}
	if cust.CustomerCode == "" {
		return contracts.DedicatedAccount{}, errors.New("paystack: POST /customer: no customer code in the response")
	}
	env, err = c.do(ctx, "POST", "/dedicated_account", nil, dedicatedRequest{Customer: cust.CustomerCode, PreferredBank: testBank})
	if err != nil {
		return contracts.DedicatedAccount{}, refused(err)
	}
	var d dedicatedData
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return contracts.DedicatedAccount{}, fmt.Errorf("paystack: POST /dedicated_account: decode: %w", err)
	}
	if d.AccountNumber == "" || d.ID == 0 {
		return contracts.DedicatedAccount{}, errors.New("paystack: POST /dedicated_account: no account in the response")
	}
	code := d.Customer.CustomerCode
	if code == "" {
		code = cust.CustomerCode
	}
	return contracts.DedicatedAccount{CustomerCode: code, ProviderID: d.ID, AccountNumber: d.AccountNumber,
		AccountName: d.AccountName, BankName: d.Bank.Name}, nil
}

// refused marks a request Paystack refused for good (a 4xx other than 429
// and the auth failures, which are configuration problems) as invalid
// input.
func refused(err error) error {
	var ae *apiError
	if errors.As(err, &ae) && ae.permanent() && ae.status != 401 && ae.status != 403 {
		return fmt.Errorf("%w: %w", contracts.ErrInvalidInput, err)
	}
	return err
}

type deactivatedData struct {
	ID       int64 `json:"id"`
	Assigned bool  `json:"assigned"`
}

// DeactivateDedicatedAccount unassigns the dedicated account from its
// customer. Paystack refusing the request is ErrInvalidInput; anything else
// may pass on retry.
func (c *Client) DeactivateDedicatedAccount(ctx context.Context, providerID int64) error {
	if providerID <= 0 {
		return fmt.Errorf("paystack: deactivate dedicated account: %w: a provider id is required", contracts.ErrInvalidInput)
	}
	env, err := c.call(ctx, "DELETE", deactivateEndpoint, "/dedicated_account/"+strconv.FormatInt(providerID, 10), nil, nil)
	if err != nil {
		return refused(err)
	}
	var d deactivatedData
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return fmt.Errorf("paystack: DELETE %s: decode: %w", deactivateEndpoint, err)
	}
	if d.ID != providerID || d.Assigned {
		return fmt.Errorf("paystack: DELETE %s: account %d is still assigned", deactivateEndpoint, d.ID)
	}
	return nil
}

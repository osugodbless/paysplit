package paystack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type resolveData struct {
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
}

// ResolveAccount asks the bank for the name on an account. Paystack
// refusing the lookup (a 4xx other than 429) means the account can't be
// resolved, which is ErrAccountNotResolved.
func (c *Client) ResolveAccount(ctx context.Context, accountNumber, bankCode string) (contracts.ResolvedAccount, error) {
	if accountNumber == "" || bankCode == "" {
		return contracts.ResolvedAccount{}, fmt.Errorf("paystack: resolve: %w: account number and bank code are required", contracts.ErrInvalidInput)
	}
	env, err := c.do(ctx, "GET", "/bank/resolve", url.Values{"account_number": {accountNumber}, "bank_code": {bankCode}}, nil)
	var ae *apiError
	if errors.As(err, &ae) && ae.permanent() && ae.status != 401 && ae.status != 403 {
		return contracts.ResolvedAccount{}, fmt.Errorf("%w: %w", contracts.ErrAccountNotResolved, err)
	}
	if err != nil {
		return contracts.ResolvedAccount{}, unavailable(err)
	}
	var d resolveData
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return contracts.ResolvedAccount{}, fmt.Errorf("paystack: GET /bank/resolve: decode: %w", err)
	}
	if d.AccountName == "" {
		return contracts.ResolvedAccount{}, contracts.ErrAccountNotResolved
	}
	return contracts.ResolvedAccount{AccountNumber: d.AccountNumber, AccountName: d.AccountName}, nil
}

type recipientRequest struct {
	Type          string `json:"type"`
	Name          string `json:"name"`
	AccountNumber string `json:"account_number"`
	BankCode      string `json:"bank_code"`
	Currency      string `json:"currency"`
	Description   string `json:"description,omitempty"`
}

type recipientData struct {
	RecipientCode string `json:"recipient_code"`
	Name          string `json:"name"`
	Details       struct {
		AccountNumber string `json:"account_number"`
		AccountName   string `json:"account_name"`
		BankCode      string `json:"bank_code"`
		BankName      string `json:"bank_name"`
	} `json:"details"`
}

// CreateRecipient registers a NUBAN account for NGN transfers. Paystack
// returns the existing recipient for an account it already knows.
func (c *Client) CreateRecipient(ctx context.Context, in contracts.RecipientInput) (contracts.Recipient, error) {
	if in.Name == "" || in.AccountNumber == "" || in.BankCode == "" {
		return contracts.Recipient{}, fmt.Errorf("paystack: create recipient: %w: name, account number and bank code are required", contracts.ErrInvalidInput)
	}
	env, err := c.do(ctx, "POST", "/transferrecipient", nil, recipientRequest{
		Type: "nuban", Name: in.Name, AccountNumber: in.AccountNumber, BankCode: in.BankCode, Currency: "NGN", Description: in.Description,
	})
	var ae *apiError
	switch {
	case errors.As(err, &ae) && ae.status == http.StatusForbidden:
		// Paystack's answer when it won't pay an account it resolves, such
		// as the test-mode account 057/0000000000.
		return contracts.Recipient{}, fmt.Errorf("%w: %w", contracts.ErrRecipientRefused, err)
	case errors.As(err, &ae) && ae.permanent() && ae.status != http.StatusUnauthorized:
		return contracts.Recipient{}, fmt.Errorf("%w: %w", contracts.ErrAccountNotResolved, err)
	}
	if err != nil {
		return contracts.Recipient{}, unavailable(err)
	}
	var d recipientData
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return contracts.Recipient{}, fmt.Errorf("paystack: POST /transferrecipient: decode: %w", err)
	}
	if d.RecipientCode == "" {
		return contracts.Recipient{}, errors.New("paystack: POST /transferrecipient: no recipient_code in the response")
	}
	name := d.Details.AccountName
	if name == "" {
		name = d.Name
	}
	return contracts.Recipient{Code: d.RecipientCode, AccountName: name, AccountNumber: d.Details.AccountNumber,
		BankCode: d.Details.BankCode, BankName: d.Details.BankName}, nil
}

package paystack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const verifyEndpoint = "/transaction/verify/{reference}"

type transactionData struct {
	ID        int64      `json:"id"`
	Status    string     `json:"status"`
	Reference string     `json:"reference"`
	Amount    int64      `json:"amount"`
	Currency  string     `json:"currency"`
	Channel   string     `json:"channel"`
	PaidAt    *time.Time `json:"paid_at"`
	Customer  struct {
		CustomerCode string `json:"customer_code"`
	} `json:"customer"`
}

// VerifyTransaction fetches the payment with this reference. An unknown
// reference is ErrPaymentNotFound.
func (c *Client) VerifyTransaction(ctx context.Context, reference string) (contracts.Transaction, error) {
	if reference == "" || len(reference) > 100 {
		return contracts.Transaction{}, fmt.Errorf("paystack: verify transaction: %w: bad reference", contracts.ErrInvalidInput)
	}
	env, err := c.call(ctx, "GET", verifyEndpoint, "/transaction/verify/"+url.PathEscape(reference), nil, nil)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.code == "transaction_not_found" {
			return contracts.Transaction{}, fmt.Errorf("%w: %w", contracts.ErrPaymentNotFound, err)
		}
		return contracts.Transaction{}, err
	}
	var d transactionData
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return contracts.Transaction{}, fmt.Errorf("paystack: GET %s: decode: %w", verifyEndpoint, err)
	}
	if d.Reference != reference {
		return contracts.Transaction{}, fmt.Errorf("paystack: GET %s: the response is for another reference", verifyEndpoint)
	}
	return contracts.Transaction{Reference: d.Reference, ProviderID: d.ID, Status: d.Status, Amount: d.Amount,
		Currency: d.Currency, Channel: d.Channel, CustomerCode: d.Customer.CustomerCode, PaidAt: d.PaidAt}, nil
}

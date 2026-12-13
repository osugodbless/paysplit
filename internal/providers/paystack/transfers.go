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

const (
	transferEndpoint       = "/transfer"
	verifyTransferEndpoint = "/transfer/verify/{reference}"
)

var (
	_ contracts.TransferSender   = (*Client)(nil)
	_ contracts.TransferVerifier = (*Client)(nil)
)

type transferRequest struct {
	Source    string `json:"source"`
	Amount    int64  `json:"amount"`
	Recipient string `json:"recipient"`
	Reference string `json:"reference"`
	Reason    string `json:"reason,omitempty"`
	Currency  string `json:"currency"`
}

type transferData struct {
	Reference    string `json:"reference"`
	TransferCode string `json:"transfer_code"`
	Status       string `json:"status"`
	Amount       int64  `json:"amount"`
	Currency     string `json:"currency"`
}

// InitiateTransfer sends amount kobo in NGN from the balance to the
// recipient. A 4xx answer (other than 429) is ErrTransferRejected: Paystack
// refused the request, so nothing was sent. Any other failure, a timeout
// included, may have sent it and is returned without a contracts kind.
func (c *Client) InitiateTransfer(ctx context.Context, in contracts.TransferInput) (contracts.TransferResult, error) {
	if in.Amount <= 0 || in.RecipientCode == "" || in.Reference == "" || len(in.Reference) > 100 {
		return contracts.TransferResult{}, fmt.Errorf("paystack: POST %s: %w: bad transfer request", transferEndpoint, contracts.ErrTransferRejected)
	}
	env, err := c.do(ctx, "POST", transferEndpoint, nil, transferRequest{Source: "balance", Amount: in.Amount,
		Recipient: in.RecipientCode, Reference: in.Reference, Reason: in.Reason, Currency: "NGN"})
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.permanent() {
			return contracts.TransferResult{}, fmt.Errorf("%w: %w", contracts.ErrTransferRejected, err)
		}
		return contracts.TransferResult{}, err
	}
	var d transferData
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return contracts.TransferResult{}, fmt.Errorf("paystack: POST %s: decode: %w", transferEndpoint, err)
	}
	if d.Reference != in.Reference || d.Amount != in.Amount || d.TransferCode == "" {
		return contracts.TransferResult{}, fmt.Errorf("paystack: POST %s: the response is not for this transfer", transferEndpoint)
	}
	return contracts.TransferResult{Reference: d.Reference, TransferCode: d.TransferCode, Status: d.Status, Amount: d.Amount}, nil
}

// VerifyTransfer fetches the transfer with this reference. An unknown
// reference is ErrTransferNotFound.
func (c *Client) VerifyTransfer(ctx context.Context, reference string) (contracts.TransferResult, error) {
	if reference == "" || len(reference) > 100 {
		return contracts.TransferResult{}, fmt.Errorf("paystack: verify transfer: %w: bad reference", contracts.ErrInvalidInput)
	}
	env, err := c.call(ctx, "GET", verifyTransferEndpoint, "/transfer/verify/"+url.PathEscape(reference), nil, nil)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == http.StatusNotFound {
			return contracts.TransferResult{}, fmt.Errorf("%w: %w", contracts.ErrTransferNotFound, err)
		}
		return contracts.TransferResult{}, err
	}
	var d transferData
	if err := json.Unmarshal(env.Data, &d); err != nil {
		return contracts.TransferResult{}, fmt.Errorf("paystack: GET %s: decode: %w", verifyTransferEndpoint, err)
	}
	if d.Reference != reference {
		return contracts.TransferResult{}, fmt.Errorf("paystack: GET %s: the response is for another reference", verifyTransferEndpoint)
	}
	return contracts.TransferResult{Reference: d.Reference, TransferCode: d.TransferCode, Status: d.Status, Amount: d.Amount}, nil
}

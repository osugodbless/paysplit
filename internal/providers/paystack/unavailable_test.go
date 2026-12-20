package paystack

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Paystack limiting or failing a call a person waits on is
// ErrProviderUnavailable (503 to the client), keeping Paystack's reason for
// the log. The same answer to a background call stays unclassified, so its
// worker retries instead of giving up.
func TestProviderUnavailable(t *testing.T) {
	t.Parallel()
	answers := map[string]struct {
		status int
		body   string
	}{
		"daily limit": {http.StatusTooManyRequests, `{"status":false,"message":"Test mode daily limit of 3 live bank resolves exceeded. Use test bank codes 001 or upgrade to live mode.","meta":{"nextStep":"Try again later"},"type":"api_error","code":"unknown"}`},
		"outage":      {http.StatusServiceUnavailable, `{"status":false,"message":"Service unavailable"}`},
	}
	userFacing := map[string]func(*Client) error{
		"list banks": func(c *Client) error { _, err := c.ListBanks(t.Context()); return err },
		"resolve": func(c *Client) error {
			_, err := c.ResolveAccount(t.Context(), "1000000001", "057")
			return err
		},
		"create recipient": func(c *Client) error {
			_, err := c.CreateRecipient(t.Context(), contracts.RecipientInput{Name: "QA", AccountNumber: "1000000001", BankCode: "057"})
			return err
		},
	}
	background := map[string]func(*Client) error{
		"verify transfer": func(c *Client) error { _, err := c.VerifyTransfer(t.Context(), "ref-1"); return err },
		"initiate transfer": func(c *Client) error {
			_, err := c.InitiateTransfer(context.WithoutCancel(t.Context()), contracts.TransferInput{Amount: 100,
				RecipientCode: "RCP_x", Reference: "ref-1", Reason: "split"})
			return err
		},
	}
	for answer, a := range answers {
		c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, a.status, a.body) })
		for name, call := range userFacing {
			err := call(c)
			if !errors.Is(err, contracts.ErrProviderUnavailable) || !strings.Contains(err.Error(), strings.Split(a.body, `"`)[5]) {
				t.Errorf("%s, %s: %v", answer, name, err)
			}
		}
		for name, call := range background {
			if err := call(c); err == nil || contracts.KindOf(err) != nil {
				t.Errorf("%s, %s: %v, want an unclassified error", answer, name, err)
			}
		}
	}
}

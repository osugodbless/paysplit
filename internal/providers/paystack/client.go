// Package paystack implements contracts.PaymentProvider on the Paystack
// API, in test mode only. Every endpoint it calls is on the allowlist,
// which mirrors docs/integrations/paystack-endpoints.md.
package paystack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	baseURL          = "https://api.paystack.co"
	requestTimeout   = 20 * time.Second
	maxResponseBytes = 4 << 20
	testKeyPrefix    = "sk_test_"
)

// allowlist holds every endpoint the client may call, as "METHOD /path".
var allowlist = map[string]bool{
	"GET /bank":                     true,
	"GET /bank/resolve":             true,
	"POST /transferrecipient":       true,
	"POST " + transferEndpoint:      true,
	"GET " + verifyTransferEndpoint: true,
	"POST /customer":                true,
	"POST /dedicated_account":       true,
	"DELETE " + deactivateEndpoint:  true,
	"GET " + verifyEndpoint:         true,
	"POST /charge":                  true,
	"POST /charge/submit_otp":       true,
}

var errNotAllowed = errors.New("paystack: endpoint is not on the allowlist")

// Client calls Paystack with a test secret key.
type Client struct {
	key     string
	baseURL string
	http    *http.Client
	clock   contracts.Clock
	banks   bankCache
}

var _ contracts.PaymentProvider = (*Client)(nil)

// New refuses any key that is not a Paystack test key.
func New(secretKey string, clock contracts.Clock) (*Client, error) {
	if !strings.HasPrefix(secretKey, testKeyPrefix) {
		return nil, errors.New("paystack: only test secret keys (sk_test_...) are allowed")
	}
	return &Client{key: secretKey, baseURL: baseURL, http: &http.Client{Timeout: requestTimeout}, clock: clock}, nil
}

// envelope is the shape of every Paystack response.
type envelope struct {
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Code    string          `json:"code"`
	Data    json.RawMessage `json:"data"`
	Meta    json.RawMessage `json:"meta"`
}

// apiError is a response Paystack answered with status false or an error
// status code. It never holds request data such as account numbers.
type apiError struct {
	endpoint string
	status   int
	code     string
	message  string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("paystack: %s: HTTP %d %s: %s", e.endpoint, e.status, e.code, e.message)
}

// permanent reports whether retrying can't help: the request itself was
// refused. 429 and 5xx may pass later.
func (e *apiError) permanent() bool {
	return e.status >= 400 && e.status < 500 && e.status != http.StatusTooManyRequests
}

// unavailable marks Paystack limiting (429) or failing (5xx) a call that a
// person is waiting on, so they get a 503 to retry later rather than a 500.
// Background calls don't use it: their workers retry these errors, and a
// contracts kind would make them give up.
func unavailable(err error) error {
	var ae *apiError
	if errors.As(err, &ae) && (ae.status == http.StatusTooManyRequests || ae.status >= http.StatusInternalServerError) {
		return fmt.Errorf("%w: %w", contracts.ErrProviderUnavailable, err)
	}
	return err
}

// do calls an allowlisted endpoint and decodes a successful envelope.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any) (envelope, error) {
	return c.call(ctx, method, path, path, query, body)
}

// call is do for an endpoint with path parameters: the allowlist is
// checked against the template, such as /transaction/verify/{reference},
// and path is the template filled in.
func (c *Client) call(ctx context.Context, method, template, path string, query url.Values, body any) (envelope, error) {
	endpoint := method + " " + template
	if !allowlist[endpoint] {
		return envelope{}, fmt.Errorf("%w: %s", errNotAllowed, endpoint)
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return envelope{}, fmt.Errorf("paystack: %s: encode: %w", endpoint, err)
		}
		reader = bytes.NewReader(b)
	}
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return envelope{}, fmt.Errorf("paystack: %s: %w", endpoint, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// A *url.Error repeats the URL, query and account number included.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return envelope{}, fmt.Errorf("paystack: %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()

	var env envelope
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&env)
	if resp.StatusCode < 200 || resp.StatusCode > 299 || decodeErr == nil && !env.Status {
		return envelope{}, &apiError{endpoint: endpoint, status: resp.StatusCode, code: env.Code, message: env.Message}
	}
	if decodeErr != nil {
		return envelope{}, fmt.Errorf("paystack: %s: decode: %w", endpoint, decodeErr)
	}
	return env, nil
}

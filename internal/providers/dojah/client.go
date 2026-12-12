// Package dojah implements contracts.VerificationProvider on the Dojah
// API. Every endpoint it calls is on the allowlist, which mirrors
// docs/integrations/dojah-endpoints.md.
package dojah

import (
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
	requestTimeout   = 20 * time.Second
	maxResponseBytes = 1 << 20
)

// allowlist holds every endpoint the client may call, as "METHOD /path".
var allowlist = map[string]bool{
	"GET /api/v1/kyc/bvn": true,
	"GET /api/v1/kyc/nin": true,
}

var errNotAllowed = errors.New("dojah: endpoint is not on the allowlist")

// lookups maps an identity method to its endpoint and query parameter.
var lookups = map[string]struct{ path, param string }{
	contracts.KYCMethodBVN: {"/api/v1/kyc/bvn", "bvn"},
	contracts.KYCMethodNIN: {"/api/v1/kyc/nin", "nin"},
}

type Client struct {
	appID   string
	key     string
	baseURL string
	http    *http.Client
}

var _ contracts.VerificationProvider = (*Client)(nil)

func New(appID, secretKey, baseURL string) (*Client, error) {
	if appID == "" || secretKey == "" || !strings.HasPrefix(baseURL, "https://") {
		return nil, errors.New("dojah: app id, secret key and an https base URL are required")
	}
	return &Client{appID: appID, key: secretKey, baseURL: strings.TrimSuffix(baseURL, "/"),
		http: &http.Client{Timeout: requestTimeout}}, nil
}

// apiError never holds the looked-up number or the provider's message,
// which may repeat it.
type apiError struct {
	endpoint string
	status   int
	code     string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("dojah: %s: HTTP %d %s", e.endpoint, e.status, e.code)
}

type lookupResponse struct {
	Entity struct {
		FirstName  string `json:"first_name"`
		MiddleName string `json:"middle_name"`
		LastName   string `json:"last_name"`
	} `json:"entity"`
	Code string `json:"code"`
}

// LookupIdentity returns the names registered to a BVN or NIN. No record
// (404) or a number Dojah refuses (400) is ErrIdentityNotFound; bad
// credentials, rate limits and server errors are plain errors.
func (c *Client) LookupIdentity(ctx context.Context, method, identifier string) (contracts.IdentityRecord, error) {
	l, ok := lookups[method]
	if !ok {
		return contracts.IdentityRecord{}, fmt.Errorf("dojah: no lookup for method %q", method)
	}
	endpoint := http.MethodGet + " " + l.path
	if !allowlist[endpoint] {
		return contracts.IdentityRecord{}, fmt.Errorf("%w: %s", errNotAllowed, endpoint)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.baseURL+l.path+"?"+url.Values{l.param: {identifier}}.Encode(), nil)
	if err != nil {
		return contracts.IdentityRecord{}, fmt.Errorf("dojah: %s: build request", endpoint)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("AppId", c.appID)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		// A *url.Error repeats the URL, and so the number.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return contracts.IdentityRecord{}, fmt.Errorf("dojah: %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()

	var body lookupResponse
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&body)
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest:
		return contracts.IdentityRecord{}, contracts.ErrIdentityNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return contracts.IdentityRecord{}, &apiError{endpoint: endpoint, status: resp.StatusCode, code: body.Code}
	case decodeErr != nil:
		return contracts.IdentityRecord{}, fmt.Errorf("dojah: %s: decode response: %w", endpoint, decodeErr)
	}
	rec := contracts.IdentityRecord{FirstName: strings.TrimSpace(body.Entity.FirstName),
		MiddleName: strings.TrimSpace(body.Entity.MiddleName), LastName: strings.TrimSpace(body.Entity.LastName)}
	if rec.FirstName == "" && rec.LastName == "" {
		return contracts.IdentityRecord{}, contracts.ErrIdentityNotFound
	}
	return rec, nil
}

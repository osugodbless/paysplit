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

// VerifyIdentity checks that the claimed names match the record for a BVN
// or NIN. BVNs use Dojah's BVN Validate, which compares the names itself;
// NINs are looked up and compared here, and the record is then dropped. No
// record is ErrIdentityNotFound; bad credentials, rate limits and server
// errors are plain errors.
func (c *Client) VerifyIdentity(ctx context.Context, claim contracts.IdentityClaim) (contracts.IdentityMatch, error) {
	if norm(claim.FirstName) == "" || norm(claim.LastName) == "" {
		return contracts.IdentityMatch{}, errors.New("dojah: a claim needs a first and last name")
	}
	switch claim.Method {
	case contracts.KYCMethodBVN:
		var e struct {
			FirstName struct{ Status bool } `json:"first_name"`
			LastName  struct{ Status bool } `json:"last_name"`
		}
		err := c.get(ctx, "/api/v1/kyc/bvn", url.Values{"bvn": {claim.Identifier},
			"first_name": {claim.FirstName}, "last_name": {claim.LastName}}, &e)
		return contracts.IdentityMatch{FirstName: e.FirstName.Status, LastName: e.LastName.Status}, err
	case contracts.KYCMethodNIN:
		var e struct {
			FirstName  string `json:"first_name"`
			MiddleName string `json:"middle_name"`
			LastName   string `json:"last_name"`
		}
		if err := c.get(ctx, "/api/v1/kyc/nin", url.Values{"nin": {claim.Identifier}}, &e); err != nil {
			return contracts.IdentityMatch{}, err
		}
		if norm(e.FirstName) == "" && norm(e.LastName) == "" {
			return contracts.IdentityMatch{}, contracts.ErrIdentityNotFound
		}
		return matchNames(claim, e.FirstName, e.MiddleName, e.LastName), nil
	}
	return contracts.IdentityMatch{}, fmt.Errorf("dojah: no lookup for method %q", claim.Method)
}

func norm(s string) string { return strings.ToUpper(strings.Join(strings.Fields(s), " ")) }

// matchNames compares names ignoring case and spacing. A first name may
// match the record's middle name, and first and last may be swapped, since
// records often order names differently.
func matchNames(claim contracts.IdentityClaim, first, middle, last string) contracts.IdentityMatch {
	cf, cl := norm(claim.FirstName), norm(claim.LastName)
	f, m, l := norm(first), norm(middle), norm(last)
	straight := contracts.IdentityMatch{FirstName: cf == f || cf == m && m != "", LastName: cl == l}
	if straight.Matched() {
		return straight
	}
	if cf == l && (cl == f || cl == m && m != "") {
		return contracts.IdentityMatch{FirstName: true, LastName: true}
	}
	return straight
}

// get calls an allowlisted endpoint and decodes its entity into out.
func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	endpoint := http.MethodGet + " " + path
	if !allowlist[endpoint] {
		return fmt.Errorf("%w: %s", errNotAllowed, endpoint)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path+"?"+q.Encode(), nil)
	if err != nil {
		return fmt.Errorf("dojah: %s: build request", endpoint)
	}
	// Dojah takes the secret key raw; a Bearer prefix is refused with 401.
	req.Header.Set("Authorization", c.key)
	req.Header.Set("AppId", c.appID)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		// A *url.Error repeats the URL, and so the number and names.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("dojah: %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()

	var body struct {
		Entity json.RawMessage `json:"entity"`
		Code   string          `json:"code"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&body)
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest:
		return contracts.ErrIdentityNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return &apiError{endpoint: endpoint, status: resp.StatusCode, code: body.Code}
	case decodeErr != nil:
		return fmt.Errorf("dojah: %s: decode response: %w", endpoint, decodeErr)
	case len(body.Entity) == 0 || string(body.Entity) == "null":
		return contracts.ErrIdentityNotFound
	}
	if err := json.Unmarshal(body.Entity, out); err != nil {
		return fmt.Errorf("dojah: %s: decode entity: %w", endpoint, err)
	}
	return nil
}

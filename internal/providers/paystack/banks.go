package paystack

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	bankPageSize = 100
	maxBankPages = 20
	bankCacheTTL = 6 * time.Hour
)

type bankCache struct {
	mu      sync.Mutex
	banks   []contracts.Bank
	fetched time.Time
}

type paystackBank struct {
	Name             string `json:"name"`
	Code             string `json:"code"`
	Active           bool   `json:"active"`
	IsDeleted        bool   `json:"is_deleted"`
	SupportsTransfer bool   `json:"supports_transfer"`
	Currency         string `json:"currency"`
	Type             string `json:"type"`
}

type cursorMeta struct {
	Next *string `json:"next"`
}

// ListBanks returns the active NGN banks that accept transfers. The list
// changes rarely, so it is kept for six hours.
func (c *Client) ListBanks(ctx context.Context) ([]contracts.Bank, error) {
	c.banks.mu.Lock()
	defer c.banks.mu.Unlock()
	now := c.clock.Now()
	if c.banks.banks != nil && now.Sub(c.banks.fetched) < bankCacheTTL {
		return slices.Clone(c.banks.banks), nil
	}
	banks, err := c.fetchBanks(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	c.banks.banks, c.banks.fetched = banks, now
	return slices.Clone(banks), nil
}

func (c *Client) fetchBanks(ctx context.Context) ([]contracts.Bank, error) {
	q := url.Values{"country": {"nigeria"}, "currency": {"NGN"}, "use_cursor": {"true"}, "perPage": {strconv.Itoa(bankPageSize)}}
	seen := map[string]bool{}
	var out []contracts.Bank
	for range maxBankPages {
		env, err := c.do(ctx, "GET", "/bank", q, nil)
		if err != nil {
			return nil, err
		}
		var page []paystackBank
		if err := json.Unmarshal(env.Data, &page); err != nil {
			return nil, fmt.Errorf("paystack: GET /bank: decode banks: %w", err)
		}
		for _, b := range page {
			if b.Active && !b.IsDeleted && b.SupportsTransfer && b.Currency == "NGN" && b.Type == "nuban" && b.Code != "" && !seen[b.Code] {
				seen[b.Code] = true
				out = append(out, contracts.Bank{Name: b.Name, Code: b.Code})
			}
		}
		var meta cursorMeta
		if len(env.Meta) > 0 {
			if err := json.Unmarshal(env.Meta, &meta); err != nil {
				return nil, fmt.Errorf("paystack: GET /bank: decode meta: %w", err)
			}
		}
		if meta.Next == nil || *meta.Next == "" {
			slices.SortFunc(out, func(a, b contracts.Bank) int { return cmp.Compare(a.Name, b.Name) })
			return out, nil
		}
		q.Set("next", *meta.Next)
	}
	return nil, fmt.Errorf("paystack: GET /bank: more than %d pages", maxBankPages)
}

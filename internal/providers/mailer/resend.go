package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// Resend API, from https://resend.com/docs/api-reference/emails/send-email.
const (
	resendBaseURL      = "https://api.resend.com"
	resendTimeout      = 15 * time.Second
	maxIdempotencyKey  = 256
	maxErrorBodyBytes  = 512
	resendUserAgent    = "paysplit"
	maxResponseDrained = 64 << 10
)

var _ contracts.Mailer = (*Resend)(nil)

// Resend sends email through the Resend API.
type Resend struct {
	apiKey  string
	from    string
	baseURL string
	client  *http.Client
}

// NewResend sends as from, e.g. "PaySplit <no-reply@example.com>".
func NewResend(apiKey, from string) *Resend {
	return &Resend{apiKey: apiKey, from: from, baseURL: resendBaseURL, client: &http.Client{Timeout: resendTimeout}}
}

type resendRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Text    string   `json:"text"`
}

// Send returns an ErrInvalidInput error when Resend rejects the request as
// malformed (400), which retrying can't fix. A bad API key (401, 403), rate
// limit (429) or server error stays retryable, so emails wait for a fix
// instead of failing.
func (r *Resend) Send(ctx context.Context, e contracts.Email) error {
	if e.To == "" || len(e.IdempotencyKey) > maxIdempotencyKey {
		return fmt.Errorf("resend: %w: recipient required, idempotency key at most %d bytes", contracts.ErrInvalidInput, maxIdempotencyKey)
	}
	body, err := json.Marshal(resendRequest{From: r.from, To: []string{e.To}, Subject: e.Subject, Text: e.Text})
	if err != nil {
		return fmt.Errorf("resend: encode: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURL+"/emails", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("resend: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+r.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", resendUserAgent) // required: Resend answers 403 without it
	if e.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", e.IdempotencyKey)
	}

	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("resend: send: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseDrained)) // lets the connection be reused
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	err = fmt.Errorf("resend: status %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	if resp.StatusCode == http.StatusBadRequest {
		return fmt.Errorf("%w: %w", contracts.ErrInvalidInput, err)
	}
	return err
}

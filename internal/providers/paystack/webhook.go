package paystack

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// signatureTolerance bounds how far a signature's timestamp may be from
// now, so a captured webhook can't be replayed later.
const signatureTolerance = 300 * time.Second

var signatureHex = regexp.MustCompile(`^[0-9a-f]{128}$`)

// WebhookVerifier checks the paystack-signature header: t=<unix>,v1=<kid>:<hex>,
// where hex is HMAC-SHA512 over "<t>.<raw body>" keyed with the webhook
// secret. See docs/integrations/paystack-endpoints.md.
type WebhookVerifier struct {
	secret []byte
	clock  contracts.Clock
}

var _ contracts.WebhookVerifier = (*WebhookVerifier)(nil)

// NewWebhookVerifier with an empty secret refuses every webhook.
func NewWebhookVerifier(secret string, clock contracts.Clock) *WebhookVerifier {
	return &WebhookVerifier{secret: []byte(secret), clock: clock}
}

func (v *WebhookVerifier) Verify(body []byte, header string) error {
	if len(v.secret) == 0 {
		return contracts.ErrInvalidSignature
	}
	var (
		t       int64
		haveT   bool
		entries [][]byte
	)
	for part := range strings.SplitSeq(header, ",") {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "t":
			n, err := strconv.ParseInt(value, 10, 64)
			if haveT || err != nil || n < 0 || strings.TrimLeft(value, "0123456789") != "" {
				return contracts.ErrInvalidSignature
			}
			t, haveT = n, true
		case "v1":
			_, sig, ok := strings.Cut(value, ":")
			if !ok || !signatureHex.MatchString(sig) {
				continue
			}
			b, err := hex.DecodeString(sig)
			if err == nil {
				entries = append(entries, b)
			}
		}
	}
	if !haveT || len(entries) == 0 {
		return contracts.ErrInvalidSignature
	}
	if age := v.clock.Now().Sub(time.Unix(t, 0)); age > signatureTolerance || age < -signatureTolerance {
		return contracts.ErrInvalidSignature
	}
	mac := hmac.New(sha512.New, v.secret)
	mac.Write([]byte(strconv.FormatInt(t, 10) + "."))
	mac.Write(body)
	want := mac.Sum(nil)
	for _, got := range entries {
		if hmac.Equal(want, got) {
			return nil
		}
	}
	return contracts.ErrInvalidSignature
}

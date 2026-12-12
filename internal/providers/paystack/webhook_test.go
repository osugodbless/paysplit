package paystack

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/test/fakes"
)

const whSecret = "whsec_test_123"

var whNow = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

func sign(secret string, t int64, body string) string {
	mac := hmac.New(sha512.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "%d.%s", t, body)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestWebhookVerifier(t *testing.T) {
	t.Parallel()
	body := `{"event":"transfer.success","data":{"id":1}}`
	ts := whNow.Unix()
	good := sign(whSecret, ts, body)
	other := sign("whsec_other", ts, body)
	tests := []struct {
		name, body, header string
		ok                 bool
	}{
		{"valid", body, fmt.Sprintf("t=%d,v1=k1:%s", ts, good), true},
		{"spaces around parts", body, fmt.Sprintf(" t=%d , v1=k1:%s ", ts, good), true},
		{"second v1 matches", body, fmt.Sprintf("t=%d,v1=old:%s,v1=new:%s", ts, other, good), true},
		{"within tolerance", body, fmt.Sprintf("t=%d,v1=k:%s", ts-299, sign(whSecret, ts-299, body)), true},
		{"future within tolerance", body, fmt.Sprintf("t=%d,v1=k:%s", ts+299, sign(whSecret, ts+299, body)), true},
		{"too old", body, fmt.Sprintf("t=%d,v1=k:%s", ts-301, sign(whSecret, ts-301, body)), false},
		{"too far ahead", body, fmt.Sprintf("t=%d,v1=k:%s", ts+301, sign(whSecret, ts+301, body)), false},
		{"tampered body", body + " ", fmt.Sprintf("t=%d,v1=k1:%s", ts, good), false},
		{"other secret", body, fmt.Sprintf("t=%d,v1=k1:%s", ts, other), false},
		{"timestamp not signed", body, fmt.Sprintf("t=%d,v1=k1:%s", ts+1, good), false},
		{"no kid", body, fmt.Sprintf("t=%d,v1=%s", ts, good), false},
		{"uppercase hex", body, fmt.Sprintf("t=%d,v1=k1:%s", ts, strings.ToUpper(good)), false},
		{"short hex", body, fmt.Sprintf("t=%d,v1=k1:%s", ts, good[:64]), false},
		{"no timestamp", body, "v1=k1:" + good, false},
		{"two timestamps", body, fmt.Sprintf("t=%d,t=%d,v1=k1:%s", ts, ts, good), false},
		{"signed timestamp", body, fmt.Sprintf("t=+%d,v1=k1:%s", ts, good), false},
		{"no signature", body, fmt.Sprintf("t=%d", ts), false},
		{"empty header", body, "", false},
		{"legacy bare hex", body, good, false},
	}
	v := NewWebhookVerifier(whSecret, fakes.NewClock(whNow))
	for _, tt := range tests {
		err := v.Verify([]byte(tt.body), tt.header)
		if (err == nil) != tt.ok || err != nil && !errors.Is(err, contracts.ErrInvalidSignature) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
	empty := NewWebhookVerifier("", fakes.NewClock(whNow))
	if err := empty.Verify([]byte(body), fmt.Sprintf("t=%d,v1=k:%s", ts, sign("", ts, body))); err == nil {
		t.Error("an empty secret verified a webhook")
	}
}

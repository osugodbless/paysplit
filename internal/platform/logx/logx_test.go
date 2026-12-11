package logx

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

// logLine logs one message with args through a fresh logger and returns the
// raw output and the decoded JSON object.
func logLine(t *testing.T, log func(*slog.Logger)) (string, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	log(New(&buf, slog.LevelDebug))
	out := buf.String()
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("output is not one JSON object: %v\n%s", err, out)
	}
	return out, m
}

const leak = "LEAKED-VALUE-1f9c"

func TestSecretKeysAreRedacted(t *testing.T) {
	t.Parallel()
	keys := []string{
		"password", "Password", "new_password", "password_hash", "passwd",
		"token", "access_token", "refreshToken", "reset-token",
		"secret", "client_secret", "PAYSTACK_SECRET_KEY", "private_key",
		"authorization", "Authorization", "Proxy-Authorization",
		"cookie", "Set-Cookie",
		"api_key", "apiKey", "X-API-Key",
		"signature", "X-Paystack-Signature",
		"dsn", "db_url", "DATABASE_URL",
		"bvn", "BVN", "nin", "NIN", "otp", "pin", "cvv", "card_number", "pan",
	}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			out, m := logLine(t, func(l *slog.Logger) { l.Info("msg", key, leak) })
			if strings.Contains(out, leak) {
				t.Fatalf("secret leaked: %s", out)
			}
			if m[key] != Redacted {
				t.Errorf("%s = %v, want %q", key, m[key], Redacted)
			}
		})
	}
}

func TestNonSecretKeysAreKept(t *testing.T) {
	t.Parallel()
	out, m := logLine(t, func(l *slog.Logger) {
		l.Info("payout queued",
			"email", "ada@example.test",
			"amount", 500000,
			"shipping", "standard", // contains "pin" but is not "pin"
			"spinner", "on",
			"request_id", "req-123",
			"tokenizer", "on", // contains "token": redacted on purpose, see below
		)
	})
	want := map[string]any{
		"msg":        "payout queued",
		"level":      "INFO",
		"email":      "ada@example.test",
		"amount":     float64(500000),
		"shipping":   "standard",
		"spinner":    "on",
		"request_id": "req-123",
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %#v, want %#v\n%s", k, m[k], v, out)
		}
	}
	if _, ok := m["time"]; !ok {
		t.Error("time attribute missing")
	}
	// Substring matching errs on the side of hiding: any key containing
	// "token" is redacted, even when it is harmless.
	if m["tokenizer"] != Redacted {
		t.Errorf("tokenizer = %v, want %q", m["tokenizer"], Redacted)
	}
}

func TestAccountNumbersAreMasked(t *testing.T) {
	t.Parallel()
	tests := []struct {
		key  string
		val  any
		want string
	}{
		{"account_number", "0123456789", "******6789"},
		{"accountNumber", "0123456789", "******6789"},
		{"nuban", "0123456789", "******6789"},
		{"acct_no", 123456789, "*****6789"},
		{"bank_account", "1234", "****"},
		{"account_number", "12", "**"},
		{"account_number", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()
			out, m := logLine(t, func(l *slog.Logger) { l.Info("msg", tc.key, tc.val) })
			if m[tc.key] != tc.want {
				t.Errorf("%s = %#v, want %q\n%s", tc.key, m[tc.key], tc.want, out)
			}
		})
	}
}

func TestGroupsAreRedacted(t *testing.T) {
	t.Parallel()
	out, m := logLine(t, func(l *slog.Logger) {
		l.Info("msg",
			slog.Group("user", slog.String("name", "Ada"), slog.String("password", leak)),
			slog.Group("secret", slog.String("value", leak), slog.Group("deep", slog.String("x", leak))),
		)
	})
	if strings.Contains(out, leak) {
		t.Fatalf("secret leaked: %s", out)
	}
	user := m["user"].(map[string]any)
	if user["name"] != "Ada" || user["password"] != Redacted {
		t.Errorf("user = %v", user)
	}
	secret := m["secret"].(map[string]any)
	if secret["value"] != Redacted {
		t.Errorf("secret group = %v", secret)
	}
}

func TestWithAndWithGroupAreRedacted(t *testing.T) {
	t.Parallel()
	out, m := logLine(t, func(l *slog.Logger) {
		l.With("token", leak).WithGroup("paystack").Info("msg", "secret_key", leak, "reference", "ref-1")
	})
	if strings.Contains(out, leak) {
		t.Fatalf("secret leaked: %s", out)
	}
	if m["token"] != Redacted {
		t.Errorf("token = %v", m["token"])
	}
	ps := m["paystack"].(map[string]any)
	if ps["secret_key"] != Redacted || ps["reference"] != "ref-1" {
		t.Errorf("paystack = %v", ps)
	}
}

type credentials struct{ user, password string }

func (c credentials) LogValue() slog.Value {
	return slog.GroupValue(slog.String("user", c.user), slog.String("password", c.password))
}

func TestLogValuerIsRedacted(t *testing.T) {
	t.Parallel()
	out, m := logLine(t, func(l *slog.Logger) { l.Info("msg", "login", credentials{"ada", leak}) })
	if strings.Contains(out, leak) {
		t.Fatalf("secret leaked: %s", out)
	}
	login := m["login"].(map[string]any)
	if login["user"] != "ada" || login["password"] != Redacted {
		t.Errorf("login = %v", login)
	}
}

func TestLevel(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	l := New(&buf, slog.LevelInfo)
	l.Debug("hidden")
	l.Info("shown")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"msg":"shown"`) {
		t.Errorf("got %q, want only the info line", buf.String())
	}
}

func TestNormalizeKey(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"X-Paystack-Signature": "xpaystacksignature",
		"account_number":       "accountnumber",
		"accountNumber":        "accountnumber",
		"API.Key 2":            "apikey2",
		"":                     "",
	}
	for in, want := range tests {
		if got := normalizeKey(in); got != want {
			t.Errorf("normalizeKey(%q) = %q, want %q", in, got, want)
		}
	}
}

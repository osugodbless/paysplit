package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
)

const (
	testKey = "sk_test_0123456789abcdef"
	dbURL   = "postgres://paysplit:hunter2@localhost:5432/paysplitdb?sslmode=disable"
)

// envOf returns a getenv over vars, starting from a valid minimal set.
// A key mapped to "" is treated as unset.
func envOf(vars map[string]string) func(string) string {
	base := map[string]string{
		"DB_URL":              dbURL,
		"PAYSTACK_SECRET_KEY": testKey,
	}
	for k, v := range vars {
		base[k] = v
	}
	return func(k string) string { return base[k] }
}

func TestFromEnvDefaults(t *testing.T) {
	t.Parallel()
	cfg, err := FromEnv(envOf(nil))
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	want := ServerConfig{Host: "localhost", Port: 8080, Env: "development", Version: "1.0.0"}
	if !reflect.DeepEqual(cfg.Server, want) {
		t.Errorf("Server = %+v, want %+v", cfg.Server, want)
	}
	if cfg.Log.Level != slog.LevelInfo {
		t.Errorf("Log.Level = %v, want INFO", cfg.Log.Level)
	}
	if cfg.DB.URL.Reveal() != dbURL {
		t.Error("DB.URL does not hold DB_URL")
	}
	if cfg.Paystack.SecretKey.Reveal() != testKey {
		t.Error("Paystack.SecretKey does not hold PAYSTACK_SECRET_KEY")
	}
}

func TestFromEnvReadsEveryVariable(t *testing.T) {
	t.Parallel()
	cfg, err := FromEnv(envOf(map[string]string{
		"APP_HOST":        "0.0.0.0",
		"APP_PORT":        "9090",
		"APP_ENVIRONMENT": "production",
		"APP_VERSION":     "2.3.4",
		"LOG_LEVEL":       "debug",

		"CORS_ALLOWED_ORIGINS": " https://app.paysplit.test , http://localhost:3000,",
		"TRUSTED_PROXY_HOPS":   "1",
	}))
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	want := ServerConfig{
		Host: "0.0.0.0", Port: 9090, Env: "production", Version: "2.3.4",
		CORSAllowedOrigins: []string{"https://app.paysplit.test", "http://localhost:3000"},
		TrustedProxyHops:   1,
	}
	if !reflect.DeepEqual(cfg.Server, want) {
		t.Errorf("Server = %+v, want %+v", cfg.Server, want)
	}
	if cfg.Log.Level != slog.LevelDebug {
		t.Errorf("Log.Level = %v, want DEBUG", cfg.Log.Level)
	}
}

func TestFromEnvTrimsSpaces(t *testing.T) {
	t.Parallel()
	cfg, err := FromEnv(envOf(map[string]string{
		"PAYSTACK_SECRET_KEY": "  " + testKey + "\n",
		"APP_PORT":            " 9090 ",
	}))
	if err != nil {
		t.Fatalf("FromEnv() error = %v", err)
	}
	if cfg.Paystack.SecretKey.Reveal() != testKey || cfg.Server.Port != 9090 {
		t.Errorf("values not trimmed: port %d", cfg.Server.Port)
	}
}

func TestLogLevels(t *testing.T) {
	t.Parallel()
	tests := map[string]slog.Level{
		"debug": slog.LevelDebug, "INFO": slog.LevelInfo, "Warn": slog.LevelWarn, "error": slog.LevelError,
	}
	for in, want := range tests {
		cfg, err := FromEnv(envOf(map[string]string{"LOG_LEVEL": in}))
		if err != nil || cfg.Log.Level != want {
			t.Errorf("LOG_LEVEL=%q: level %v, err %v; want %v", in, cfg.Log.Level, err, want)
		}
	}
}

func TestPaystackKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		key  string
		want error
	}{
		{"test key accepted", testKey, nil},
		{"short test key accepted", "sk_test_x", nil},
		{"missing", "", ErrMissing},
		{"only spaces", "   ", ErrMissing},
		{"live secret key refused", "sk_live_0123456789abcdef", ErrLiveKey},
		{"live public key refused", "pk_live_0123456789abcdef", ErrLiveKey},
		{"test public key refused", "pk_test_0123456789abcdef", ErrInvalid},
		{"prefix only", "sk_test_", ErrInvalid},
		{"wrong case", "SK_TEST_0123456789abcdef", ErrInvalid},
		{"no prefix", "0123456789abcdef", ErrInvalid},
		{"prefix not at start", "x_sk_test_0123", ErrInvalid},
		{"space inside", "sk_test_0123 4567", ErrInvalid},
		{"non-ascii", "sk_test_0123é", ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := FromEnv(envOf(map[string]string{"PAYSTACK_SECRET_KEY": tc.key}))
			if tc.want == nil {
				if err != nil {
					t.Fatalf("FromEnv() error = %v", err)
				}
				if cfg.Paystack.SecretKey.Reveal() != strings.TrimSpace(tc.key) {
					t.Errorf("SecretKey not stored")
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("FromEnv() error = %v, want %v", err, tc.want)
			}
			if cfg != nil {
				t.Error("FromEnv() returned a config with an error")
			}
			if !strings.Contains(err.Error(), "PAYSTACK_SECRET_KEY") {
				t.Errorf("error does not name the variable: %v", err)
			}
			// The error must never echo the key itself.
			if k := strings.TrimSpace(tc.key); len(k) > len("sk_test_") && strings.Contains(err.Error(), k) {
				t.Errorf("error leaks the key: %v", err)
			}
		})
	}
}

func TestInvalidValues(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		vars map[string]string
		key  string
		want error
	}{
		{"missing DB_URL", map[string]string{"DB_URL": ""}, "DB_URL", ErrMissing},
		{"port not a number", map[string]string{"APP_PORT": "eighty"}, "APP_PORT", ErrInvalid},
		{"port zero", map[string]string{"APP_PORT": "0"}, "APP_PORT", ErrInvalid},
		{"port too large", map[string]string{"APP_PORT": "65536"}, "APP_PORT", ErrInvalid},
		{"port negative", map[string]string{"APP_PORT": "-1"}, "APP_PORT", ErrInvalid},
		{"unknown log level", map[string]string{"LOG_LEVEL": "verbose"}, "LOG_LEVEL", ErrInvalid},
		{"proxy hops negative", map[string]string{"TRUSTED_PROXY_HOPS": "-1"}, "TRUSTED_PROXY_HOPS", ErrInvalid},
		{"proxy hops too many", map[string]string{"TRUSTED_PROXY_HOPS": "4"}, "TRUSTED_PROXY_HOPS", ErrInvalid},
		{"proxy hops not a number", map[string]string{"TRUSTED_PROXY_HOPS": "one"}, "TRUSTED_PROXY_HOPS", ErrInvalid},
		{"origin wildcard", map[string]string{"CORS_ALLOWED_ORIGINS": "*"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
		{"origin subdomain wildcard", map[string]string{"CORS_ALLOWED_ORIGINS": "https://*.paysplit.test"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
		{"origin without scheme", map[string]string{"CORS_ALLOWED_ORIGINS": "app.paysplit.test"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
		{"origin with path", map[string]string{"CORS_ALLOWED_ORIGINS": "https://app.paysplit.test/"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
		{"origin with query", map[string]string{"CORS_ALLOWED_ORIGINS": "https://app.paysplit.test?a=1"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
		{"origin with credentials", map[string]string{"CORS_ALLOWED_ORIGINS": "https://u:p@app.paysplit.test"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
		{"origin ftp scheme", map[string]string{"CORS_ALLOWED_ORIGINS": "ftp://app.paysplit.test"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
		{"origin upper-case scheme", map[string]string{"CORS_ALLOWED_ORIGINS": "HTTPS://app.paysplit.test"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
		{"one bad origin among good", map[string]string{"CORS_ALLOWED_ORIGINS": "https://ok.test,null"}, "CORS_ALLOWED_ORIGINS", ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := FromEnv(envOf(tc.vars))
			if !errors.Is(err, tc.want) || cfg != nil {
				t.Fatalf("FromEnv() = %v, %v; want nil, %v", cfg, err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.key) {
				t.Errorf("error does not name %s: %v", tc.key, err)
			}
		})
	}
}

func TestEveryProblemIsReportedAtOnce(t *testing.T) {
	t.Parallel()
	_, err := FromEnv(func(k string) string {
		return map[string]string{"APP_PORT": "x", "LOG_LEVEL": "loud"}[k]
	})
	if err == nil {
		t.Fatal("FromEnv() = nil error")
	}
	for _, want := range []string{"DB_URL", "PAYSTACK_SECRET_KEY", "APP_PORT", "LOG_LEVEL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s:\n%v", want, err)
		}
	}
	if !errors.Is(err, ErrMissing) || !errors.Is(err, ErrInvalid) {
		t.Errorf("joined error lost a sentinel: %v", err)
	}
}

func TestSecretsNeverPrint(t *testing.T) {
	t.Parallel()
	cfg, err := FromEnv(envOf(nil))
	if err != nil {
		t.Fatal(err)
	}

	var logged bytes.Buffer
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("config", "cfg", cfg, "key", cfg.Paystack.SecretKey)
	asJSON, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}

	outputs := map[string]string{
		"%v":    fmt.Sprintf("%v", cfg),
		"%+v":   fmt.Sprintf("%+v", *cfg),
		"%#v":   fmt.Sprintf("%#v", *cfg),
		"%s":    fmt.Sprintf("url=%s", cfg.DB.URL),
		"%q":    fmt.Sprintf("%q", cfg.Paystack.SecretKey),
		"Print": fmt.Sprint(cfg.Paystack.SecretKey, cfg.DB.URL),
		"json":  string(asJSON),
		"slog":  logged.String(),
	}
	// %x hex-encodes what String returns, so it shows the redacted text.
	if got, want := fmt.Sprintf("%x", cfg.Paystack.SecretKey), fmt.Sprintf("%x", redacted); got != want {
		t.Errorf("%%x = %s, want %s", got, want)
	}
	for name, out := range outputs {
		if strings.Contains(out, testKey) || strings.Contains(out, "hunter2") {
			t.Errorf("%s leaks a secret: %s", name, out)
		}
		if !strings.Contains(out, redacted) {
			t.Errorf("%s does not show %s: %s", name, redacted, out)
		}
	}
}

func TestLoadReadsProcessEnvironment(t *testing.T) {
	// Not parallel: t.Setenv. Runs in a directory without .env.
	t.Chdir(t.TempDir())
	t.Setenv("DB_URL", dbURL)
	t.Setenv("PAYSTACK_SECRET_KEY", "sk_live_0123456789abcdef")
	if _, err := Load(); !errors.Is(err, ErrLiveKey) {
		t.Fatalf("Load() error = %v, want ErrLiveKey", err)
	}
	t.Setenv("PAYSTACK_SECRET_KEY", testKey)
	if _, err := Load(); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
}

func TestMailConfig(t *testing.T) {
	t.Parallel()
	cfg, err := FromEnv(envOf(nil))
	if err != nil || cfg.Mail != (MailConfig{Driver: MailDriverLog}) {
		t.Fatalf("default mail = %+v, %v; want the log driver", cfg.Mail, err)
	}

	// The log driver ignores Resend settings, even invalid ones.
	cfg, err = FromEnv(envOf(map[string]string{"MAIL_DRIVER": "log", "RESEND_API_KEY": "junk", "MAIL_FROM": "junk"}))
	if err != nil || cfg.Mail != (MailConfig{Driver: MailDriverLog}) {
		t.Errorf("log driver = %+v, %v", cfg.Mail, err)
	}

	cfg, err = FromEnv(envOf(map[string]string{
		"MAIL_DRIVER": "resend", "RESEND_API_KEY": " re_abc123 ", "MAIL_FROM": "PaySplit <no-reply@example.com>",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mail.Driver != MailDriverResend || cfg.Mail.ResendAPIKey.Reveal() != "re_abc123" ||
		cfg.Mail.From != "PaySplit <no-reply@example.com>" {
		t.Errorf("resend driver = %+v", cfg.Mail)
	}
	if strings.Contains(fmt.Sprintf("%v %+v", cfg.Mail, cfg.Mail), "re_abc123") {
		t.Error("printing MailConfig reveals the API key")
	}
}

func TestMailConfigInvalid(t *testing.T) {
	t.Parallel()
	resend := map[string]string{"MAIL_DRIVER": "resend", "RESEND_API_KEY": "re_abc123", "MAIL_FROM": "no-reply@example.com"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range resend {
			m[a] = b
		}
		m[k] = v
		return m
	}
	tests := []struct {
		name string
		vars map[string]string
		key  string
		want error
	}{
		{"unknown driver", map[string]string{"MAIL_DRIVER": "smtp"}, "MAIL_DRIVER", ErrInvalid},
		{"resend without key", with("RESEND_API_KEY", ""), "RESEND_API_KEY", ErrMissing},
		{"key without prefix", with("RESEND_API_KEY", "abc123"), "RESEND_API_KEY", ErrInvalid},
		{"key only prefix", with("RESEND_API_KEY", "re_"), "RESEND_API_KEY", ErrInvalid},
		{"key with space", with("RESEND_API_KEY", "re_abc 123"), "RESEND_API_KEY", ErrInvalid},
		{"resend without sender", with("MAIL_FROM", ""), "MAIL_FROM", ErrMissing},
		{"sender not an address", with("MAIL_FROM", "PaySplit"), "MAIL_FROM", ErrInvalid},
	}
	for _, tt := range tests {
		_, err := FromEnv(envOf(tt.vars))
		if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.key) {
			t.Errorf("%s: err = %v, want %v naming %s", tt.name, err, tt.want, tt.key)
		}
		if err != nil && strings.Contains(err.Error(), "abc") {
			t.Errorf("%s: error echoes the key: %v", tt.name, err)
		}
	}
}

func TestDojah(t *testing.T) {
	t.Parallel()
	const app, key, base = "app_123", "test_sk_abc", "https://sandbox.dojah.io"
	tests := []struct {
		name    string
		vars    map[string]string
		enabled bool
		errKeys []string
	}{
		{"off when unset", nil, false, nil},
		{"on when all set", map[string]string{"DOJAH_APP_ID": app, "DOJAH_SECRET_KEY": key, "DOJAH_BASE_URL": base + "/"}, true, nil},
		{"partial", map[string]string{"DOJAH_SECRET_KEY": key}, false, []string{"DOJAH_APP_ID", "DOJAH_BASE_URL"}},
		{"http", map[string]string{"DOJAH_APP_ID": app, "DOJAH_SECRET_KEY": key, "DOJAH_BASE_URL": "http://sandbox.dojah.io"}, false, []string{"DOJAH_BASE_URL"}},
		{"path", map[string]string{"DOJAH_APP_ID": app, "DOJAH_SECRET_KEY": key, "DOJAH_BASE_URL": base + "/api/v1"}, false, []string{"DOJAH_BASE_URL"}},
		{"space in key", map[string]string{"DOJAH_APP_ID": app, "DOJAH_SECRET_KEY": "a b", "DOJAH_BASE_URL": base}, false, []string{"DOJAH_SECRET_KEY"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := FromEnv(envOf(tt.vars))
			if len(tt.errKeys) == 0 {
				if err != nil || cfg.Dojah.Enabled() != tt.enabled {
					t.Fatalf("enabled = %v, err = %v", cfg != nil && cfg.Dojah.Enabled(), err)
				}
				if tt.enabled && (cfg.Dojah.BaseURL != base || cfg.Dojah.AppID != app || cfg.Dojah.SecretKey.Reveal() != key) {
					t.Errorf("config %+v", cfg.Dojah)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			for _, k := range tt.errKeys {
				if !strings.Contains(err.Error(), k) {
					t.Errorf("error %q lacks %s", err, k)
				}
			}
			if strings.Contains(err.Error(), "a b") || strings.Contains(err.Error(), key) {
				t.Errorf("error leaks the key: %v", err)
			}
		})
	}
}

func TestKYCRequireLiveness(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{"": false, "false": false, "true": true, "1": true} {
		cfg, err := FromEnv(envOf(map[string]string{"KYC_REQUIRE_LIVENESS": v}))
		if err != nil || cfg.KYC.RequireLiveness != want {
			t.Errorf("%q: %v, %v", v, cfg != nil && cfg.KYC.RequireLiveness, err)
		}
	}
	if _, err := FromEnv(envOf(map[string]string{"KYC_REQUIRE_LIVENESS": "sometimes"})); err == nil {
		t.Error("accepted sometimes")
	}
}

func TestWebhookSecret(t *testing.T) {
	t.Parallel()
	cfg, err := FromEnv(envOf(nil))
	if err != nil || cfg.Paystack.WebhookSecret != "" {
		t.Fatalf("unset: %v", err)
	}
	cfg, err = FromEnv(envOf(map[string]string{"PAYSTACK_WEBHOOK_SECRET": " whsec_abc123 "}))
	if err != nil || cfg.Paystack.WebhookSecret.Reveal() != "whsec_abc123" {
		t.Fatalf("set: %v", err)
	}
	for _, bad := range []string{"whsec_", "sk_test_abc", "whsec_a b"} {
		_, err := FromEnv(envOf(map[string]string{"PAYSTACK_WEBHOOK_SECRET": bad}))
		if err == nil || !strings.Contains(err.Error(), "PAYSTACK_WEBHOOK_SECRET") ||
			bad != "whsec_" && strings.Contains(err.Error(), bad) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestIdentityHashKey(t *testing.T) {
	t.Parallel()
	cfg, err := FromEnv(envOf(nil))
	if err != nil || cfg.KYC.IdentityHashKey != "" {
		t.Fatalf("unset: %v", err)
	}
	key := strings.Repeat("ab", 32)
	cfg, err = FromEnv(envOf(map[string]string{"KYC_IDENTITY_HASH_KEY": " " + key + " "}))
	if err != nil || cfg.KYC.IdentityHashKey.Reveal() != key {
		t.Fatalf("set: %v", err)
	}
	for _, bad := range []string{strings.Repeat("ab", 31), strings.Repeat("ab", 33), strings.Repeat("zz", 32), "secret"} {
		_, err := FromEnv(envOf(map[string]string{"KYC_IDENTITY_HASH_KEY": bad}))
		if err == nil || !strings.Contains(err.Error(), "KYC_IDENTITY_HASH_KEY") || strings.Contains(err.Error(), bad) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

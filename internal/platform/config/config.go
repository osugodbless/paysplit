// Package config reads the application configuration from environment
// variables (and a local .env file, if present). It fails fast: Load checks
// every variable and reports every problem at once, so the process never
// starts half configured.
package config

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

var (
	// ErrMissing means a required variable is unset or empty.
	ErrMissing = errors.New("is required")
	// ErrInvalid means a variable is set to a value that cannot be used.
	ErrInvalid = errors.New("is invalid")
	// ErrLiveKey means a live Paystack key was configured. PaySplit runs on
	// Paystack test mode only and refuses to start with a live key.
	ErrLiveKey = errors.New("is a live Paystack key; PaySplit runs on Paystack test mode only")
)

// paystackTestKeyPrefix is the prefix of every Paystack test secret key.
// Source: the Paystack MCP server, which only accepts sk_test_* keys.
const paystackTestKeyPrefix = "sk_test_"

// ServerConfig configures the HTTP server.
type ServerConfig struct {
	Host    string
	Port    int
	Env     string
	Version string
	// CORSAllowedOrigins are the browser origins allowed to call the API
	// (scheme://host[:port], exact match). Empty allows none.
	CORSAllowedOrigins []string
	// TrustedProxyHops is how many proxies in front of the API append to
	// X-Forwarded-For, read only when the peer is a loopback or private
	// address. 0 ignores the header. Behind Render it is 3
	// (Cloudflare, Render's load balancer and a local proxy each append),
	// and the client is the address the outermost of them appended.
	TrustedProxyHops int
}

// DBConfig configures the database connection.
type DBConfig struct {
	// URL holds a password, so it is a Secret.
	URL Secret
}

// LogConfig configures the logger.
type LogConfig struct {
	Level slog.Level
}

// PaystackConfig configures the Paystack client.
type PaystackConfig struct {
	// SecretKey is always a test key (sk_test_...); Load refuses anything else.
	SecretKey Secret
	// WebhookSecret (whsec_...) signs webhooks. Empty refuses every webhook.
	WebhookSecret Secret
}

// DojahConfig configures identity verification through Dojah. It is
// either fully set or empty; empty turns identity verification off.
type DojahConfig struct {
	AppID     string
	SecretKey Secret
	// BaseURL is https; the Dojah sandbox in development.
	BaseURL string
}

// Enabled reports whether Dojah is configured.
func (c DojahConfig) Enabled() bool { return c.SecretKey != "" }

// KYCConfig holds verification policy.
type KYCConfig struct {
	// RequireLiveness makes approval wait for a liveness check after the
	// identity lookup. Nothing delivers a liveness result yet, so it must
	// stay off; off, a passed identity lookup approves.
	RequireLiveness bool
	// IdentityHashKey (64 hex characters) keys the hash that finds a BVN or
	// NIN already verified on another account. Empty turns identity
	// submission off. Changing it lets an identity be verified twice.
	IdentityHashKey Secret
}

// Mail drivers.
const (
	MailDriverLog    = "log"
	MailDriverResend = "resend"
)

// MailConfig configures outgoing email.
type MailConfig struct {
	// Driver is MailDriverLog (log instead of sending) or MailDriverResend.
	Driver string
	// ResendAPIKey and From are set only for the resend driver.
	ResendAPIKey Secret
	From         string
}

// AppConfig combines all configurations.
type AppConfig struct {
	Server   ServerConfig
	DB       DBConfig
	Log      LogConfig
	Paystack PaystackConfig
	Dojah    DojahConfig
	KYC      KYCConfig
	Mail     MailConfig
}

// Load reads .env from the working directory if it exists (variables already
// in the environment win), then builds the configuration from the
// environment.
func Load() (*AppConfig, error) {
	err := godotenv.Load(filepath.Join(".", ".env"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load .env: %w", err)
	}
	return FromEnv(os.Getenv)
}

// FromEnv builds the configuration from getenv, which returns "" for an
// unset variable. It returns every problem found, joined, and never echoes a
// secret value in an error.
func FromEnv(getenv func(string) string) (*AppConfig, error) {
	e := env{getenv: getenv}

	cfg := &AppConfig{
		Server: ServerConfig{
			Host:    e.str("APP_HOST", "localhost"),
			Port:    e.port("APP_PORT", 8080),
			Env:     e.str("APP_ENVIRONMENT", "development"),
			Version: e.str("APP_VERSION", "1.0.0"),

			CORSAllowedOrigins: e.origins("CORS_ALLOWED_ORIGINS"),
			TrustedProxyHops:   e.intRange("TRUSTED_PROXY_HOPS", 0, 0, maxProxyHops),
		},
		DB: DBConfig{
			URL: Secret(e.required("DB_URL")),
		},
		Log: LogConfig{
			Level: e.level("LOG_LEVEL", slog.LevelInfo),
		},
		Paystack: PaystackConfig{
			SecretKey:     e.paystackTestKey("PAYSTACK_SECRET_KEY"),
			WebhookSecret: e.webhookSecret("PAYSTACK_WEBHOOK_SECRET"),
		},
		Dojah: e.dojah(),
		KYC: KYCConfig{
			RequireLiveness: e.boolean("KYC_REQUIRE_LIVENESS", false),
			IdentityHashKey: e.hexKey("KYC_IDENTITY_HASH_KEY"),
		},
		Mail: e.mail(),
	}

	if err := errors.Join(e.errs...); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	return cfg, nil
}

// env reads variables and collects every problem instead of stopping at the
// first one.
type env struct {
	getenv func(string) string
	errs   []error
}

func (e *env) fail(key string, err error, detail string) {
	if detail != "" {
		e.errs = append(e.errs, fmt.Errorf("%s %w: %s", key, err, detail))
		return
	}
	e.errs = append(e.errs, fmt.Errorf("%s %w", key, err))
}

func (e *env) get(key string) string { return strings.TrimSpace(e.getenv(key)) }

func (e *env) str(key, def string) string {
	if v := e.get(key); v != "" {
		return v
	}
	return def
}

func (e *env) required(key string) string {
	v := e.get(key)
	if v == "" {
		e.fail(key, ErrMissing, "")
	}
	return v
}

func (e *env) port(key string, def int) int {
	v := e.get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 65535 {
		e.fail(key, ErrInvalid, fmt.Sprintf("want a port number from 1 to 65535, got %q", v))
		return def
	}
	return n
}

// maxProxyHops bounds TRUSTED_PROXY_HOPS: more is almost certainly a
// mistake that would let clients choose their own address.
const maxProxyHops = 3

func (e *env) intRange(key string, def, lo, hi int) int {
	v := e.get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		e.fail(key, ErrInvalid, fmt.Sprintf("want a whole number from %d to %d, got %q", lo, hi, v))
		return def
	}
	return n
}

func (e *env) level(key string, def slog.Level) slog.Level {
	v := e.get(key)
	if v == "" {
		return def
	}
	var l slog.Level
	if err := l.UnmarshalText([]byte(v)); err != nil {
		e.fail(key, ErrInvalid, fmt.Sprintf("want debug, info, warn or error, got %q", v))
		return def
	}
	return l
}

// paystackTestKey requires a Paystack test secret key. Error messages name
// the kind of key found, never the key itself.
func (e *env) paystackTestKey(key string) Secret {
	v := e.get(key)
	switch {
	case v == "":
		e.fail(key, ErrMissing, "set a Paystack test secret key (sk_test_...)")
	case strings.HasPrefix(v, "sk_live_") || strings.HasPrefix(v, "pk_live_"):
		e.fail(key, ErrLiveKey, "")
	case !strings.HasPrefix(v, paystackTestKeyPrefix) || len(v) == len(paystackTestKeyPrefix) ||
		strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r > '~' }):
		e.fail(key, ErrInvalid, "want a Paystack test secret key starting with sk_test_")
	default:
		return Secret(v)
	}
	return ""
}

// webhookSecret reads an optional Paystack webhook signing secret.
func (e *env) webhookSecret(key string) Secret {
	v := e.get(key)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "whsec_") || len(v) == len("whsec_") ||
		strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r > '~' }) {
		e.fail(key, ErrInvalid, "want a Paystack webhook secret starting with whsec_")
		return ""
	}
	return Secret(v)
}

// hexKey reads an optional 32-byte key written as 64 hex characters.
func (e *env) hexKey(key string) Secret {
	v := e.get(key)
	if v == "" {
		return ""
	}
	if b, err := hex.DecodeString(v); err != nil || len(b) != 32 {
		e.fail(key, ErrInvalid, "want 64 hex characters, e.g. from: openssl rand -hex 32")
		return ""
	}
	return Secret(v)
}

// dojah reads DOJAH_APP_ID, DOJAH_SECRET_KEY and DOJAH_BASE_URL: all set,
// or all empty to turn identity verification off.
func (e *env) dojah() DojahConfig {
	app, key, base := e.get("DOJAH_APP_ID"), e.get("DOJAH_SECRET_KEY"), e.get("DOJAH_BASE_URL")
	if app == "" && key == "" && base == "" {
		return DojahConfig{}
	}
	bad := func(r rune) bool { return r <= ' ' || r > '~' }
	ok := true
	for _, v := range []struct{ name, val string }{{"DOJAH_APP_ID", app}, {"DOJAH_SECRET_KEY", key}, {"DOJAH_BASE_URL", base}} {
		switch {
		case v.val == "":
			e.fail(v.name, ErrMissing, "set DOJAH_APP_ID, DOJAH_SECRET_KEY and DOJAH_BASE_URL together, or none of them")
			ok = false
		case strings.ContainsFunc(v.val, bad):
			e.fail(v.name, ErrInvalid, "contains spaces or control characters")
			ok = false
		}
	}
	if base != "" {
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
			e.fail("DOJAH_BASE_URL", ErrInvalid, fmt.Sprintf("want https://host with no path, got %q", base))
			ok = false
		}
	}
	if !ok {
		return DojahConfig{}
	}
	return DojahConfig{AppID: app, SecretKey: Secret(key), BaseURL: strings.TrimSuffix(base, "/")}
}

func (e *env) boolean(key string, def bool) bool {
	v := e.get(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		e.fail(key, ErrInvalid, fmt.Sprintf("want true or false, got %q", v))
		return def
	}
	return b
}

// mail reads MAIL_DRIVER, and for resend also RESEND_API_KEY and MAIL_FROM.
func (e *env) mail() MailConfig {
	driver := e.str("MAIL_DRIVER", MailDriverLog)
	switch driver {
	case MailDriverLog:
		return MailConfig{Driver: driver}
	case MailDriverResend:
	default:
		e.fail("MAIL_DRIVER", ErrInvalid, fmt.Sprintf("want log or resend, got %q", driver))
		return MailConfig{Driver: MailDriverLog}
	}

	cfg := MailConfig{Driver: driver}
	key := e.get("RESEND_API_KEY")
	switch {
	case key == "":
		e.fail("RESEND_API_KEY", ErrMissing, "the resend mail driver needs an API key (re_...)")
	case !strings.HasPrefix(key, "re_") || len(key) == len("re_") ||
		strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }):
		e.fail("RESEND_API_KEY", ErrInvalid, "want a Resend API key starting with re_")
	default:
		cfg.ResendAPIKey = Secret(key)
	}
	from := e.get("MAIL_FROM")
	if from == "" {
		e.fail("MAIL_FROM", ErrMissing, `the resend mail driver needs a sender, e.g. "PaySplit <no-reply@example.com>"`)
	} else if _, err := mail.ParseAddress(from); err != nil {
		e.fail("MAIL_FROM", ErrInvalid, fmt.Sprintf("want an address like \"PaySplit <no-reply@example.com>\", got %q", from))
	} else {
		cfg.From = from
	}
	return cfg
}

// origins reads a comma-separated list of browser origins. Each must be
// exactly scheme://host[:port] with an http or https scheme: no path, query,
// credentials or wildcard, since browsers send the Origin header in that form
// and CORS compares it exactly.
func (e *env) origins(key string) []string {
	var out []string
	for _, raw := range strings.Split(e.get(key), ",") {
		o := strings.TrimSpace(raw)
		if o == "" {
			continue
		}
		// Rebuilding the origin from its scheme and host and requiring an
		// exact match rejects any path, query, fragment or credentials.
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			strings.Contains(u.Host, "*") || o != u.Scheme+"://"+u.Host {
			e.fail(key, ErrInvalid, fmt.Sprintf("want origins like https://app.example.com, got %q", o))
			continue
		}
		out = append(out, o)
	}
	return out
}

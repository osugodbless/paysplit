package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/clock"
	"github.com/osugodbless/paysplit/internal/platform/config"
	"github.com/osugodbless/paysplit/internal/platform/crypto"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// HarnessOptions are what an end-to-end test supplies. Everything else is
// wired exactly as Build wires it.
type HarnessOptions struct {
	// Pool is a migrated database the caller owns and closes.
	Pool     *pgxpool.Pool
	Payments contracts.PaymentProvider
	Webhooks contracts.WebhookVerifier
	// Identity nil leaves identity submission off, as when Dojah isn't set.
	Identity contracts.VerificationProvider
	KYC      config.KYCConfig
	// Clock nil means the system clock.
	Clock contracts.Clock
	// Logger nil discards the logs.
	Logger *slog.Logger
}

// Harness is the whole API for end-to-end tests: the production handler
// and background workers over the caller's database and providers, with no
// listener. Passwords are hashed at the lowest bcrypt cost.
type Harness struct {
	Handler http.Handler
	workers []func(context.Context) error
}

func NewHarness(o HarnessOptions) (*Harness, error) {
	if o.Pool == nil || o.Payments == nil || o.Webhooks == nil {
		return nil, errors.New("harness: Pool, Payments and Webhooks are required")
	}
	if o.Clock == nil {
		o.Clock = clock.System{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	hasher, err := crypto.NewPasswordHasher(bcrypt.MinCost)
	if err != nil {
		return nil, err
	}
	res := httpx.NewResponder(o.Logger)
	w, err := wire(config.MailConfig{}, o.KYC, o.Payments, o.Identity, o.Webhooks, o.Pool, res, o.Logger, hasher, o.Clock)
	if err != nil {
		return nil, err
	}
	h, err := routes(config.ServerConfig{}, o.Logger, res, nil, w.modules...)
	if err != nil {
		return nil, err
	}
	return &Harness{Handler: h, workers: w.workers}, nil
}

// Start runs the background workers until stop is called; stop waits for
// them to return.
func (h *Harness) Start(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, run := range h.workers {
		wg.Go(func() { _ = run(ctx) })
	}
	return func() { cancel(); wg.Wait() }
}

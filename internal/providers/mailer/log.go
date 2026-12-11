// Package mailer holds contracts.Mailer adapters.
package mailer

import (
	"context"
	"log/slog"
	"strings"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.Mailer = (*Log)(nil)

// Log writes emails to the log instead of sending them, for local use. The
// body is never logged.
type Log struct {
	log *slog.Logger
}

func NewLog(log *slog.Logger) *Log { return &Log{log: log} }

func (l *Log) Send(ctx context.Context, e contracts.Email) error {
	l.log.InfoContext(ctx, "email not sent: log mailer",
		"to", maskAddress(e.To), "subject", e.Subject, "idempotency_key", e.IdempotencyKey)
	return nil
}

// maskAddress keeps the first character and the domain: "a***@example.com".
func maskAddress(addr string) string {
	local, domain, ok := strings.Cut(addr, "@")
	if !ok || local == "" {
		return "***"
	}
	return local[:1] + "***@" + domain
}

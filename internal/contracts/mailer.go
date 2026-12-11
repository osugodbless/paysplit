package contracts

import "context"

// Email is one plain-text message.
type Email struct {
	To      string
	Subject string
	Text    string
	// IdempotencyKey lets a provider drop a resend of the same message.
	IdempotencyKey string
}

// Mailer sends email. An error wrapping ErrInvalidInput is permanent and is
// not retried; any other error is.
type Mailer interface {
	Send(ctx context.Context, e Email) error
}

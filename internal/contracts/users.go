package contracts

import (
	"context"

	"github.com/google/uuid"
)

// UserDirectory gives other modules the contact details auth owns.
type UserDirectory interface {
	// ContactEmail returns ErrNotFound for an unknown user.
	ContactEmail(ctx context.Context, userID uuid.UUID) (string, error)
}

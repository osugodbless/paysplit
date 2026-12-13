package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// UserDirectory gives other modules the contact details auth owns.
type UserDirectory interface {
	// ContactEmail returns ErrNotFound for an unknown user.
	ContactEmail(ctx context.Context, userID uuid.UUID) (string, error)
}

// SalaryCalendar finds users by the day their salary is expected.
type SalaryCalendar interface {
	// PaidOn returns users (not admins) whose salary is expected on day, a
	// date in Lagos time, in id order after `after`, at most limit of them.
	// A salary day the month doesn't have falls on its last day.
	PaidOn(ctx context.Context, day time.Time, after uuid.UUID, limit int) ([]uuid.UUID, error)
}

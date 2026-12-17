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

// CustomerDirectory lets admin views find customers. Admins are never
// listed or returned.
type CustomerDirectory interface {
	// SearchCustomers returns customers newest first, after Before when set.
	SearchCustomers(ctx context.Context, q CustomerQuery) ([]Customer, error)
	// Customer returns ErrUserNotFound for an unknown id or an admin.
	Customer(ctx context.Context, id uuid.UUID) (Customer, error)
	// CustomersByID maps each id that is a customer to them.
	CustomersByID(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Customer, error)
	CountCustomers(ctx context.Context) (CustomerCounts, error)
}

// CustomerQuery pages through customers.
type CustomerQuery struct {
	// Search matches the email, first name, last name or full name,
	// ignoring case. Empty matches everyone.
	Search string
	Before *uuid.UUID
	Limit  int
}

// Customer is a customer as admins see them: the phone is masked.
type Customer struct {
	ID        uuid.UUID
	FirstName string
	LastName  string
	Email     string
	// Phone is masked, such as +234******4567; empty until set.
	Phone         string
	Country       string
	SalaryDay     int
	EmailVerified bool
	CreatedAt     time.Time
	ClosedAt      *time.Time
}

type CustomerCounts struct {
	// Registered counts every customer, closed ones included.
	Registered int
	Closed     int
}

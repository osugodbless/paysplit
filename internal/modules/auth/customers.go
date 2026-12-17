package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// customers finds customers for admin views.
type customers struct{ db database.Querier }

var _ contracts.CustomerDirectory = customers{}

const customerColumns = `id, first_name, last_name, email, COALESCE(phone, ''), COALESCE(country, ''), COALESCE(salary_day, 0),
	email_verified_at, created_at, closed_at`

func scanCustomer(row pgx.Row) (contracts.Customer, error) {
	var c contracts.Customer
	var verified *time.Time
	if err := row.Scan(&c.ID, &c.FirstName, &c.LastName, &c.Email, &c.Phone, &c.Country, &c.SalaryDay, &verified,
		&c.CreatedAt, &c.ClosedAt); err != nil {
		return contracts.Customer{}, err
	}
	c.EmailVerified = verified != nil
	if c.Phone != "" {
		c.Phone = maskPhone(c.Phone)
	}
	return c, nil
}

// likePattern matches s anywhere, with LIKE's wildcards taken literally.
func likePattern(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s) + "%"
}

func (d customers) SearchCustomers(ctx context.Context, q contracts.CustomerQuery) ([]contracts.Customer, error) {
	pattern := likePattern(strings.TrimSpace(q.Search))
	rows, err := database.FromContext(ctx, d.db).Query(ctx, `
		SELECT `+customerColumns+` FROM auth.users
		 WHERE role = 'user' AND ($1::uuid IS NULL OR id < $1)
		   AND (email ILIKE $2 OR first_name ILIKE $2 OR last_name ILIKE $2 OR first_name || ' ' || last_name ILIKE $2)
		 ORDER BY id DESC LIMIT $3`, q.Before, pattern, q.Limit)
	if err != nil {
		return nil, fmt.Errorf("search customers: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.Customer, error) { return scanCustomer(row) })
	if err != nil {
		return nil, fmt.Errorf("search customers: %w", err)
	}
	return out, nil
}

func (d customers) Customer(ctx context.Context, id uuid.UUID) (contracts.Customer, error) {
	c, err := scanCustomer(database.FromContext(ctx, d.db).QueryRow(ctx,
		`SELECT `+customerColumns+` FROM auth.users WHERE id = $1 AND role = 'user'`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return contracts.Customer{}, contracts.ErrUserNotFound
	}
	if err != nil {
		return contracts.Customer{}, fmt.Errorf("get customer: %w", err)
	}
	return c, nil
}

func (d customers) CustomersByID(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]contracts.Customer, error) {
	rows, err := database.FromContext(ctx, d.db).Query(ctx,
		`SELECT `+customerColumns+` FROM auth.users WHERE id = ANY($1) AND role = 'user'`, ids)
	if err != nil {
		return nil, fmt.Errorf("customers by id: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (contracts.Customer, error) { return scanCustomer(row) })
	if err != nil {
		return nil, fmt.Errorf("customers by id: %w", err)
	}
	out := make(map[uuid.UUID]contracts.Customer, len(found))
	for _, c := range found {
		out[c.ID] = c
	}
	return out, nil
}

func (d customers) CountCustomers(ctx context.Context) (contracts.CustomerCounts, error) {
	var c contracts.CustomerCounts
	if err := database.FromContext(ctx, d.db).QueryRow(ctx, `
		SELECT count(*), count(closed_at) FROM auth.users WHERE role = 'user'`).Scan(&c.Registered, &c.Closed); err != nil {
		return contracts.CustomerCounts{}, fmt.Errorf("count customers: %w", err)
	}
	return c, nil
}

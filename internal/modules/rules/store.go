package rules

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type rule struct {
	ID              uuid.UUID
	UserID          uuid.UUID
	Name            string
	DestinationType contracts.RuleDestinationType
	DestinationID   uuid.UUID
	Method          contracts.RuleMethod
	Amount          *int64
	BasisPoints     *int
	Priority        int
	Status          contracts.RuleStatus
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type store struct {
	db database.Querier
}

const ruleColumns = `id, user_id, name, destination_type, destination_id, method, amount, basis_points, priority, status,
	created_at, updated_at`

func scanRule(row pgx.Row) (rule, error) {
	var r rule
	err := row.Scan(&r.ID, &r.UserID, &r.Name, &r.DestinationType, &r.DestinationID, &r.Method, &r.Amount, &r.BasisPoints,
		&r.Priority, &r.Status, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

// lockUser serializes one user's rule changes until the transaction ends,
// so the rule count and percentage total hold under concurrent creates.
func (s *store) lockUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('rules:' || $1::text, 0))`, userID); err != nil {
		return fmt.Errorf("lock user rules: %w", err)
	}
	return nil
}

// totals counts the user's live rules and sums their basis points.
func (s *store) totals(ctx context.Context, userID uuid.UUID) (count int, basisPoints int, err error) {
	err = database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT count(*), coalesce(sum(basis_points), 0)
		  FROM rules.split_rules WHERE user_id = $1 AND deleted_at IS NULL`, userID).Scan(&count, &basisPoints)
	if err != nil {
		return 0, 0, fmt.Errorf("count rules: %w", err)
	}
	return count, basisPoints, nil
}

func (s *store) insert(ctx context.Context, r rule) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO rules.split_rules (`+ruleColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		r.ID, r.UserID, r.Name, r.DestinationType, r.DestinationID, r.Method, r.Amount, r.BasisPoints, r.Priority, r.Status,
		r.CreatedAt, r.UpdatedAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == pgerrcode.UniqueViolation && pg.ConstraintName == "split_rules_destination_key" {
		return contracts.ErrRuleExists
	}
	if err != nil {
		return fmt.Errorf("insert rule: %w", err)
	}
	return nil
}

// get returns the user's live rule, or ErrRuleNotFound.
func (s *store) get(ctx context.Context, userID, id uuid.UUID) (rule, error) {
	r, err := scanRule(database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT `+ruleColumns+` FROM rules.split_rules WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return rule{}, contracts.ErrRuleNotFound
	}
	if err != nil {
		return rule{}, fmt.Errorf("get rule: %w", err)
	}
	return r, nil
}

// byDestination returns the destination's live rule, or nil.
func (s *store) byDestination(ctx context.Context, userID uuid.UUID, t contracts.RuleDestinationType, id uuid.UUID) (*rule, error) {
	r, err := scanRule(database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT `+ruleColumns+` FROM rules.split_rules
		 WHERE user_id = $1 AND destination_type = $2 AND destination_id = $3 AND deleted_at IS NULL`, userID, t, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("rule by destination: %w", err)
	}
	return &r, nil
}

// list returns the user's live rules in execution order.
func (s *store) list(ctx context.Context, userID uuid.UUID) ([]rule, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+ruleColumns+` FROM rules.split_rules
		 WHERE user_id = $1 AND deleted_at IS NULL ORDER BY priority, created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	defer rows.Close()
	var out []rule
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, fmt.Errorf("list rules: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	return out, nil
}

// all returns every rule the user has had with when it was deleted: live
// ones in execution order, then deleted ones, newest deletion first.
func (s *store) all(ctx context.Context, userID uuid.UUID) ([]deletedRule, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT `+ruleColumns+`, deleted_at FROM rules.split_rules
		 WHERE user_id = $1
		 ORDER BY deleted_at DESC NULLS FIRST, priority, created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("all rules: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (deletedRule, error) {
		var r deletedRule
		err := row.Scan(&r.ID, &r.UserID, &r.Name, &r.DestinationType, &r.DestinationID, &r.Method, &r.Amount,
			&r.BasisPoints, &r.Priority, &r.Status, &r.CreatedAt, &r.UpdatedAt, &r.DeletedAt)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("all rules: %w", err)
	}
	return out, nil
}

type deletedRule struct {
	rule
	DeletedAt *time.Time
}

// active returns the user's live active rules in execution order.
func (s *store) active(ctx context.Context, userID uuid.UUID) ([]rule, error) {
	rs, err := s.list(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := rs[:0]
	for _, r := range rs {
		if r.Status == contracts.RuleActive {
			out = append(out, r)
		}
	}
	return out, nil
}

// setPriority moves the user's live rule to priority and returns it.
func (s *store) setPriority(ctx context.Context, userID, id uuid.UUID, priority int, now time.Time) (rule, error) {
	r, err := scanRule(database.FromContext(ctx, s.db).QueryRow(ctx, `
		UPDATE rules.split_rules SET priority = $3, updated_at = $4
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		RETURNING `+ruleColumns, id, userID, priority, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return rule{}, contracts.ErrRuleNotFound
	}
	if err != nil {
		return rule{}, fmt.Errorf("set rule priority: %w", err)
	}
	return r, nil
}

// setStatus moves the user's live rule to status and returns it.
func (s *store) setStatus(ctx context.Context, userID, id uuid.UUID, status contracts.RuleStatus, now time.Time) (rule, error) {
	r, err := scanRule(database.FromContext(ctx, s.db).QueryRow(ctx, `
		UPDATE rules.split_rules SET status = $3, updated_at = $4
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL
		RETURNING `+ruleColumns, id, userID, status, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return rule{}, contracts.ErrRuleNotFound
	}
	if err != nil {
		return rule{}, fmt.Errorf("set rule status: %w", err)
	}
	return r, nil
}

// pauseActive pauses every active rule of the user and returns their ids.
func (s *store) pauseActive(ctx context.Context, userID uuid.UUID, now time.Time) ([]uuid.UUID, error) {
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		UPDATE rules.split_rules SET status = 'paused', updated_at = $2
		 WHERE user_id = $1 AND status = 'active' AND deleted_at IS NULL
		RETURNING id`, userID, now)
	if err != nil {
		return nil, fmt.Errorf("pause active rules: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("pause active rules: %w", err)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return ids, nil
}

// softDelete hides the user's live rule from now on. The row is kept, so
// splits that ran it still show what it was.
func (s *store) softDelete(ctx context.Context, userID, id uuid.UUID, now time.Time) error {
	tag, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE rules.split_rules SET deleted_at = $3, updated_at = $3
		 WHERE id = $1 AND user_id = $2 AND deleted_at IS NULL`, id, userID, now)
	if err != nil {
		return fmt.Errorf("delete rule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return contracts.ErrRuleNotFound
	}
	return nil
}

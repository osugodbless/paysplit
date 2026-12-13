package reporting

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type store struct {
	db database.Querier
}

// insert adds r unless its source already has a row.
func (s *store) insert(ctx context.Context, r row) error {
	var category *string
	if r.Category != "" {
		category = &r.Category
	}
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO reporting.transactions (id, user_id, source, source_id, type, status, amount, reference, description,
		       category, source_name, destination_type, destination_id, destination_name, occurred_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		ON CONFLICT (source, source_id) DO NOTHING`,
		r.ID, r.UserID, r.Source, r.SourceID, r.Type, r.Status, r.Amount, r.Reference, r.Description, category,
		r.SourceName, r.DestinationType, r.DestinationID, r.DestinationName, r.OccurredAt, r.UpdatedAt); err != nil {
		return fmt.Errorf("record transaction: %w", err)
	}
	return nil
}

// progress moves a row forward: from pending or retrying to any status,
// from successful only to reversed. Anything else is left as it is.
func (s *store) progress(ctx context.Context, source contracts.TransactionSource, sourceID uuid.UUID,
	status contracts.TransactionStatus, reference string, now time.Time) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		UPDATE reporting.transactions
		   SET status = $3, reference = COALESCE(NULLIF($4, ''), reference), updated_at = $5
		 WHERE source = $1 AND source_id = $2
		   AND (status IN ('pending', 'retrying') OR (status = 'successful' AND $3 = 'reversed'))
		   AND (status <> $3 OR reference <> COALESCE(NULLIF($4, ''), reference))`,
		source, sourceID, status, reference, now); err != nil {
		return fmt.Errorf("progress transaction: %w", err)
	}
	return nil
}

// list returns up to f.Limit of the user's rows matching f, newest first.
func (s *store) list(ctx context.Context, userID uuid.UUID, f contracts.TransactionFilter) ([]row, error) {
	var search *string
	if f.Search != "" {
		p := "%" + likeEscaper.Replace(f.Search) + "%"
		search = &p
	}
	rows, err := database.FromContext(ctx, s.db).Query(ctx, `
		SELECT id, user_id, source, source_id, type, status, amount, reference, description, COALESCE(category, ''),
		       source_name, destination_type, destination_id, destination_name, occurred_at, updated_at
		  FROM reporting.transactions t
		 WHERE user_id = $1
		   AND ($2::text IS NULL OR type = $2)
		   AND ($3::text IS NULL OR status = $3)
		   AND ($4::uuid IS NULL OR destination_id = $4)
		   AND ($5::timestamptz IS NULL OR occurred_at >= $5)
		   AND ($6::timestamptz IS NULL OR occurred_at < $6)
		   AND ($7::text IS NULL OR reference ILIKE $7 ESCAPE '\' OR description ILIKE $7 ESCAPE '\')
		   AND ($8::uuid IS NULL OR (occurred_at, id) <
		        (SELECT b.occurred_at, b.id FROM reporting.transactions b WHERE b.id = $8 AND b.user_id = $1))
		 ORDER BY occurred_at DESC, id DESC
		 LIMIT $9`,
		userID, nullable(string(f.Type)), nullable(string(f.Status)), f.DestinationID, f.From, f.To, search, f.Before, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("transactions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(rw pgx.CollectableRow) (row, error) {
		var r row
		err := rw.Scan(&r.ID, &r.UserID, &r.Source, &r.SourceID, &r.Type, &r.Status, &r.Amount, &r.Reference, &r.Description,
			&r.Category, &r.SourceName, &r.DestinationType, &r.DestinationID, &r.DestinationName, &r.OccurredAt, &r.UpdatedAt)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("transactions: %w", err)
	}
	return out, nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

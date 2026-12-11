package audit

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

// store reads and writes audit.audit_logs. It has no update or delete
// method, and the table's trigger rejects both anyway.
type store struct {
	db database.Querier
}

// insert writes r, inside the unit of work in ctx if there is one.
func (s *store) insert(ctx context.Context, r row) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO audit.audit_logs
			(id, occurred_at, actor_type, actor_id, action, entity_type, entity_id,
			 request_id, ip, user_agent, metadata)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		r.ID, r.OccurredAt, r.ActorType, r.ActorID, r.Action, r.EntityType, r.EntityID,
		r.RequestID, r.IP, r.UserAgent, r.Metadata,
	)
	if err != nil {
		return fmt.Errorf("insert audit log: %w", mapError(err))
	}
	return nil
}

// mapError turns a PostgreSQL error into a contracts kind, keeping the
// SQLSTATE and constraint in the message, so callers never see pgx types.
// Other errors (a cancelled context, a lost connection) pass through.
func mapError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	kind := errors.New("database error")
	switch pgErr.Code {
	case pgerrcode.UniqueViolation:
		kind = contracts.ErrConflict
	case pgerrcode.CheckViolation, pgerrcode.NotNullViolation,
		pgerrcode.CharacterNotInRepertoire, pgerrcode.UntranslatableCharacter,
		pgerrcode.StringDataRightTruncationDataException:
		kind = contracts.ErrInvalidInput
	}
	return fmt.Errorf("%w (SQLSTATE %s, constraint %q)", kind, pgErr.Code, pgErr.ConstraintName)
}

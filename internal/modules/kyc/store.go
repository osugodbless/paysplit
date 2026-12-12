package kyc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
)

type store struct {
	db database.Querier
}

// lockUser serializes one user's KYC changes until the transaction ends;
// it works before the profile row exists.
func (s *store) lockUser(ctx context.Context, userID uuid.UUID) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('kyc:' || $1::text, 0))`, userID); err != nil {
		return fmt.Errorf("lock user kyc: %w", err)
	}
	return nil
}

// get returns the user's profile, or a not-started one if there is none.
func (s *store) get(ctx context.Context, userID uuid.UUID) (profile, error) {
	p := profile{UserID: userID}
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT status, method, identifier_last4, identity_verified_at, liveness_verified_at, provider,
		       provider_reference, reason, approved_at, identity_hash, created_at, updated_at
		  FROM kyc.profiles WHERE user_id = $1`, userID).Scan(&p.Status, &p.Method, &p.Last4, &p.IdentityAt,
		&p.LivenessAt, &p.Provider, &p.ProviderRef, &p.Reason, &p.ApprovedAt, &p.IdentityHash, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		p.Status = contracts.KYCNotStarted
		return p, nil
	}
	if err != nil {
		return profile{}, fmt.Errorf("get kyc profile: %w", err)
	}
	return p, nil
}

func (s *store) save(ctx context.Context, p profile) error {
	_, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO kyc.profiles (user_id, status, method, identifier_last4, identity_verified_at, liveness_verified_at,
		                          provider, provider_reference, reason, approved_at, identity_hash, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (user_id) DO UPDATE SET status = $2, method = $3, identifier_last4 = $4, identity_verified_at = $5,
		       liveness_verified_at = $6, provider = $7, provider_reference = $8, reason = $9, approved_at = $10,
		       identity_hash = $11, updated_at = $13`,
		p.UserID, p.Status, p.Method, p.Last4, p.IdentityAt, p.LivenessAt, p.Provider, p.ProviderRef, p.Reason,
		p.ApprovedAt, p.IdentityHash, p.CreatedAt, p.UpdatedAt)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == pgerrcode.UniqueViolation && pg.ConstraintName == "profiles_identity_hash_key" {
		return contracts.ErrIdentityInUse
	}
	if err != nil {
		return fmt.Errorf("save kyc profile: %w", err)
	}
	return nil
}

// identityOwner returns the user whose verified identity has this hash.
func (s *store) identityOwner(ctx context.Context, hash []byte) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT user_id FROM kyc.profiles WHERE identity_hash = $1`, hash).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("find identity owner: %w", err)
	}
	return id, true, nil
}

// countAttempts counts the user's identity attempts since, leaving out
// those the provider never answered.
func (s *store) countAttempts(ctx context.Context, userID uuid.UUID, since time.Time) (int, error) {
	var n int
	err := database.FromContext(ctx, s.db).QueryRow(ctx, `
		SELECT count(*) FROM kyc.identity_attempts
		 WHERE user_id = $1 AND created_at > $2 AND outcome <> 'unavailable'`, userID, since).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count identity attempts: %w", err)
	}
	return n, nil
}

func (s *store) insertAttempt(ctx context.Context, a attempt) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx, `
		INSERT INTO kyc.identity_attempts (id, user_id, method, identifier_last4, outcome, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, a.ID, a.UserID, a.Method, a.Last4, a.Outcome, a.CreatedAt); err != nil {
		return fmt.Errorf("insert identity attempt: %w", err)
	}
	return nil
}

func (s *store) finishAttempt(ctx context.Context, id uuid.UUID, outcome string) error {
	if _, err := database.FromContext(ctx, s.db).Exec(ctx,
		`UPDATE kyc.identity_attempts SET outcome = $2 WHERE id = $1`, id, outcome); err != nil {
		return fmt.Errorf("finish identity attempt: %w", err)
	}
	return nil
}

func (s *store) limits(ctx context.Context, tier int) (perTransaction, perDay int64, err error) {
	err = database.FromContext(ctx, s.db).QueryRow(ctx,
		`SELECT per_transaction, per_day FROM kyc.tier_limits WHERE tier = $1`, tier).Scan(&perTransaction, &perDay)
	if err != nil {
		return 0, 0, fmt.Errorf("get tier %d limits: %w", tier, err)
	}
	return perTransaction, perDay, nil
}

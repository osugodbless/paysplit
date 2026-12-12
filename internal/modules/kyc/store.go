package kyc

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
		       provider_reference, reason, approved_at, created_at, updated_at
		  FROM kyc.profiles WHERE user_id = $1`, userID).Scan(&p.Status, &p.Method, &p.Last4, &p.IdentityAt,
		&p.LivenessAt, &p.Provider, &p.ProviderRef, &p.Reason, &p.ApprovedAt, &p.CreatedAt, &p.UpdatedAt)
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
		                          provider, provider_reference, reason, approved_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (user_id) DO UPDATE SET status = $2, method = $3, identifier_last4 = $4, identity_verified_at = $5,
		       liveness_verified_at = $6, provider = $7, provider_reference = $8, reason = $9, approved_at = $10,
		       updated_at = $12`,
		p.UserID, p.Status, p.Method, p.Last4, p.IdentityAt, p.LivenessAt, p.Provider, p.ProviderRef, p.Reason,
		p.ApprovedAt, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("save kyc profile: %w", err)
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

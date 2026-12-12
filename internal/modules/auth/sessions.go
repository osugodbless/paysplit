package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	accessTTL  = 15 * time.Minute
	refreshTTL = 30 * 24 * time.Hour
	// maxTokenLen bounds tokens before hashing; real ones are 43 characters.
	maxTokenLen = 128
)

var _ contracts.SessionVerifier = (*AuthService)(nil)

// randomToken returns 32 random bytes, base64url without padding.
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// issueSession stores a new session in the family and returns its tokens.
// The access token never outlives the family.
func (s *AuthService) issueSession(ctx context.Context, userID, familyID uuid.UUID, now, familyEnd time.Time) (contracts.TokenPair, error) {
	access, err := s.newToken()
	if err != nil {
		return contracts.TokenPair{}, fmt.Errorf("generate access token: %w", err)
	}
	refresh, err := s.newToken()
	if err != nil {
		return contracts.TokenPair{}, fmt.Errorf("generate refresh token: %w", err)
	}
	id, err := s.newID()
	if err != nil {
		return contracts.TokenPair{}, fmt.Errorf("generate session id: %w", err)
	}
	accessEnd := now.Add(accessTTL)
	if accessEnd.After(familyEnd) {
		accessEnd = familyEnd
	}
	if err := s.store.CreateSession(ctx, &contracts.Session{
		ID: id, FamilyID: familyID, UserID: userID,
		AccessHash: hashToken(access), RefreshHash: hashToken(refresh),
		AccessExpiresAt: accessEnd, RefreshExpiresAt: familyEnd, CreatedAt: now,
	}); err != nil {
		return contracts.TokenPair{}, err
	}
	return contracts.TokenPair{
		AccessToken: access, RefreshToken: refresh, AccessExpiresAt: accessEnd, RefreshExpiresAt: familyEnd,
	}, nil
}

// startSession opens a new login family for the user.
func (s *AuthService) startSession(ctx context.Context, user *contracts.User) (contracts.TokenPair, error) {
	familyID, err := s.newID()
	if err != nil {
		return contracts.TokenPair{}, fmt.Errorf("generate session family id: %w", err)
	}
	var pair contracts.TokenPair
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		var err error
		if pair, err = s.issueSession(ctx, user.ID, familyID, now, now.Add(refreshTTL)); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{
			ActorType: contracts.ActorUser, ActorID: user.ID, Action: "auth.login",
			EntityType: "session", EntityID: familyID,
		})
	})
	return pair, err
}

func (s *AuthService) VerifyAccessToken(ctx context.Context, token string) (contracts.Principal, error) {
	if token == "" || len(token) > maxTokenLen {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	p, err := s.store.PrincipalByAccess(ctx, hashToken(token), s.clock.Now())
	if errors.Is(err, contracts.ErrSessionNotFound) {
		return contracts.Principal{}, contracts.ErrInvalidSession
	}
	if err != nil {
		return contracts.Principal{}, fmt.Errorf("verify access token: %w", err)
	}
	return p, nil
}

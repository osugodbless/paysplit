package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	accessTTL  = 15 * time.Minute
	refreshTTL = 30 * 24 * time.Hour
	// refreshGrace is how long a rotated refresh token still works for a
	// client that lost the response, as long as the token that replaced it
	// is unused.
	refreshGrace = 30 * time.Second
	// maxTokenLen bounds tokens before hashing; real ones are 43 characters.
	maxTokenLen = 128
)

const refreshReusedMessage = "A sign-in token for your PaySplit account was used twice, so we signed that " +
	"session out. If you didn't just lose your connection, change your password."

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

// issueSession stores a new session in the family, replacing parent if it is
// set, and returns its tokens.
// The access token never outlives the family.
func (s *AuthService) issueSession(ctx context.Context, userID, familyID uuid.UUID, parent *uuid.UUID, userAgent string, now, familyEnd time.Time) (contracts.TokenPair, error) {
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
	// Return the times exactly as PostgreSQL stores them, in UTC.
	now, familyEnd = now.Truncate(time.Microsecond).UTC(), familyEnd.Truncate(time.Microsecond).UTC()
	accessEnd := now.Add(accessTTL)
	if accessEnd.After(familyEnd) {
		accessEnd = familyEnd
	}
	if err := s.store.CreateSession(ctx, &contracts.Session{
		ID: id, FamilyID: familyID, UserID: userID,
		AccessHash: hashToken(access), RefreshHash: hashToken(refresh),
		AccessExpiresAt: accessEnd, RefreshExpiresAt: familyEnd, CreatedAt: now, ParentID: parent,
		UserAgent: userAgent,
	}); err != nil {
		return contracts.TokenPair{}, err
	}
	return contracts.TokenPair{
		AccessToken: access, RefreshToken: refresh, AccessExpiresAt: accessEnd, RefreshExpiresAt: familyEnd,
	}, nil
}

// Every change to a user's sessions holds the user's row lock first. A
// revoke then sees every session, even one a concurrent refresh is adding,
// and concurrent revokes cannot deadlock.

// startSession opens a new login family for the user. It must run inside a
// unit of work holding the user's lock. A login from a user agent the user
// hasn't signed in from in newDeviceWindow alerts the owner; the very
// first login doesn't.
func (s *AuthService) startSession(ctx context.Context, user *contracts.User, now time.Time) (contracts.TokenPair, error) {
	familyID, err := s.newID()
	if err != nil {
		return contracts.TokenPair{}, fmt.Errorf("generate session family id: %w", err)
	}
	var userAgent string
	if c, ok := httpx.ClientFrom(ctx); ok {
		userAgent = c.UserAgent
	}
	seen, known, err := s.store.SessionHistory(ctx, user.ID, userAgent, now.Add(-newDeviceWindow))
	if err != nil {
		return contracts.TokenPair{}, err
	}
	pair, err := s.issueSession(ctx, user.ID, familyID, nil, userAgent, now, now.Add(refreshTTL))
	if err != nil {
		return contracts.TokenPair{}, err
	}
	if err := s.auditor.Record(ctx, contracts.AuditEvent{
		ActorType: actorOf(user.Role), ActorID: user.ID, Action: "auth.login",
		EntityType: "session", EntityID: familyID,
	}); err != nil {
		return contracts.TokenPair{}, err
	}
	if seen && !known {
		err = s.notifier.Notify(ctx, contracts.Notification{
			UserID: user.ID, Type: contracts.NotifySecurityAlert, EventKey: "new_login:" + familyID.String(),
			Data: map[string]string{"message": newDeviceMessage(userAgent, now)},
		})
	}
	return pair, err
}

// Refresh rotates a live refresh token. Presenting one that was already
// rotated revokes the family, alerts the owner and still fails the call.
func (s *AuthService) Refresh(ctx context.Context, refreshToken string) (contracts.TokenPair, error) {
	return s.refresh(ctx, refreshToken, contracts.RoleUser)
}

// AdminRefresh is Refresh for admin sessions.
func (s *AuthService) AdminRefresh(ctx context.Context, refreshToken string) (contracts.TokenPair, error) {
	return s.refresh(ctx, refreshToken, contracts.RoleAdmin)
}

// refresh rotates a refresh token whose user has the role; any other
// user's token is an invalid session, so neither kind of session can be
// refreshed through the other's endpoint.
func (s *AuthService) refresh(ctx context.Context, refreshToken string, role contracts.Role) (contracts.TokenPair, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		v := validator.NewValidator()
		v.AddError("refresh_token", "Refresh token is required")
		return contracts.TokenPair{}, validator.NewValidatorError(v.Errors)
	}
	if len(refreshToken) > maxTokenLen {
		return contracts.TokenPair{}, contracts.ErrInvalidSession
	}

	var (
		pair   contracts.TokenPair
		result error
	)
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		result = nil
		hash := hashToken(refreshToken)
		owner, err := s.store.SessionOwner(ctx, hash)
		if errors.Is(err, contracts.ErrSessionNotFound) {
			result = contracts.ErrInvalidSession
			return nil
		}
		if err != nil {
			return err
		}
		err = s.store.LockUser(ctx, owner)
		var (
			sess *contracts.Session
			user *contracts.User
		)
		if err == nil {
			user, err = s.store.GetUserByID(ctx, owner)
		}
		if err == nil && (user.Role != role || user.ClosedAt != nil) {
			result = contracts.ErrInvalidSession
			return nil
		}
		if err == nil {
			sess, err = s.store.LockSessionByRefresh(ctx, hash)
		}
		if errors.Is(err, contracts.ErrUserNotFound) || errors.Is(err, contracts.ErrSessionNotFound) {
			// The account was deleted after the lookup.
			result = contracts.ErrInvalidSession
			return nil
		}
		if err != nil {
			return err
		}
		now := s.clock.Now()
		switch {
		case sess.RevokedAt != nil, !now.Before(sess.RefreshExpiresAt):
			result = contracts.ErrInvalidSession
			return nil
		case sess.RotatedAt != nil:
			retry, err := s.isRetry(ctx, sess, now)
			if err != nil || retry {
				// A retry gets a new pair beside the one it lost.
				if err == nil {
					pair, err = s.issueSession(ctx, sess.UserID, sess.FamilyID, &sess.ID, sess.UserAgent, now, sess.RefreshExpiresAt)
				}
				return err
			}
			result = contracts.ErrInvalidSession
			return s.refreshReused(ctx, sess, now)
		}
		err = s.store.MarkSessionRotated(ctx, sess.ID, now)
		if errors.Is(err, contracts.ErrSessionNotFound) {
			// Another refresh rotated it first; a not-found must not reach the client.
			result = contracts.ErrInvalidSession
			return nil
		}
		if err != nil {
			return err
		}
		pair, err = s.issueSession(ctx, sess.UserID, sess.FamilyID, &sess.ID, sess.UserAgent, now, sess.RefreshExpiresAt)
		return err
	})
	if err != nil {
		return contracts.TokenPair{}, fmt.Errorf("refresh: %w", err)
	}
	return pair, result
}

// isRetry reports whether a rotated refresh token is a client retrying its
// latest refresh: within refreshGrace of the rotation, and before the token
// that replaced it was itself used. Anything else is reuse.
func (s *AuthService) isRetry(ctx context.Context, sess *contracts.Session, now time.Time) (bool, error) {
	if !now.Before(sess.RotatedAt.Add(refreshGrace)) {
		return false, nil
	}
	replaced, err := s.store.ReplacementRotated(ctx, sess.ID)
	return !replaced, err
}

func (s *AuthService) refreshReused(ctx context.Context, sess *contracts.Session, now time.Time) error {
	if err := s.store.RevokeFamily(ctx, sess.FamilyID, now); err != nil {
		return err
	}
	if err := s.auditor.Record(ctx, contracts.AuditEvent{
		ActorType: contracts.ActorAnonymous, Action: "auth.refresh_token_reused",
		EntityType: "session", EntityID: sess.FamilyID,
	}); err != nil {
		return err
	}
	return s.notifier.Notify(ctx, contracts.Notification{
		UserID: sess.UserID, Type: contracts.NotifySecurityAlert, EventKey: "refresh_reuse:" + sess.FamilyID.String(),
		Data: map[string]string{"message": refreshReusedMessage},
	})
}

func (s *AuthService) Logout(ctx context.Context, p contracts.Principal) error {
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.LockUser(ctx, p.UserID); err != nil {
			return err
		}
		if err := s.store.RevokeFamily(ctx, p.FamilyID, s.clock.Now()); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{
			ActorType: actorOf(p.Role), ActorID: p.UserID, Action: "auth.logout",
			EntityType: "session", EntityID: p.FamilyID,
		})
	})
	if err != nil {
		return fmt.Errorf("logout: %w", err)
	}
	return nil
}

func (s *AuthService) LogoutAll(ctx context.Context, p contracts.Principal) error {
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.LockUser(ctx, p.UserID); err != nil {
			return err
		}
		if err := s.store.RevokeUserSessions(ctx, p.UserID, s.clock.Now()); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{
			ActorType: actorOf(p.Role), ActorID: p.UserID, Action: "auth.logout_all",
			EntityType: "user", EntityID: p.UserID,
		})
	})
	if err != nil {
		return fmt.Errorf("logout all: %w", err)
	}
	return nil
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

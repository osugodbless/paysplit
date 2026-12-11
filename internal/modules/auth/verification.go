package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	codeDigits      = 6
	codeTTL         = 15 * time.Minute
	maxCodeAttempts = 5
	// Resend limits keep an inbox from flooding and cap guesses at
	// maxCodesPerDay * maxCodeAttempts a day.
	resendCooldown = time.Minute
	maxCodesPerDay = 10
)

// randomCode returns six uniformly random digits.
func randomCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// hashCode binds the code to its token, so equal codes hash differently.
func hashCode(tokenID uuid.UUID, code string) []byte {
	h := sha256.New()
	h.Write(tokenID[:])
	h.Write([]byte(code))
	return h.Sum(nil)
}

// issueCode replaces the user's live code and emails the new one. It
// reports false, sending nothing, when a concurrent request issued first.
func (s *AuthService) issueCode(ctx context.Context, userID uuid.UUID, now time.Time) (bool, error) {
	code, err := s.newCode()
	if err != nil {
		return false, fmt.Errorf("generate code: %w", err)
	}
	id, err := s.newID()
	if err != nil {
		return false, fmt.Errorf("generate token id: %w", err)
	}
	if err := s.store.ConsumeLiveTokens(ctx, userID, contracts.TokenEmailVerification, now); err != nil {
		return false, err
	}
	err = s.store.InsertToken(ctx, &contracts.Token{
		ID: id, UserID: userID, Purpose: contracts.TokenEmailVerification,
		CodeHash: hashCode(id, code), ExpiresAt: now.Add(codeTTL), CreatedAt: now,
	})
	if errors.Is(err, contracts.ErrLiveTokenExists) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	err = s.notifier.Notify(ctx, contracts.Notification{
		UserID: userID, Type: contracts.NotifyEmailVerification, EventKey: id.String(),
		Data: map[string]string{"code": code, "minutes": strconv.Itoa(int(codeTTL / time.Minute))},
	})
	return err == nil, err
}

// VerifyEmail marks the email verified and queues the welcome notice. A
// wrong guess is saved even though the call fails, and the fifth burns the
// code.
func (s *AuthService) VerifyEmail(ctx context.Context, in contracts.VerifyEmailInput) error {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	code := strings.TrimSpace(in.Code)
	v := validator.NewValidator()
	v.Check(email != "", "email", "Email is required")
	v.Check(isCode(code), "code", "Code must be 6 digits")
	if !v.Valid() {
		return validator.NewValidatorError(v.Errors)
	}

	var result error
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		result = nil
		user, err := s.store.GetUserByEmail(ctx, email)
		if errors.Is(err, contracts.ErrUserNotFound) {
			result = contracts.ErrInvalidVerificationCode
			return nil
		}
		if err != nil {
			return err
		}
		tok, err := s.store.LockLiveToken(ctx, user.ID, contracts.TokenEmailVerification)
		if errors.Is(err, contracts.ErrTokenNotFound) {
			result = contracts.ErrInvalidVerificationCode
			return nil
		}
		if err != nil {
			return err
		}

		now := s.clock.Now()
		switch {
		case !now.Before(tok.ExpiresAt):
			tok.ConsumedAt = &now
			result = contracts.ErrInvalidVerificationCode
			return s.store.UpdateToken(ctx, tok)
		case subtle.ConstantTimeCompare(tok.CodeHash, hashCode(tok.ID, code)) != 1:
			tok.Attempts++
			result = contracts.ErrInvalidVerificationCode
			if tok.Attempts < maxCodeAttempts {
				return s.store.UpdateToken(ctx, tok)
			}
			tok.ConsumedAt = &now
			if err := s.store.UpdateToken(ctx, tok); err != nil {
				return err
			}
			return s.auditor.Record(ctx, contracts.AuditEvent{
				ActorType: contracts.ActorAnonymous, Action: "auth.verification_code_burned",
				EntityType: "user", EntityID: user.ID,
			})
		}

		tok.ConsumedAt = &now
		if err := s.store.UpdateToken(ctx, tok); err != nil {
			return err
		}
		if err := s.store.MarkEmailVerified(ctx, user.ID, now); err != nil {
			return err
		}
		if err := s.auditor.Record(ctx, contracts.AuditEvent{
			ActorType: contracts.ActorUser, ActorID: user.ID, Action: "auth.email_verified",
			EntityType: "user", EntityID: user.ID,
		}); err != nil {
			return err
		}
		return s.notifier.Notify(ctx, contracts.Notification{
			UserID: user.ID, Type: contracts.NotifyWelcome, EventKey: "email_verified",
		})
	})
	if err != nil {
		return fmt.Errorf("verify email: %w", err)
	}
	return result
}

// ResendVerification sends a new code to an unverified account, at most once
// a minute and maxCodesPerDay times a day. Unknown and verified emails get
// the same nil.
func (s *AuthService) ResendVerification(ctx context.Context, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	v := validator.NewValidator()
	v.Check(email != "", "email", "Email is required")
	if email != "" {
		v.Check(len(email) <= maxEmailBytes && validator.Matches(email, validator.EmailRX),
			"email", "Email address is not valid")
	}
	if !v.Valid() {
		return validator.NewValidatorError(v.Errors)
	}

	err := s.uow.Do(ctx, func(ctx context.Context) error {
		user, err := s.store.GetUserByEmail(ctx, email)
		if errors.Is(err, contracts.ErrUserNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if user.EmailVerifiedAt != nil {
			return nil
		}
		// Read the recent codes only once concurrent resends have finished.
		if err := s.store.LockUser(ctx, user.ID); err != nil {
			return err
		}
		now := s.clock.Now()
		n, latest, err := s.store.RecentTokens(ctx, user.ID, contracts.TokenEmailVerification, now.Add(-24*time.Hour))
		if err != nil {
			return err
		}
		if n >= maxCodesPerDay || (n > 0 && now.Sub(latest) < resendCooldown) {
			return nil
		}
		_, err = s.issueCode(ctx, user.ID, now)
		return err
	})
	if err != nil {
		return fmt.Errorf("resend verification: %w", err)
	}
	return nil
}

func isCode(s string) bool {
	if len(s) != codeDigits {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

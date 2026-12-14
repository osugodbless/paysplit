package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// adminCountry is where admins' phone numbers are checked.
const adminCountry = "NG"

// AdminProfile returns the signed-in admin's account.
func (s *AuthService) AdminProfile(ctx context.Context, p contracts.Principal) (*contracts.User, error) {
	user, err := s.store.GetUserByID(ctx, p.UserID)
	if err != nil {
		return nil, fmt.Errorf("admin profile: %w", err)
	}
	if user.Role != contracts.RoleAdmin {
		return nil, contracts.ErrAdminRequired
	}
	return user, nil
}

// UpdateAdminProfile changes an admin's names and phone, audited with the
// names of the fields changed.
func (s *AuthService) UpdateAdminProfile(ctx context.Context, p contracts.Principal, in contracts.UpdateAdminProfileInput) (*contracts.User, error) {
	if in.FirstName == nil && in.LastName == nil && in.Phone == nil {
		return nil, validator.NewValidatorError(map[string]string{"body": "Send at least one of first_name, last_name or phone"})
	}
	if _, err := s.AdminProfile(ctx, p); err != nil {
		return nil, err
	}
	if _, err := s.UpdateProfile(ctx, p, contracts.UpdateProfileInput{FirstName: in.FirstName, LastName: in.LastName, Phone: in.Phone,
		CurrentPassword: in.CurrentPassword}); err != nil {
		return nil, err
	}
	return s.AdminProfile(ctx, p)
}

// CreateAdmin adds an admin whose email counts as verified: admins are
// created by an operator, not by signing up.
func (s *AuthService) CreateAdmin(ctx context.Context, in contracts.CreateAdminInput) (*contracts.User, error) {
	email := strings.ToLower(strings.TrimSpace(in.Email))
	first, last := strings.TrimSpace(in.FirstName), strings.TrimSpace(in.LastName)
	v := validator.NewValidator()
	v.Check(email != "" && len(email) <= maxEmailBytes && validator.Matches(email, validator.EmailRX), "email", "Email address is not valid")
	checkName(v, "first_name", "First name", first)
	checkName(v, "last_name", "Last name", last)
	phone, ok := normalizePhone(adminCountry, in.Phone)
	v.Check(ok, "phone", "Enter a valid Nigerian mobile number, such as 0803 123 4567")
	if p := passwordProblem(in.Password, email); p != "" {
		v.AddError("password", p)
	}
	if !v.Valid() {
		return nil, validator.NewValidatorError(v.Errors)
	}
	hash, err := s.hasher.Hash(in.Password)
	if err != nil {
		return nil, fmt.Errorf("create admin: %w", err)
	}
	id, err := s.newID()
	if err != nil {
		return nil, fmt.Errorf("create admin: user id: %w", err)
	}
	now := s.clock.Now().UTC()
	user := &contracts.User{ID: id, FirstName: first, LastName: last, Email: email, PasswordHash: hash, EmailVerifiedAt: &now,
		CreatedAt: now, UpdatedAt: now, Role: contracts.RoleAdmin}
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.CreateUser(ctx, user); err != nil {
			return err
		}
		if err := s.store.UpdateProfile(ctx, id, contracts.ProfileUpdate{FirstName: first, LastName: last, Country: adminCountry,
			Phone: phone, At: now}); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{ActorType: contracts.ActorSystem, Action: "auth.admin_created",
			EntityType: "user", EntityID: id})
	})
	if errors.Is(err, contracts.ErrUserAlreadyExists) {
		return nil, contracts.ErrUserAlreadyExists
	}
	if err != nil {
		return nil, fmt.Errorf("create admin: %w", err)
	}
	user.Country, user.Phone = adminCountry, phone
	return user, nil
}

package auth

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

// onboardingOrder lists the steps in the order users complete them.
var onboardingOrder = []string{contracts.StepEmail, contracts.StepProfile, contracts.StepKYC, contracts.StepSalaryAccount}

// Profile returns the caller's profile and how far onboarding has got.
func (s *AuthService) Profile(ctx context.Context, p contracts.Principal) (*contracts.Profile, error) {
	user, err := s.store.GetUserByID(ctx, p.UserID)
	if err != nil {
		return nil, fmt.Errorf("profile: %w", err)
	}
	progress, err := s.onboarding(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("profile: %w", err)
	}
	profile := &contracts.Profile{User: *user, Onboarding: progress}
	if user.SalaryDay != 0 {
		next := nextSalaryDate(user.SalaryDay, s.clock.Now())
		profile.NextSalaryDate = &next
	}
	return profile, nil
}

// UpdateProfile changes the fields that are set. Country and phone are
// checked together: a new country needs a phone valid there, and a new
// phone is checked against the new or current country.
func (s *AuthService) UpdateProfile(ctx context.Context, p contracts.Principal, in contracts.UpdateProfileInput) (*contracts.Profile, error) {
	if in.FirstName == nil && in.LastName == nil && in.Country == nil && in.Phone == nil && in.SalaryDay == nil {
		return nil, validator.NewValidatorError(map[string]string{"body": "Send at least one of first_name, last_name, country, phone or salary_day"})
	}
	user, err := s.store.GetUserByID(ctx, p.UserID)
	if err != nil {
		return nil, fmt.Errorf("update profile: %w", err)
	}
	_, changed, err := applyProfile(user, in)
	if err != nil {
		return nil, fmt.Errorf("update profile: %w", err)
	}
	// Hash outside the unit of work, so the user row isn't locked meanwhile.
	var passwordOK bool
	if sensitive(user, changed) {
		if in.CurrentPassword == "" {
			return nil, validator.NewValidatorError(map[string]string{
				"current_password": "Enter your password to change your phone number or country"})
		}
		if passwordOK, err = s.hasher.Verify(user.PasswordHash, in.CurrentPassword); err != nil {
			return nil, fmt.Errorf("update profile: %w", err)
		}
	}
	var denied error
	err = s.uow.Do(ctx, func(ctx context.Context) error {
		if err := s.store.LockUser(ctx, p.UserID); err != nil {
			return err
		}
		user, err := s.store.GetUserByID(ctx, p.UserID)
		if err != nil {
			return err
		}
		next, changed, err := applyProfile(user, in)
		if err != nil {
			return err
		}
		if len(changed) == 0 {
			return nil
		}
		if sensitive(user, changed) {
			if in.CurrentPassword == "" {
				// The phone or country was set while this request waited.
				return validator.NewValidatorError(map[string]string{
					"current_password": "Enter your password to change your phone number or country"})
			}
			if denied, err = s.reauth(ctx, user, passwordOK); err != nil || denied != nil {
				return err
			}
		}
		next.At = s.clock.Now().UTC()
		if err := s.store.UpdateProfile(ctx, user.ID, next); err != nil {
			return err
		}
		return s.auditor.Record(ctx, contracts.AuditEvent{
			ActorType: actorOf(user.Role), ActorID: user.ID, Action: "auth.profile_updated",
			EntityType: "user", EntityID: user.ID,
			Metadata: map[string]string{"fields": strings.Join(changed, ",")},
		})
	})
	if err != nil {
		return nil, fmt.Errorf("update profile: %w", err)
	}
	if denied != nil {
		return nil, denied
	}
	return s.Profile(ctx, p)
}

// sensitive reports whether the change replaces a phone or country already
// set: those need the current password. Setting them the first time doesn't.
func sensitive(user *contracts.User, changed []string) bool {
	for _, f := range changed {
		if (f == "phone" && user.Phone != "") || (f == "country" && user.Country != "") {
			return true
		}
	}
	return false
}

// applyProfile validates in against the current user and returns the new
// state and the names of the fields that change.
func applyProfile(user *contracts.User, in contracts.UpdateProfileInput) (contracts.ProfileUpdate, []string, error) {
	next := contracts.ProfileUpdate{FirstName: user.FirstName, LastName: user.LastName, Country: user.Country, Phone: user.Phone, SalaryDay: user.SalaryDay}
	v := validator.NewValidator()
	if in.FirstName != nil {
		next.FirstName = strings.TrimSpace(*in.FirstName)
		checkName(v, "first_name", "First name", next.FirstName)
	}
	if in.LastName != nil {
		next.LastName = strings.TrimSpace(*in.LastName)
		checkName(v, "last_name", "Last name", next.LastName)
	}
	if in.Country != nil {
		next.Country = strings.ToUpper(strings.TrimSpace(*in.Country))
		switch _, ok := countries[next.Country]; {
		case next.Country == "":
			v.AddError("country", "Country is required")
		case !ok:
			v.AddError("country", "PaySplit isn't available in this country yet")
		case next.Country != user.Country && in.Phone == nil:
			v.AddError("phone", "Enter a phone number for the new country")
		}
	}
	if in.Phone != nil {
		_, countryErr := v.Errors["country"]
		switch {
		case strings.TrimSpace(*in.Phone) == "":
			v.AddError("phone", "Phone number is required")
		case next.Country == "":
			v.AddError("country", "Choose a country before adding a phone number")
		case countryErr:
		default:
			phone, ok := normalizePhone(next.Country, *in.Phone)
			if ok {
				next.Phone = phone
			} else {
				v.AddError("phone", "Enter a valid mobile number for this country, such as 0803 123 4567")
			}
		}
	}
	if in.SalaryDay != nil {
		next.SalaryDay = *in.SalaryDay
		v.Check(next.SalaryDay >= 1 && next.SalaryDay <= 31, "salary_day", "Salary day must be a day of the month from 1 to 31")
	}
	if !v.Valid() {
		return next, nil, validator.NewValidatorError(v.Errors)
	}
	var changed []string
	for _, f := range []struct {
		name     string
		old, new string
	}{
		{"first_name", user.FirstName, next.FirstName}, {"last_name", user.LastName, next.LastName},
		{"country", user.Country, next.Country}, {"phone", user.Phone, next.Phone},
		{"salary_day", strconv.Itoa(user.SalaryDay), strconv.Itoa(next.SalaryDay)},
	} {
		if f.old != f.new {
			changed = append(changed, f.name)
		}
	}
	return next, changed, nil
}

func (s *AuthService) onboarding(ctx context.Context, user *contracts.User) (contracts.OnboardingProgress, error) {
	done := map[string]bool{
		contracts.StepEmail:   user.EmailVerifiedAt != nil,
		contracts.StepProfile: user.Country != "" && user.Phone != "",
	}
	for _, c := range s.onboardingChecks {
		ok, err := c.StepDone(ctx, user.ID)
		if err != nil {
			return contracts.OnboardingProgress{}, fmt.Errorf("onboarding step %s: %w", c.Step(), err)
		}
		done[c.Step()] = ok
	}
	progress := contracts.OnboardingProgress{Steps: make([]contracts.OnboardingStep, 0, len(onboardingOrder)), Complete: true}
	for _, name := range onboardingOrder {
		progress.Steps = append(progress.Steps, contracts.OnboardingStep{Name: name, Done: done[name]})
		if !done[name] && progress.Complete {
			progress.NextStep, progress.Complete = name, false
		}
	}
	return progress, nil
}

// AddOnboardingCheck lets a module that owns an onboarding step report it.
// Call it while wiring, before serving.
func (s *AuthService) AddOnboardingCheck(c contracts.OnboardingCheck) error {
	if !slices.Contains(onboardingOrder, c.Step()) || c.Step() == contracts.StepEmail || c.Step() == contracts.StepProfile {
		return fmt.Errorf("auth: no onboarding step %q to check", c.Step())
	}
	s.onboardingChecks = append(s.onboardingChecks, c)
	return nil
}

func profileResponse(p *contracts.Profile) contracts.ProfileResponse {
	u := p.User
	r := contracts.ProfileResponse{
		ID: u.ID, FirstName: u.FirstName, LastName: u.LastName, Email: u.Email,
		EmailVerified: u.EmailVerifiedAt != nil, Role: u.Role, Country: u.Country,
		Phone: maskPhone(u.Phone), CreatedAt: u.CreatedAt, Onboarding: p.Onboarding,
	}
	if u.SalaryDay != 0 {
		day := u.SalaryDay
		r.SalaryDay = &day
	}
	if p.NextSalaryDate != nil {
		d := p.NextSalaryDate.Format(time.DateOnly)
		r.NextSalaryDate = &d
	}
	return r
}

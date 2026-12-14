package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

func ptr(s string) *string { return &s }

func fieldErrors(t *testing.T, err error) map[string]string {
	t.Helper()
	var ve *validator.Validator
	if !errors.As(err, &ve) {
		t.Fatalf("error %v is not a validation error", err)
	}
	return ve.Errors
}

func TestUpdateProfile(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	user := e.withVerifiedUser(t)
	p := contracts.Principal{UserID: user.ID}

	got, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{Country: ptr("ng"), Phone: ptr("0803 123 4567")})
	if err != nil || got.User.Country != "NG" || got.User.Phone != "+2348031234567" {
		t.Fatalf("set country and phone: %+v, %v", got, err)
	}
	ev := e.auditor.Events()
	if last := ev[len(ev)-1]; last.Action != "auth.profile_updated" || last.Metadata["fields"] != "country,phone" || last.ActorID != user.ID {
		t.Errorf("audit: %+v", last)
	}

	got, err = e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{FirstName: ptr("  Augusta "), Phone: ptr("+234 909 000 1111"),
		CurrentPassword: rightPassword})
	if err != nil || got.User.FirstName != "Augusta" || got.User.LastName != "Lovelace" || got.User.Phone != "+2349090001111" || got.User.Country != "NG" {
		t.Fatalf("partial update: %+v, %v", got.User, err)
	}

	// Sending the current values changes nothing and records nothing.
	before := len(e.auditor.Events())
	if _, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{FirstName: ptr("Augusta"), Country: ptr("NG")}); err != nil {
		t.Fatal(err)
	}
	if len(e.auditor.Events()) != before {
		t.Error("a no-op update was audited")
	}
}

func TestUpdateProfileRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   *contracts.UpdateProfileInput // applied first, must succeed
		in      contracts.UpdateProfileInput
		field   string
		message string
	}{
		{"empty body", nil, contracts.UpdateProfileInput{}, "body", "Send at least one of first_name, last_name, country, phone or salary_day"},
		{"phone without country", nil, contracts.UpdateProfileInput{Phone: ptr("08031234567")}, "country", "Choose a country before adding a phone number"},
		{"country without phone", nil, contracts.UpdateProfileInput{Country: ptr("NG")}, "phone", "Enter a phone number for the new country"},
		{"unsupported country", nil, contracts.UpdateProfileInput{Country: ptr("GH"), Phone: ptr("0241234567")}, "country", "PaySplit isn't available in this country yet"},
		{"blank country", nil, contracts.UpdateProfileInput{Country: ptr(" "), Phone: ptr("08031234567")}, "country", "Country is required"},
		{"bad phone", nil, contracts.UpdateProfileInput{Country: ptr("NG"), Phone: ptr("12345")}, "phone", "Enter a valid mobile number for this country, such as 0803 123 4567"},
		{"blank phone", nil, contracts.UpdateProfileInput{Country: ptr("NG"), Phone: ptr("")}, "phone", "Phone number is required"},
		{"blank first name", nil, contracts.UpdateProfileInput{FirstName: ptr("  ")}, "first_name", "First name is required"},
		{"control character", nil, contracts.UpdateProfileInput{LastName: ptr("Love\x00lace")}, "last_name", "Last name contains characters that aren't allowed"},
		{"bad phone for stored country", &contracts.UpdateProfileInput{Country: ptr("NG"), Phone: ptr("08031234567")},
			contracts.UpdateProfileInput{Phone: ptr("0123")}, "phone", "Enter a valid mobile number for this country, such as 0803 123 4567"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			user := e.withVerifiedUser(t)
			p := contracts.Principal{UserID: user.ID}
			if tt.setup != nil {
				if _, err := e.svc.UpdateProfile(t.Context(), p, *tt.setup); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := e.store.GetUserByID(t.Context(), user.ID)
			_, err := e.svc.UpdateProfile(t.Context(), p, tt.in)
			if got := fieldErrors(t, err)[tt.field]; got != tt.message {
				t.Errorf("%s error = %q, want %q (all: %v)", tt.field, got, tt.message, fieldErrors(t, err))
			}
			after, _ := e.store.GetUserByID(t.Context(), user.ID)
			if *after != *before {
				t.Errorf("a rejected update changed the user: %+v", after)
			}
		})
	}
}

type stubCheck struct {
	step string
	done bool
	err  error
}

func (c stubCheck) Step() string { return c.step }
func (c stubCheck) StepDone(context.Context, uuid.UUID) (bool, error) {
	return c.done, c.err
}

func TestOnboardingProgress(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	user := e.withVerifiedUser(t)
	p := contracts.Principal{UserID: user.ID}
	steps := func() (string, bool, []contracts.OnboardingStep) {
		t.Helper()
		got, err := e.svc.Profile(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		return got.Onboarding.NextStep, got.Onboarding.Complete, got.Onboarding.Steps
	}
	if next, done, s := steps(); next != contracts.StepProfile || done || len(s) != 4 || !s[0].Done || s[1].Done ||
		s[0].Name != "email" || s[3].Name != "salary_account" {
		t.Errorf("new user: next %q complete %v steps %+v", next, done, s)
	}
	if _, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{Country: ptr("NG"), Phone: ptr("08031234567")}); err != nil {
		t.Fatal(err)
	}
	if next, _, _ := steps(); next != contracts.StepKYC {
		t.Errorf("after profile: next %q, want kyc", next)
	}
	if err := e.svc.AddOnboardingCheck(stubCheck{step: contracts.StepKYC, done: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.AddOnboardingCheck(stubCheck{step: contracts.StepSalaryAccount, done: true}); err != nil {
		t.Fatal(err)
	}
	if next, done, _ := steps(); next != "" || !done {
		t.Errorf("all done: next %q complete %v", next, done)
	}
	for _, bad := range []string{contracts.StepEmail, contracts.StepProfile, "nope"} {
		if err := e.svc.AddOnboardingCheck(stubCheck{step: bad}); err == nil {
			t.Errorf("AddOnboardingCheck(%q) = nil", bad)
		}
	}
	boom := errors.New("kyc store down")
	e2 := newEnv(t)
	u2 := e2.withVerifiedUser(t)
	_ = e2.svc.AddOnboardingCheck(stubCheck{step: contracts.StepKYC, err: boom})
	if _, err := e2.svc.Profile(t.Context(), contracts.Principal{UserID: u2.ID}); !errors.Is(err, boom) {
		t.Errorf("failing check: %v", err)
	}
}

func TestSalaryDay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	user := e.withVerifiedUser(t)
	p := contracts.Principal{UserID: user.ID}
	if got, err := e.svc.Profile(t.Context(), p); err != nil || got.NextSalaryDate != nil || got.User.SalaryDay != 0 {
		t.Fatalf("unset: %+v, %v", got, err)
	}
	e.clock.Set(time.Date(2027, 1, 31, 23, 30, 0, 0, time.UTC)) // already February 1 in Lagos
	day := 31
	got, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{SalaryDay: &day})
	if err != nil || got.User.SalaryDay != 31 || got.NextSalaryDate.Format(time.DateOnly) != "2027-02-28" {
		t.Fatalf("set 31: %+v, %v", got, err)
	}
	if ev := e.auditor.Events(); ev[len(ev)-1].Metadata["fields"] != "salary_day" {
		t.Errorf("audit: %+v", ev[len(ev)-1])
	}
	for _, bad := range []int{0, 32, -1} {
		d := bad
		_, err := e.svc.UpdateProfile(t.Context(), p, contracts.UpdateProfileInput{SalaryDay: &d})
		if fieldErrors(t, err)["salary_day"] != "Salary day must be a day of the month from 1 to 31" {
			t.Errorf("day %d: %v", bad, err)
		}
	}
	if after, _ := e.store.GetUserByID(t.Context(), user.ID); after.SalaryDay != 31 {
		t.Errorf("a rejected day changed the user: %d", after.SalaryDay)
	}
}

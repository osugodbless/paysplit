package validator

import (
	"errors"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestValidatorCollectsFirstErrorPerField(t *testing.T) {
	t.Parallel()
	v := NewValidator()
	if !v.Valid() {
		t.Fatal("new validator is not valid")
	}
	v.Check(true, "email", "never added")
	v.Check(false, "email", "first")
	v.Check(false, "email", "second")
	v.AddError("name", "required")

	if v.Valid() {
		t.Fatal("Valid() = true with errors")
	}
	want := map[string]string{"email": "first", "name": "required"}
	if len(v.Errors) != len(want) {
		t.Fatalf("Errors = %v, want %v", v.Errors, want)
	}
	for k, msg := range want {
		if v.Errors[k] != msg {
			t.Errorf("Errors[%q] = %q, want %q", k, v.Errors[k], msg)
		}
	}
}

func TestValidatorIsInvalidInput(t *testing.T) {
	t.Parallel()
	var err error = NewValidatorError(map[string]string{"email": "bad"})
	if !errors.Is(err, contracts.ErrInvalidInput) {
		t.Errorf("errors.Is(validator, ErrInvalidInput) = false")
	}
	if got := contracts.KindOf(err); got != contracts.ErrInvalidInput {
		t.Errorf("KindOf = %v, want ErrInvalidInput", got)
	}
	var v *Validator
	if !errors.As(err, &v) || v.Errors["email"] != "bad" {
		t.Errorf("errors.As lost the field errors: %v", v)
	}
}

func TestHelpers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		got  bool
		want bool
	}{
		{"email ok", Matches("ada@example.com", EmailRX), true},
		{"email without domain dot", Matches("ada@example", EmailRX), false},
		{"email with space", Matches("ada @example.com", EmailRX), false},
		{"permitted", PermittedValue("weekly", "daily", "weekly"), true},
		{"not permitted", PermittedValue("hourly", "daily", "weekly"), false},
		{"nothing permitted", PermittedValue("daily"), false},
		{"unique", Unique([]int{1, 2, 3}), true},
		{"duplicate", Unique([]string{"a", "b", "a"}), false},
		{"empty is unique", Unique([]int{}), true},
		{"max chars counts runes", MaxChars("Adaọ̀", 5), true}, // 5 runes, 8 bytes
		{"max chars over", MaxChars("abcdef", 5), false},
		{"max chars exact", MaxChars("abcde", 5), true},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s = %v, want %v", tt.name, tt.got, tt.want)
		}
	}
}

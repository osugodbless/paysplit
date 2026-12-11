// Package validator collects field validation errors. A *Validator with
// errors is itself an error of kind contracts.ErrInvalidInput, so the HTTP
// layer answers it with 400 and the per-field messages.
package validator

import (
	"fmt"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// EmailRX is a regular expression for sanity checking the format of email addresses. The regular expression pattern is
// taken from https://html.spec.whatwg.org/#valid-e-mail-address.
var (
	EmailRX = regexp.MustCompile("^[a-zA-Z0-9.!#$%&'*+/=?^_`{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)+$")
)

// Validator is a custom type which holds a map of validation errors.
// The keys in the map are the names of the fields which failed validation, and the values are the corresponding error messages.
type Validator struct {
	Errors map[string]string
}

func (v *Validator) Error() string {
	return fmt.Sprintf("validation failed: %v", v.Errors)
}

// Unwrap makes every validation failure match contracts.ErrInvalidInput.
func (v *Validator) Unwrap() error { return contracts.ErrInvalidInput }

func NewValidatorError(errors map[string]string) *Validator {
	return &Validator{Errors: errors}
}

// New creates a new Validator instance with an empty errors map.
func NewValidator() *Validator {
	return &Validator{Errors: make(map[string]string)}
}

// Valid returns true if the errors map doesn't contain any entries.
func (v *Validator) Valid() bool {
	return len(v.Errors) == 0
}

// AddError adds an error message to the map (so long as no entry already exists for
// the given key).
func (v *Validator) AddError(key, message string) {
	if _, exists := v.Errors[key]; !exists {
		v.Errors[key] = message
	}
}

// Check adds an error message to the map only if a validation check is not 'ok'.
func (v *Validator) Check(ok bool, key, message string) {
	if !ok {
		v.AddError(key, message)
	}
}

// PermittedValue reports whether value is one of permitted.
func PermittedValue[T comparable](value T, permitted ...T) bool {
	return slices.Contains(permitted, value)
}

// MaxChars reports whether s has at most n characters (runes, not bytes),
// so a limit means the same for "Ada" and "Adaọ̀bí".
func MaxChars(s string, n int) bool {
	return utf8.RuneCountInString(s) <= n
}

// Matches checks if a string value matches a specific regexp pattern, then returns the corresponding boolean value.
func Matches(value string, rx *regexp.Regexp) bool {
	return rx.MatchString(value)
}

// Unique checks if all values in a slice are unique and returns the corresponding boolean value.
func Unique[T comparable](values []T) bool {
	uniqueValues := make(map[T]bool)
	for _, value := range values {
		uniqueValues[value] = true
	}
	return len(values) == len(uniqueValues)
}

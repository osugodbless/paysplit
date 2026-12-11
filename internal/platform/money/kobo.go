// Package money holds the Kobo amount type. All money in PaySplit is an
// integer number of kobo (1 naira = 100 kobo); no float64 is ever used.
package money

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// KoboPerNaira is the number of kobo in one naira.
const KoboPerNaira = 100

// Kobo is an amount of money in kobo. It encodes to JSON as a plain integer.
type Kobo int64

var (
	// ErrInvalid means a string is not a well-formed naira amount.
	ErrInvalid = errors.New("invalid amount")
	// ErrOverflow means an amount does not fit in a Kobo.
	ErrOverflow = errors.New("amount out of range")
)

// String formats k as naira with thousands separators and exactly two
// decimal places, for example ₦5,000.00 or -₦0.50.
func (k Kobo) String() string {
	var b strings.Builder
	naira, kobo := int64(k)/KoboPerNaira, int64(k)%KoboPerNaira
	if k < 0 {
		// Both fit after negation: |k/100| and |k%100| are far below MaxInt64,
		// even for the most negative Kobo.
		b.WriteByte('-')
		naira, kobo = -naira, -kobo
	}
	b.WriteString("₦")

	digits := strconv.FormatInt(naira, 10)
	for i := range len(digits) {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(digits[i])
	}
	fmt.Fprintf(&b, ".%02d", kobo)
	return b.String()
}

// FromNaira returns n whole naira as Kobo.
func FromNaira(n int64) (Kobo, error) {
	if n > math.MaxInt64/KoboPerNaira || n < math.MinInt64/KoboPerNaira {
		return 0, fmt.Errorf("%d naira: %w", n, ErrOverflow)
	}
	return Kobo(n * KoboPerNaira), nil
}

// Parse reads a naira amount and returns it in kobo. It accepts what String
// produces and plain forms of it:
//
//	5000  5000.5  5000.50  5,000.00  ₦5,000.00  -₦0.50
//
// It rejects anything else rather than guess: more than two decimal places
// (no rounding), misplaced thousands separators, leading zeros, a missing
// whole part (".50"), a trailing dot, signs other than a leading "-", and
// surrounding text. Spaces around the amount are ignored.
func Parse(s string) (Kobo, error) {
	in := s
	s = strings.TrimSpace(s)

	neg := false
	if rest, ok := strings.CutPrefix(s, "-"); ok {
		neg = true
		s = rest
	}
	s, _ = strings.CutPrefix(s, "₦")

	whole, frac, hasDot := strings.Cut(s, ".")
	if !validWhole(whole) {
		return 0, fmt.Errorf("parse %q: %w", in, ErrInvalid)
	}
	if hasDot && (len(frac) < 1 || len(frac) > 2 || !allDigits(frac)) {
		return 0, fmt.Errorf("parse %q: %w", in, ErrInvalid)
	}

	// Accumulate the amount in kobo as a negative number, as strconv does:
	// the negative range is one larger, so the most negative Kobo parses,
	// and every overflow is caught before it happens.
	var acc int64
	add := func(d byte) bool {
		v := int64(d - '0')
		if acc < (math.MinInt64+v)/10 {
			return false
		}
		acc = acc*10 - v
		return true
	}
	for i := range len(whole) {
		if whole[i] != ',' && !add(whole[i]) {
			return 0, fmt.Errorf("parse %q: %w", in, ErrOverflow)
		}
	}
	frac += "00"[len(frac):] // "", "5", "50" -> "00", "50", "50"
	for i := range 2 {
		if !add(frac[i]) {
			return 0, fmt.Errorf("parse %q: %w", in, ErrOverflow)
		}
	}

	if neg {
		return Kobo(acc), nil
	}
	if acc == math.MinInt64 {
		return 0, fmt.Errorf("parse %q: %w", in, ErrOverflow)
	}
	return Kobo(-acc), nil
}

// validWhole reports whether s is a whole naira amount: "0", or digits with
// no leading zero, optionally grouped in threes by commas ("1,234,567").
func validWhole(s string) bool {
	if s == "" || !strings.ContainsRune(s, ',') {
		return allDigits(s) && (s == "0" || s[0] != '0')
	}
	groups := strings.Split(s, ",")
	first := groups[0]
	if len(first) < 1 || len(first) > 3 || !allDigits(first) || first[0] == '0' {
		return false
	}
	for _, g := range groups[1:] {
		if len(g) != 3 || !allDigits(g) {
			return false
		}
	}
	return true
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

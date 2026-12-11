package money

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
)

func TestString(t *testing.T) {
	t.Parallel()
	tests := []struct {
		k    Kobo
		want string
	}{
		{0, "₦0.00"},
		{1, "₦0.01"},
		{10, "₦0.10"},
		{99, "₦0.99"},
		{100, "₦1.00"},
		{150, "₦1.50"},
		{99_999, "₦999.99"},
		{100_000, "₦1,000.00"},
		{500_000, "₦5,000.00"},
		{123_456_789, "₦1,234,567.89"},
		{100_000_000_00, "₦100,000,000.00"},
		{-1, "-₦0.01"},
		{-50, "-₦0.50"},
		{-500_000, "-₦5,000.00"},
		{math.MaxInt64, "₦92,233,720,368,547,758.07"},
		{math.MinInt64, "-₦92,233,720,368,547,758.08"},
	}
	for _, tc := range tests {
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()
			if got := tc.k.String(); got != tc.want {
				t.Errorf("Kobo(%d).String() = %q, want %q", int64(tc.k), got, tc.want)
			}
		})
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want Kobo
	}{
		{"0", 0},
		{"0.00", 0},
		{"0.5", 50},
		{"0.05", 5},
		{"1", 100},
		{"5000", 500_000},
		{"5000.5", 500_050},
		{"5000.50", 500_050},
		{"5,000", 500_000},
		{"5,000.00", 500_000},
		{"₦5,000.00", 500_000},
		{"₦0.01", 1},
		{"1,234,567.89", 123_456_789},
		{"1234567.89", 123_456_789},
		{"  ₦1.00  ", 100},
		{"-0.50", -50},
		{"-₦5,000.00", -500_000},
		{"-0", 0},
		{"92233720368547758.07", math.MaxInt64},
		{"₦92,233,720,368,547,758.07", math.MaxInt64},
		{"-₦92,233,720,368,547,758.08", math.MinInt64},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			got, err := Parse(tc.in)
			if err != nil {
				t.Fatalf("Parse(%q) error = %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("Parse(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want error
	}{
		{"empty", "", ErrInvalid},
		{"spaces only", "   ", ErrInvalid},
		{"sign only", "-", ErrInvalid},
		{"symbol only", "₦", ErrInvalid},
		{"three decimals is never rounded", "1.005", ErrInvalid},
		{"trailing dot", "5.", ErrInvalid},
		{"missing whole part", ".50", ErrInvalid},
		{"two dots", "1.0.0", ErrInvalid},
		{"leading zero", "05", ErrInvalid},
		{"leading zero grouped", "0,500", ErrInvalid},
		{"bad group size", "5,00", ErrInvalid},
		{"bad group size long", "5,0000", ErrInvalid},
		{"first group too long", "5000,000", ErrInvalid},
		{"leading comma", ",500", ErrInvalid},
		{"trailing comma", "500,", ErrInvalid},
		{"double comma", "5,,000", ErrInvalid},
		{"comma in fraction", "5.0,0", ErrInvalid},
		{"plus sign", "+5", ErrInvalid},
		{"double minus", "--5", ErrInvalid},
		{"sign after symbol", "₦-5", ErrInvalid},
		{"symbol twice", "₦₦5", ErrInvalid},
		{"space inside", "5 000", ErrInvalid},
		{"letters", "five", ErrInvalid},
		{"currency code", "NGN5000", ErrInvalid},
		{"trailing text", "5000 naira", ErrInvalid},
		{"exponent", "5e3", ErrInvalid},
		{"non-ascii digits", "٥", ErrInvalid},
		{"one kobo past max", "92233720368547758.08", ErrOverflow},
		{"one kobo past min", "-92233720368547758.09", ErrOverflow},
		{"far too large", "999999999999999999999", ErrOverflow},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Parse(tc.in)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Parse(%q) = %d, %v; want %v", tc.in, got, err, tc.want)
			}
			if got != 0 {
				t.Errorf("Parse(%q) returned %d with an error, want 0", tc.in, got)
			}
		})
	}
}

func TestFromNaira(t *testing.T) {
	t.Parallel()
	tests := []struct {
		n       int64
		want    Kobo
		wantErr error
	}{
		{0, 0, nil},
		{5000, 500_000, nil},
		{-3, -300, nil},
		{math.MaxInt64 / 100, Kobo(math.MaxInt64 / 100 * 100), nil},
		{math.MinInt64 / 100, Kobo(math.MinInt64 / 100 * 100), nil},
		{math.MaxInt64/100 + 1, 0, ErrOverflow},
		{math.MinInt64/100 - 1, 0, ErrOverflow},
	}
	for _, tc := range tests {
		got, err := FromNaira(tc.n)
		if !errors.Is(err, tc.wantErr) || got != tc.want {
			t.Errorf("FromNaira(%d) = %d, %v; want %d, %v", tc.n, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestJSONIsPlainInteger(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(struct {
		Amount Kobo `json:"amount"`
	}{500_000})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"amount":500000}` {
		t.Errorf("json = %s, want {\"amount\":500000}", b)
	}
}

// FuzzRoundTrip checks that every Kobo value survives String then Parse.
func FuzzRoundTrip(f *testing.F) {
	for _, seed := range []int64{0, 1, -1, 99, 100, 101, 500_000, -500_050, math.MaxInt64, math.MinInt64} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		k := Kobo(n)
		got, err := Parse(k.String())
		if err != nil {
			t.Fatalf("Parse(%q) error = %v", k.String(), err)
		}
		if got != k {
			t.Fatalf("Parse(%q) = %d, want %d", k.String(), got, k)
		}
	})
}

// FuzzParse checks that Parse never panics and that anything it accepts
// formats back to a canonical string that parses to the same value.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{"0", "5,000.00", "₦1.5", "-₦0.01", "1.005", "", "₦", "--1", "92233720368547758.08"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		k, err := Parse(s)
		if err != nil {
			if k != 0 {
				t.Fatalf("Parse(%q) = %d with error %v", s, k, err)
			}
			return
		}
		again, err := Parse(k.String())
		if err != nil || again != k {
			t.Fatalf("canonical form %q of %q did not round trip: %d, %v", k.String(), s, again, err)
		}
	})
}

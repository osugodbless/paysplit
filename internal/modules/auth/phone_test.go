package auth

import "testing"

func TestNormalizePhone(t *testing.T) {
	t.Parallel()
	tests := []struct {
		country, raw, want string
		ok                 bool
	}{
		{"NG", "08031234567", "+2348031234567", true},
		{"NG", "0803 123 4567", "+2348031234567", true},
		{"NG", "+234 803 123 4567", "+2348031234567", true},
		{"NG", "2348031234567", "+2348031234567", true},
		{"NG", "002348031234567", "+2348031234567", true},
		{"NG", "(0803) 123-4567", "+2348031234567", true},
		{"NG", " 0703.123.4567 ", "+2347031234567", true},
		{"NG", "09131234567", "+2349131234567", true},
		{"NG", "08131234567", "+2348131234567", true},
		{"NG", "0803123456", "", false},     // 10 digits
		{"NG", "080312345678", "", false},   // 12 digits
		{"NG", "01234567890", "", false},    // landline range
		{"NG", "08231234567", "", false},    // 082 is not mobile
		{"NG", "8031234567", "", false},     // no trunk prefix
		{"NG", "+2338031234567", "", false}, // another country's code
		{"NG", "+234803123456a", "", false},
		{"NG", "", "", false},
		{"NG", "0803 123 4567 0803 123 4567 0803 123 4567", "", false},
		{"GH", "0241234567", "", false}, // unsupported country
		{"", "08031234567", "", false},
	}
	for _, tt := range tests {
		got, ok := normalizePhone(tt.country, tt.raw)
		if got != tt.want || ok != tt.ok {
			t.Errorf("normalizePhone(%q, %q) = %q, %v; want %q, %v", tt.country, tt.raw, got, ok, tt.want, tt.ok)
		}
	}
}

func TestMaskPhone(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"+2348031234567": "+234******4567",
		"":               "",
		"+1234":          "*1234",
		"+15551234567":   "********4567",
		"+2341234":       "+2341234",
	} {
		if got := maskPhone(in); got != want {
			t.Errorf("maskPhone(%q) = %q, want %q", in, got, want)
		}
	}
}

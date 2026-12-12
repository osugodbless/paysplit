package auth

import (
	"testing"
	"time"
)

func TestNextSalaryDate(t *testing.T) {
	t.Parallel()
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tests := []struct {
		name string
		day  int
		now  string
		want string
	}{
		{"later this month", 25, "2026-12-12T10:00:00Z", "2026-12-25"},
		{"today counts", 12, "2026-12-12T10:00:00Z", "2026-12-12"},
		{"passed: next month", 5, "2026-12-12T10:00:00Z", "2027-01-05"},
		{"year rollover on the 31st", 31, "2026-12-31T22:59:59Z", "2026-12-31"},
		{"Lagos is already tomorrow", 31, "2026-12-31T23:30:00Z", "2027-01-31"},
		{"31st in a 30-day month", 31, "2026-04-10T12:00:00Z", "2026-04-30"},
		{"31st after the 30th of a short month passed", 31, "2026-04-30T23:30:00Z", "2026-05-31"},
		{"31st into February", 31, "2027-01-31T23:30:00Z", "2027-02-28"},
		{"30th in February", 30, "2026-02-01T00:00:00Z", "2026-02-28"},
		{"leap year February 29", 31, "2028-02-10T00:00:00Z", "2028-02-29"},
		{"29th in a leap February", 29, "2028-02-29T08:00:00Z", "2028-02-29"},
		{"29th in a common February", 29, "2027-02-20T08:00:00Z", "2027-02-28"},
		{"clamped day passed, next month full", 30, "2027-03-01T00:00:00Z", "2027-03-30"},
		{"first of the month", 1, "2026-12-02T00:00:00Z", "2027-01-01"},
		{"first, from the last day of the year", 1, "2026-12-31T10:00:00Z", "2027-01-01"},
	}
	for _, tt := range tests {
		got := nextSalaryDate(tt.day, at(tt.now))
		if got.Format(time.DateOnly) != tt.want {
			t.Errorf("%s: nextSalaryDate(%d, %s) = %s, want %s", tt.name, tt.day, tt.now, got.Format(time.DateOnly), tt.want)
		}
	}
}

// Every day from 1 to 31, from every day of four years, lands on or after
// today, within about a month, on the day or the month's last day.
func TestNextSalaryDateProperties(t *testing.T) {
	t.Parallel()
	for now := time.Date(2026, 1, 1, 12, 0, 0, 0, lagos); now.Year() < 2030; now = now.AddDate(0, 0, 1) {
		for day := 1; day <= 31; day++ {
			got := nextSalaryDate(day, now)
			today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, lagos)
			last := time.Date(got.Year(), got.Month()+1, 0, 0, 0, 0, 0, lagos).Day()
			if got.Before(today) || got.Sub(today) > 31*24*time.Hour ||
				(got.Day() != day && (day <= last || got.Day() != last)) {
				t.Fatalf("nextSalaryDate(%d, %s) = %s", day, now.Format(time.DateOnly), got.Format(time.DateOnly))
			}
		}
	}
}

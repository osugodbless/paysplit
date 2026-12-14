package auth

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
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

// PaidOn agrees with nextSalaryDate: on every day of four years, the users
// returned are exactly those whose next salary date is that day.
func TestPaidOn(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	s := &store{db: pool}
	byDay := map[uuid.UUID]int{}
	add := func(day int, role contracts.Role) uuid.UUID {
		u := dbUser(fmt.Sprintf("u%d-%s@example.com", day, role))
		u.Role = role
		if err := s.CreateUser(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		if day > 0 {
			if _, err := pool.Exec(t.Context(), `UPDATE auth.users SET salary_day = $1 WHERE id = $2`, day, u.ID); err != nil {
				t.Fatal(err)
			}
		}
		return u.ID
	}
	for day := 1; day <= 31; day++ {
		byDay[add(day, contracts.RoleUser)] = day
	}
	add(0, contracts.RoleUser)
	add(25, contracts.RoleAdmin)
	closed := dbUser("closed@example.com")
	if err := s.CreateUser(t.Context(), closed); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE auth.users SET salary_day = 25 WHERE id = $1`, closed.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseUser(t.Context(), closed.ID, start); err != nil {
		t.Fatal(err)
	}
	c := calendar{db: pool}
	for day := time.Date(2026, 1, 1, 0, 0, 0, 0, lagos); day.Year() < 2030; day = day.AddDate(0, 0, 1) {
		var want []uuid.UUID
		for id, d := range byDay {
			if nextSalaryDate(d, day).Equal(day) {
				want = append(want, id)
			}
		}
		slices.SortFunc(want, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
		got, err := c.PaidOn(t.Context(), day, uuid.Nil, 100)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v (%v)", day.Format(time.DateOnly), got, want, err)
		}
	}
	// Pages: after and limit walk the same set in id order.
	feb := time.Date(2027, 2, 28, 0, 0, 0, 0, lagos)
	all, err := c.PaidOn(t.Context(), feb, uuid.Nil, 100)
	if err != nil || len(all) != 4 {
		t.Fatalf("28 February 2027: %d users, %v; want the 28th to the 31st", len(all), err)
	}
	var walked []uuid.UUID
	for after := uuid.Nil; ; {
		page, err := c.PaidOn(t.Context(), feb, after, 3)
		if err != nil {
			t.Fatal(err)
		}
		walked = append(walked, page...)
		if len(page) < 3 {
			break
		}
		after = page[len(page)-1]
	}
	if !slices.Equal(walked, all) {
		t.Errorf("paged %v, want %v", walked, all)
	}
	// A UTC instant late on the 24th is already the 25th in Lagos.
	late, err := c.PaidOn(t.Context(), time.Date(2026, 12, 24, 23, 30, 0, 0, time.UTC), uuid.Nil, 100)
	if err != nil || len(late) != 1 || byDay[late[0]] != 25 {
		t.Errorf("23:30 UTC on 24 December: %v, %v", late, err)
	}
}

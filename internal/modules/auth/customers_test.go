package auth

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
)

func TestCustomers(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	s := &store{db: pool}
	d := customers{db: pool}
	add := func(first, last, email string, role contracts.Role) uuid.UUID {
		u := dbUser(email)
		u.FirstName, u.LastName, u.Role = first, last, role
		if err := s.CreateUser(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	ada := add("Ada", "Lovelace", "ada@example.com", contracts.RoleUser)
	bola := add("Bola", "Tinubu", "bola_t@example.com", contracts.RoleUser)
	chidi := add("Chidi", "Okafor", "chidi@example.com", contracts.RoleUser)
	admin := add("Grace", "Hopper", "grace@paysplit.test", contracts.RoleAdmin)
	if _, err := pool.Exec(t.Context(), `UPDATE auth.users SET phone = '+2348031234567', country = 'NG', salary_day = 25,
		email_verified_at = $2 WHERE id = $1`, ada, start); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseUser(t.Context(), chidi, start); err != nil {
		t.Fatal(err)
	}

	ids := func(cs []contracts.Customer) []uuid.UUID {
		out := make([]uuid.UUID, 0, len(cs))
		for _, c := range cs {
			out = append(out, c.ID)
		}
		return out
	}
	for _, tt := range []struct {
		name string
		q    contracts.CustomerQuery
		want []uuid.UUID
	}{
		{"everyone, newest first", contracts.CustomerQuery{Limit: 10}, []uuid.UUID{chidi, bola, ada}},
		{"a page", contracts.CustomerQuery{Limit: 2}, []uuid.UUID{chidi, bola}},
		{"the next page", contracts.CustomerQuery{Before: &bola, Limit: 2}, []uuid.UUID{ada}},
		{"email, any case", contracts.CustomerQuery{Search: " ADA@ ", Limit: 10}, []uuid.UUID{ada}},
		{"first name", contracts.CustomerQuery{Search: "chi", Limit: 10}, []uuid.UUID{chidi}},
		{"last name", contracts.CustomerQuery{Search: "tinubu", Limit: 10}, []uuid.UUID{bola}},
		{"full name", contracts.CustomerQuery{Search: "ada love", Limit: 10}, []uuid.UUID{ada}},
		{"underscore is literal", contracts.CustomerQuery{Search: "a_t", Limit: 10}, []uuid.UUID{bola}},
		{"percent is literal", contracts.CustomerQuery{Search: "%", Limit: 10}, nil},
		{"admins are never found", contracts.CustomerQuery{Search: "grace", Limit: 10}, nil},
	} {
		got, err := d.SearchCustomers(t.Context(), tt.q)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids(got), tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, ids(got), tt.want)
		}
	}

	c, err := d.Customer(t.Context(), ada)
	if err != nil {
		t.Fatal(err)
	}
	if c.Phone != "+234******4567" || c.Country != "NG" || c.SalaryDay != 25 || !c.EmailVerified || c.ClosedAt != nil ||
		c.Email != "ada@example.com" {
		t.Errorf("ada: %+v", c)
	}
	if c, _ := d.Customer(t.Context(), bola); c.Phone != "" || c.EmailVerified {
		t.Errorf("bola: %+v", c)
	}
	if c, _ := d.Customer(t.Context(), chidi); c.ClosedAt == nil {
		t.Error("chidi isn't shown closed")
	}
	for _, id := range []uuid.UUID{admin, uuid.Must(uuid.NewV7())} {
		if _, err := d.Customer(t.Context(), id); !errors.Is(err, contracts.ErrUserNotFound) {
			t.Errorf("customer %v: %v", id, err)
		}
	}
	byID, err := d.CustomersByID(t.Context(), []uuid.UUID{ada, chidi, admin, uuid.Must(uuid.NewV7())})
	if err != nil {
		t.Fatal(err)
	}
	if len(byID) != 2 || byID[ada].Phone != "+234******4567" || byID[chidi].ClosedAt == nil {
		t.Errorf("by id: %+v", byID)
	}
	if n, err := d.CountCustomers(t.Context()); err != nil || n != (contracts.CustomerCounts{Registered: 3, Closed: 1}) {
		t.Errorf("counts %+v, %v", n, err)
	}
}

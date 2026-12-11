package auth

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/crypto"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
	"github.com/osugodbless/paysplit/test/fakes"
)

func dbUser(email string) *contracts.User {
	return &contracts.User{
		ID: uuid.Must(uuid.NewV7()), FirstName: "Ada", LastName: "Lovelace", Email: email,
		PasswordHash: "$2a$04$hash", CreatedAt: start, UpdatedAt: start,
	}
}

func TestStoreRoundTrip(t *testing.T) {
	t.Parallel()
	s := &store{db: dbtest.New(t, migrations.FS)}
	want := dbUser(knownEmail)
	if err := s.CreateUser(t.Context(), want); err != nil {
		t.Fatal(err)
	}
	for name, get := range map[string]func() (*contracts.User, error){
		"by email": func() (*contracts.User, error) { return s.GetUserByEmail(t.Context(), knownEmail) },
		"by id":    func() (*contracts.User, error) { return s.GetUserByID(t.Context(), want.ID) },
	} {
		got, err := get()
		if err != nil || got.ID != want.ID || got.FirstName != "Ada" || got.LastName != "Lovelace" ||
			got.PasswordHash != want.PasswordHash || got.EmailVerifiedAt != nil ||
			!got.CreatedAt.Equal(start) || !got.UpdatedAt.Equal(start) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if _, err := s.GetUserByEmail(t.Context(), unknownEmail); !errors.Is(err, contracts.ErrUserNotFound) {
		t.Errorf("unknown email: %v", err)
	}
	if _, err := s.GetUserByID(t.Context(), uuid.Must(uuid.NewV7())); !errors.Is(err, contracts.ErrUserNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

func TestStoreDuplicateKeepsTransactionUsable(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	s := &store{db: pool}
	if err := s.CreateUser(t.Context(), dbUser(knownEmail)); err != nil {
		t.Fatal(err)
	}

	err := database.NewUnitOfWork(pool).Do(t.Context(), func(ctx context.Context) error {
		if err := s.CreateUser(ctx, dbUser(knownEmail)); !errors.Is(err, contracts.ErrUserAlreadyExists) {
			t.Errorf("duplicate = %v, want ErrUserAlreadyExists", err)
		}
		// A failed statement would abort the transaction; this must still work.
		_, err := s.GetUserByEmail(ctx, knownEmail)
		return err
	})
	if err != nil {
		t.Fatalf("transaction after a duplicate: %v", err)
	}
}

func TestStoreRejectsUppercaseEmail(t *testing.T) {
	t.Parallel()
	s := &store{db: dbtest.New(t, migrations.FS)}
	if err := s.CreateUser(t.Context(), dbUser("Ada@Example.com")); err == nil {
		t.Error("stored an email that isn't lowercased, so case variants could slip past the unique constraint")
	}
}

func dbService(t *testing.T, pool *pgxpool.Pool) (*AuthService, *fakes.Notifier) {
	t.Helper()
	ph, err := crypto.NewPasswordHasher(bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	n := &fakes.Notifier{}
	return &AuthService{
		store: &store{db: pool}, uow: database.NewUnitOfWork(pool), hasher: ph, notifier: n,
		auditor: &fakes.Auditor{}, clock: fakes.NewClock(start), newID: uuid.NewV7,
	}, n
}

func TestConcurrentSignUpsCreateOneAccount(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	svc, notifier := dbService(t, pool)

	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			in := validSignUp()
			if i%2 == 1 {
				in.Email = "ADA@example.com"
			}
			errs[i] = svc.SignUp(t.Context(), in)
		})
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("signup %d: %v", i, err)
		}
	}
	var users int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM auth.users`).Scan(&users); err != nil || users != 1 {
		t.Errorf("users = %d, %v; want 1", users, err)
	}
	var welcome, alerts int
	for _, note := range notifier.Sent() {
		switch note.Type {
		case contracts.NotifyWelcome:
			welcome++
		case contracts.NotifySecurityAlert:
			alerts++
		}
	}
	if welcome != 1 || alerts != 1 {
		t.Errorf("welcome %d, alerts %d; want 1 and 1", welcome, alerts)
	}
}

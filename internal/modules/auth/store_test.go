package auth

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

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
		PasswordHash: "$2a$04$hash", CreatedAt: start, UpdatedAt: start, Role: contracts.RoleUser,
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
			got.PasswordHash != want.PasswordHash || got.EmailVerifiedAt != nil || got.Role != contracts.RoleUser ||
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
		auditor: &fakes.Auditor{}, clock: fakes.NewClock(start), newID: uuid.NewV7, newCode: randomCode, newToken: randomToken,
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
	var codes, alerts int
	for _, note := range notifier.Sent() {
		switch note.Type {
		case contracts.NotifyEmailVerification:
			codes++
		case contracts.NotifySecurityAlert:
			alerts++
		}
	}
	if codes != 1 || alerts != 1 {
		t.Errorf("verification codes %d, alerts %d; want 1 and 1", codes, alerts)
	}
}

func dbToken(userID uuid.UUID, at time.Time) *contracts.Token {
	id := uuid.Must(uuid.NewV7())
	return &contracts.Token{
		ID: id, UserID: userID, Purpose: contracts.TokenEmailVerification,
		CodeHash: append(id[:], id[:]...), ExpiresAt: at.Add(15 * time.Minute), CreatedAt: at,
	}
}

func TestStoreTokens(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	s := &store{db: pool}
	u := dbUser(knownEmail)
	if err := s.CreateUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	first := dbToken(u.ID, start)
	if err := s.InsertToken(t.Context(), first); err != nil {
		t.Fatal(err)
	}

	err := database.NewUnitOfWork(pool).Do(t.Context(), func(ctx context.Context) error {
		if err := s.InsertToken(ctx, dbToken(u.ID, start)); !errors.Is(err, contracts.ErrLiveTokenExists) {
			t.Errorf("second live token = %v, want ErrLiveTokenExists", err)
		}
		// The conflict must not abort the transaction.
		got, err := s.LockLiveToken(ctx, u.ID, contracts.TokenEmailVerification)
		if err != nil {
			return err
		}
		if got.ID != first.ID || string(got.CodeHash) != string(first.CodeHash) || got.Attempts != 0 ||
			!got.ExpiresAt.Equal(first.ExpiresAt) || got.ConsumedAt != nil {
			t.Errorf("live token = %+v", got)
		}
		got.Attempts = 3
		return s.UpdateToken(ctx, got)
	})
	if err != nil {
		t.Fatal(err)
	}

	later := start.Add(time.Minute)
	if err := s.ConsumeLiveTokens(t.Context(), u.ID, contracts.TokenEmailVerification, later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LockLiveToken(t.Context(), u.ID, contracts.TokenEmailVerification); !errors.Is(err, contracts.ErrTokenNotFound) {
		t.Errorf("after consume: %v, want ErrTokenNotFound", err)
	}
	second := dbToken(u.ID, later)
	if err := s.InsertToken(t.Context(), second); err != nil {
		t.Errorf("new token after consume: %v", err)
	}

	n, latest, err := s.RecentTokens(t.Context(), u.ID, contracts.TokenEmailVerification, start)
	if err != nil || n != 2 || !latest.Equal(later) {
		t.Errorf("RecentTokens(since start) = %d, %v, %v; want 2 and %v", n, latest, err, later)
	}
	if n, _, err := s.RecentTokens(t.Context(), u.ID, contracts.TokenEmailVerification, later.Add(time.Second)); err != nil || n != 0 {
		t.Errorf("RecentTokens(none) = %d, %v", n, err)
	}
	if err := s.UpdateToken(t.Context(), dbToken(u.ID, start)); !errors.Is(err, contracts.ErrTokenNotFound) {
		t.Errorf("update unknown token = %v", err)
	}

	// A bad hash length or an expiry before creation is refused.
	bad := dbToken(uuid.Must(uuid.NewV7()), start)
	bad.UserID = u.ID
	bad.CodeHash = []byte("short")
	if err := s.InsertToken(t.Context(), bad); err == nil || errors.Is(err, contracts.ErrLiveTokenExists) {
		t.Errorf("short hash: %v, want a check violation", err)
	}
}

func TestStoreMarkEmailVerifiedKeepsFirstTime(t *testing.T) {
	t.Parallel()
	s := &store{db: dbtest.New(t, migrations.FS)}
	u := dbUser(knownEmail)
	if err := s.CreateUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{start.Add(time.Minute), start.Add(time.Hour)} {
		if err := s.MarkEmailVerified(t.Context(), u.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.GetUserByID(t.Context(), u.ID)
	if got.EmailVerifiedAt == nil || !got.EmailVerifiedAt.Equal(start.Add(time.Minute)) || !got.UpdatedAt.Equal(start.Add(time.Hour)) {
		t.Errorf("user = %+v, want the first verification time kept", got)
	}
	if err := s.MarkEmailVerified(t.Context(), uuid.Must(uuid.NewV7()), start); !errors.Is(err, contracts.ErrUserNotFound) {
		t.Errorf("unknown user = %v", err)
	}
}

// sentCode returns the code in the newest verification notice.
func sentCode(t *testing.T, n *fakes.Notifier) string {
	t.Helper()
	notes := n.Sent()
	for i := len(notes) - 1; i >= 0; i-- {
		if notes[i].Type == contracts.NotifyEmailVerification {
			return notes[i].Data["code"]
		}
	}
	t.Fatal("no verification code was sent")
	return ""
}

func wrongCode(right string) string {
	if right == "000000" {
		return "000001"
	}
	return "000000"
}

func TestVerifyEmailAgainstDatabase(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	svc, notifier := dbService(t, pool)
	if err := svc.SignUp(t.Context(), validSignUp()); err != nil {
		t.Fatal(err)
	}
	code := sentCode(t, notifier)

	// A wrong guess fails the call but its attempt is saved.
	in := contracts.VerifyEmailInput{Email: knownEmail, Code: wrongCode(code)}
	if err := svc.VerifyEmail(t.Context(), in); err != contracts.ErrInvalidVerificationCode {
		t.Fatalf("wrong code = %v", err)
	}
	var attempts int
	if err := pool.QueryRow(t.Context(), `SELECT attempts FROM auth.tokens`).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("attempts = %d, %v; want 1 saved despite the error", attempts, err)
	}

	in.Code = code
	if err := svc.VerifyEmail(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(t.Context(), knownEmail, rightPassword); err != nil {
		t.Errorf("login after verify = %v", err)
	}
}

// pausingClock sleeps in Now, which VerifyEmail and ResendVerification call
// between their read and their write, so unlocked requests would overlap.
type pausingClock struct{ contracts.Clock }

func (c pausingClock) Now() time.Time {
	time.Sleep(20 * time.Millisecond)
	return c.Clock.Now()
}

func TestConcurrentWrongGuessesBurnTheCodeOnce(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	svc, notifier := dbService(t, pool)
	if err := svc.SignUp(t.Context(), validSignUp()); err != nil {
		t.Fatal(err)
	}
	code := sentCode(t, notifier)
	svc.clock = pausingClock{svc.clock}

	const n = 12
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			errs[i] = svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: knownEmail, Code: wrongCode(code)})
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != contracts.ErrInvalidVerificationCode {
			t.Errorf("guess %d = %v", i, err)
		}
	}
	var attempts int
	var consumed bool
	if err := pool.QueryRow(t.Context(), `SELECT attempts, consumed_at IS NOT NULL FROM auth.tokens`).Scan(&attempts, &consumed); err != nil ||
		attempts != maxCodeAttempts || !consumed {
		t.Errorf("attempts %d, consumed %v, %v; want %d and burned", attempts, consumed, err, maxCodeAttempts)
	}
	if err := svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: knownEmail, Code: code}); err != contracts.ErrInvalidVerificationCode {
		t.Errorf("right code after burn = %v", err)
	}
}

func TestConcurrentResendsIssueOneCode(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	svc, notifier := dbService(t, pool)
	if err := svc.SignUp(t.Context(), validSignUp()); err != nil {
		t.Fatal(err)
	}
	svc.clock.(*fakes.Clock).Advance(resendCooldown)
	svc.clock = pausingClock{svc.clock}

	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { errs[i] = svc.ResendVerification(t.Context(), knownEmail) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("resend %d = %v", i, err)
		}
	}
	var total, live int
	if err := pool.QueryRow(t.Context(), `SELECT count(*), count(*) FILTER (WHERE consumed_at IS NULL) FROM auth.tokens`).Scan(&total, &live); err != nil {
		t.Fatal(err)
	}
	codes := 0
	for _, note := range notifier.Sent() {
		if note.Type == contracts.NotifyEmailVerification {
			codes++
		}
	}
	if live != 1 || total != 2 || codes != 2 {
		t.Errorf("tokens %d (live %d), codes sent %d; want 2, 1 and 2 (signup plus one resend)", total, live, codes)
	}
}

// sessionFixture stores a user and returns a maker of sessions in one family.
func sessionFixture(t *testing.T) (*store, *pgxpool.Pool, *contracts.User, func(access, refresh string) *contracts.Session) {
	t.Helper()
	pool := dbtest.New(t, migrations.FS)
	s := &store{db: pool}
	u := dbUser(knownEmail)
	if err := s.CreateUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	family := uuid.Must(uuid.NewV7())
	return s, pool, u, func(access, refresh string) *contracts.Session {
		return &contracts.Session{
			ID: uuid.Must(uuid.NewV7()), FamilyID: family, UserID: u.ID,
			AccessHash: hashToken(access), RefreshHash: hashToken(refresh),
			AccessExpiresAt: start.Add(accessTTL), RefreshExpiresAt: start.Add(refreshTTL), CreatedAt: start,
		}
	}
}

func TestStoreSessions(t *testing.T) {
	t.Parallel()
	s, pool, u, newSession := sessionFixture(t)
	a := newSession("a1", "r1")
	if err := s.CreateSession(t.Context(), a); err != nil {
		t.Fatal(err)
	}

	p, err := s.PrincipalByAccess(t.Context(), hashToken("a1"), start)
	if err != nil || p.UserID != u.ID || p.SessionID != a.ID || p.FamilyID != a.FamilyID || p.Role != contracts.RoleUser {
		t.Errorf("principal = %+v, %v", p, err)
	}
	// The role is read from the user at check time.
	if _, err := pool.Exec(t.Context(), `UPDATE auth.users SET role = 'admin' WHERE id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.PrincipalByAccess(t.Context(), hashToken("a1"), start); p.Role != contracts.RoleAdmin {
		t.Errorf("role = %q, want admin", p.Role)
	}
	if _, err := s.PrincipalByAccess(t.Context(), hashToken("a1"), start.Add(accessTTL)); !errors.Is(err, contracts.ErrSessionNotFound) {
		t.Errorf("expired access = %v", err)
	}

	// Hashes are unique and the expiry order is enforced.
	dup := newSession("a1", "r3")
	if err := s.CreateSession(t.Context(), dup); err == nil {
		t.Error("stored a duplicate access hash")
	}
	bad := newSession("a4", "r4")
	bad.AccessExpiresAt = bad.RefreshExpiresAt.Add(time.Second)
	if err := s.CreateSession(t.Context(), bad); err == nil {
		t.Error("stored an access token that outlives its login")
	}
}

func TestStoreRefreshRotation(t *testing.T) {
	t.Parallel()
	s, _, _, newSession := sessionFixture(t)
	a := newSession("a1", "r1")
	if err := s.CreateSession(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	got, err := s.LockSessionByRefresh(t.Context(), hashToken("r1"))
	if err != nil || got.ID != a.ID || !got.RefreshExpiresAt.Equal(a.RefreshExpiresAt) || got.RotatedAt != nil || got.ParentID != nil {
		t.Errorf("lock = %+v, %v", got, err)
	}
	if err := s.MarkSessionRotated(t.Context(), a.ID, start); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSessionRotated(t.Context(), a.ID, start); !errors.Is(err, contracts.ErrSessionNotFound) {
		t.Errorf("rotate twice = %v", err)
	}
	if _, err := s.PrincipalByAccess(t.Context(), hashToken("a1"), start); !errors.Is(err, contracts.ErrSessionNotFound) {
		t.Errorf("rotated access = %v", err)
	}

	b := newSession("a2", "r2")
	b.ParentID = &a.ID
	if err := s.CreateSession(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	if got, err := s.LockSessionByRefresh(t.Context(), hashToken("r2")); err != nil || got.ParentID == nil || *got.ParentID != a.ID {
		t.Errorf("child = %+v, %v; want parent %v", got, err, a.ID)
	}
	if err := s.RevokeFamily(t.Context(), a.FamilyID, start); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PrincipalByAccess(t.Context(), hashToken("a2"), start); !errors.Is(err, contracts.ErrSessionNotFound) {
		t.Errorf("revoked access = %v", err)
	}
	if _, err := s.LockSessionByRefresh(t.Context(), hashToken("nope")); !errors.Is(err, contracts.ErrSessionNotFound) {
		t.Errorf("unknown refresh = %v", err)
	}
}

func TestStoreRevokeUserSessions(t *testing.T) {
	t.Parallel()
	s, _, u, newSession := sessionFixture(t)
	other := dbUser("grace@example.com")
	if err := s.CreateUser(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	first, second, theirs := newSession("a1", "r1"), newSession("a2", "r2"), newSession("a3", "r3")
	second.FamilyID = uuid.Must(uuid.NewV7())
	theirs.FamilyID, theirs.UserID = uuid.Must(uuid.NewV7()), other.ID
	for _, ss := range []*contracts.Session{first, second, theirs} {
		if err := s.CreateSession(t.Context(), ss); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RevokeUserSessions(t.Context(), u.ID, start); err != nil {
		t.Fatal(err)
	}
	for _, access := range []string{"a1", "a2"} {
		if _, err := s.PrincipalByAccess(t.Context(), hashToken(access), start); !errors.Is(err, contracts.ErrSessionNotFound) {
			t.Errorf("%s after revoking the user = %v", access, err)
		}
	}
	if p, err := s.PrincipalByAccess(t.Context(), hashToken("a3"), start); err != nil || p.UserID != other.ID {
		t.Errorf("another user's session = %+v, %v", p, err)
	}
}

func TestConcurrentRetriesOfOneRefreshTokenAllSucceed(t *testing.T) {
	t.Parallel()
	for _, n := range []int{2, 6} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			pool := dbtest.New(t, migrations.FS)
			svc, notifier := dbService(t, pool)
			if err := svc.SignUp(t.Context(), validSignUp()); err != nil {
				t.Fatal(err)
			}
			if err := svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: knownEmail, Code: sentCode(t, notifier)}); err != nil {
				t.Fatal(err)
			}
			got, err := svc.Login(t.Context(), knownEmail, rightPassword)
			if err != nil {
				t.Fatal(err)
			}
			svc.clock = pausingClock{svc.clock}

			errs := make([]error, n)
			var wg sync.WaitGroup
			for i := range n {
				wg.Go(func() { _, errs[i] = svc.Refresh(t.Context(), got.Tokens.RefreshToken) })
			}
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Errorf("refresh %d = %v", i, err)
				}
			}
			// One call rotates; the others wait for it and are retries within
			// the grace period, each getting its own pair.
			var rows, rotated, live int
			if err := pool.QueryRow(t.Context(), `SELECT count(*), count(rotated_at), count(*) FILTER (WHERE revoked_at IS NULL AND rotated_at IS NULL) FROM auth.sessions`).Scan(&rows, &rotated, &live); err != nil {
				t.Fatal(err)
			}
			reuses := 0
			for _, ev := range svc.auditor.(*fakes.Auditor).Events() {
				if ev.Action == "auth.refresh_token_reused" {
					reuses++
				}
			}
			if rows != n+1 || rotated != 1 || live != n || reuses != 0 {
				t.Errorf("sessions %d, rotated %d, live %d, reuses %d; want %d, 1, %d and 0", rows, rotated, live, reuses, n+1, n)
			}
		})
	}
}

func TestSessionTimesMatchWhatIsStored(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	svc, notifier := dbService(t, pool)
	if err := svc.SignUp(t.Context(), validSignUp()); err != nil {
		t.Fatal(err)
	}
	if err := svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: knownEmail, Code: sentCode(t, notifier)}); err != nil {
		t.Fatal(err)
	}
	// PostgreSQL keeps microseconds; the clock has nanoseconds to lose.
	svc.clock = fakes.NewClock(start.Add(1500 * time.Nanosecond))
	login, err := svc.Login(t.Context(), knownEmail, rightPassword)
	if err != nil {
		t.Fatal(err)
	}
	next, err := svc.Refresh(t.Context(), login.Tokens.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if next.RefreshExpiresAt != login.Tokens.RefreshExpiresAt || next.AccessExpiresAt.Location() != time.UTC {
		t.Errorf("login says the login ends at %v, refresh says %v", login.Tokens.RefreshExpiresAt, next.RefreshExpiresAt)
	}
	var accessEnd time.Time
	if err := pool.QueryRow(t.Context(), `SELECT access_expires_at FROM auth.sessions WHERE access_hash = $1`,
		hashToken(next.AccessToken)).Scan(&accessEnd); err != nil {
		t.Fatal(err)
	}
	if !accessEnd.Equal(next.AccessExpiresAt) {
		t.Errorf("stored access expiry %v, returned %v", accessEnd, next.AccessExpiresAt)
	}
}

// slowInsertStore holds a refresh between rotating its session and inserting
// the next one, the window in which a revoke could miss the new session. It
// closes entered once the refresh is in that window.
type slowInsertStore struct {
	*store
	entered chan struct{}
	once    *sync.Once
}

func (s slowInsertStore) CreateSession(ctx context.Context, ss *contracts.Session) error {
	s.once.Do(func() { close(s.entered) })
	time.Sleep(50 * time.Millisecond)
	return s.store.CreateSession(ctx, ss)
}

func TestRevokeDuringRefreshCatchesTheNewSession(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		revoke func(t *testing.T, svc *AuthService, first contracts.TokenPair, p contracts.Principal)
	}{
		{"reuse of an older token", func(t *testing.T, svc *AuthService, first contracts.TokenPair, _ contracts.Principal) {
			if _, err := svc.Refresh(t.Context(), first.RefreshToken); err != contracts.ErrInvalidSession {
				t.Errorf("reuse = %v", err)
			}
		}},
		{"logout", func(t *testing.T, svc *AuthService, _ contracts.TokenPair, p contracts.Principal) {
			if err := svc.Logout(t.Context(), p); err != nil {
				t.Error(err)
			}
		}},
		{"logout-all", func(t *testing.T, svc *AuthService, _ contracts.TokenPair, p contracts.Principal) {
			if err := svc.LogoutAll(t.Context(), p); err != nil {
				t.Error(err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pool := dbtest.New(t, migrations.FS)
			svc, notifier := dbService(t, pool)
			if err := svc.SignUp(t.Context(), validSignUp()); err != nil {
				t.Fatal(err)
			}
			if err := svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: knownEmail, Code: sentCode(t, notifier)}); err != nil {
				t.Fatal(err)
			}
			login, err := svc.Login(t.Context(), knownEmail, rightPassword)
			if err != nil {
				t.Fatal(err)
			}
			second, err := svc.Refresh(t.Context(), login.Tokens.RefreshToken)
			if err != nil {
				t.Fatal(err)
			}
			p, err := svc.VerifyAccessToken(t.Context(), second.AccessToken)
			if err != nil {
				t.Fatal(err)
			}
			slow := slowInsertStore{store: svc.store.(*store), entered: make(chan struct{}), once: &sync.Once{}}
			svc.store = slow

			var wg sync.WaitGroup
			wg.Go(func() { _, _ = svc.Refresh(t.Context(), second.RefreshToken) })
			// Wait until the refresh has rotated its session and not yet
			// inserted the next one, however slow the machine is.
			<-slow.entered
			wg.Go(func() { tt.revoke(t, svc, login.Tokens, p) })
			wg.Wait()

			var live int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM auth.sessions WHERE revoked_at IS NULL AND rotated_at IS NULL`).Scan(&live); err != nil {
				t.Fatal(err)
			}
			if live != 0 {
				t.Errorf("%d live sessions after the revoke, want 0", live)
			}
		})
	}
}

func TestStorePasswordAndLockout(t *testing.T) {
	t.Parallel()
	s, _, u, _ := sessionFixture(t)
	ctx := t.Context()
	if n, until, err := s.LoginFailures(ctx, u.ID); err != nil || n != 0 || until != nil {
		t.Fatalf("fresh user: %d, %v, %v", n, until, err)
	}
	lock := start.Add(lockoutDuration)
	if err := s.SetLoginFailures(ctx, u.ID, 3, &lock); err != nil {
		t.Fatal(err)
	}
	if n, until, err := s.LoginFailures(ctx, u.ID); err != nil || n != 3 || until == nil || !until.Equal(lock) {
		t.Errorf("after set: %d, %v, %v", n, until, err)
	}
	if err := s.SetPassword(ctx, u.ID, "$2a$04$new", start.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetUserByID(ctx, u.ID)
	if got.PasswordHash != "$2a$04$new" || !got.UpdatedAt.Equal(start.Add(time.Hour)) {
		t.Errorf("after SetPassword: %+v", got)
	}
	if n, until, _ := s.LoginFailures(ctx, u.ID); n != 0 || until != nil {
		t.Errorf("SetPassword kept the lockout: %d, %v", n, until)
	}
	missing := uuid.Must(uuid.NewV7())
	for name, err := range map[string]error{
		"SetPassword":      s.SetPassword(ctx, missing, "x", start),
		"SetLoginFailures": s.SetLoginFailures(ctx, missing, 1, nil),
	} {
		if !errors.Is(err, contracts.ErrUserNotFound) {
			t.Errorf("%s on a missing user = %v", name, err)
		}
	}
	if _, _, err := s.LoginFailures(ctx, missing); !errors.Is(err, contracts.ErrUserNotFound) {
		t.Errorf("LoginFailures on a missing user = %v", err)
	}
	if err := s.InsertToken(ctx, &contracts.Token{ID: uuid.Must(uuid.NewV7()), UserID: u.ID, Purpose: contracts.TokenPasswordReset,
		CodeHash: make([]byte, 32), ExpiresAt: start.Add(codeTTL), CreatedAt: start}); err != nil {
		t.Errorf("a reset token: %v", err)
	}
}

func TestStoreCloseUser(t *testing.T) {
	t.Parallel()
	s, _, u, _ := sessionFixture(t)
	ctx := t.Context()
	if got, _ := s.GetUserByID(ctx, u.ID); got.ClosedAt != nil {
		t.Fatalf("a new user is closed: %v", got.ClosedAt)
	}
	at := start.Add(time.Hour)
	if err := s.CloseUser(ctx, u.ID, at); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetUserByEmail(ctx, u.Email)
	if err != nil || got.ClosedAt == nil || !got.ClosedAt.Equal(at) || !got.UpdatedAt.Equal(at) {
		t.Errorf("closed user: %+v, %v", got, err)
	}
	if err := s.CloseUser(ctx, u.ID, at.Add(time.Hour)); !errors.Is(err, contracts.ErrUserNotFound) {
		t.Errorf("closing twice = %v", err)
	}
	if got, _ := s.GetUserByID(ctx, u.ID); !got.ClosedAt.Equal(at) {
		t.Errorf("closing twice moved the time to %v", got.ClosedAt)
	}
	if err := s.CloseUser(ctx, uuid.Must(uuid.NewV7()), at); !errors.Is(err, contracts.ErrUserNotFound) {
		t.Errorf("closing a missing user = %v", err)
	}
	reopened := at.Add(2 * time.Hour)
	if err := s.ReopenUser(ctx, u.ID, reopened); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetUserByID(ctx, u.ID); got.ClosedAt != nil || !got.UpdatedAt.Equal(reopened) {
		t.Errorf("reopened user: %+v", got)
	}
	if err := s.ReopenUser(ctx, u.ID, reopened); !errors.Is(err, contracts.ErrUserNotFound) {
		t.Errorf("reopening an open user = %v", err)
	}
	if err := s.CloseUser(ctx, u.ID, reopened.Add(time.Hour)); err != nil {
		t.Errorf("closing again after reopening = %v", err)
	}
}

func TestStoreSessionDevicesAndOtherSessions(t *testing.T) {
	t.Parallel()
	s, _, u, session := sessionFixture(t)
	ctx := t.Context()
	if seen, known, err := s.SessionHistory(ctx, u.ID, "Phone/1.0", start.Add(-time.Hour)); err != nil || seen || known {
		t.Fatalf("no sessions: %v %v %v", seen, known, err)
	}
	mine := session("a1", "r1")
	mine.UserAgent = "Phone/1.0"
	other := session("a2", "r2")
	other.FamilyID = uuid.Must(uuid.NewV7())
	for _, ss := range []*contracts.Session{mine, other} {
		if err := s.CreateSession(ctx, ss); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LockSessionByRefresh(ctx, hashToken("r1"))
	if err != nil || got.UserAgent != "Phone/1.0" {
		t.Errorf("user agent round trip: %+v, %v", got, err)
	}
	for _, tt := range []struct {
		ua          string
		since       time.Time
		seen, known bool
	}{
		{"Phone/1.0", start, true, true},
		{"Laptop/2.0", start, true, false},
		{"Phone/1.0", start.Add(time.Second), false, false},
	} {
		seen, known, err := s.SessionHistory(ctx, u.ID, tt.ua, tt.since)
		if err != nil || seen != tt.seen || known != tt.known {
			t.Errorf("SessionHistory(%q, %v) = %v, %v, %v", tt.ua, tt.since, seen, known, err)
		}
	}
	if err := s.RevokeOtherSessions(ctx, u.ID, mine.FamilyID, start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PrincipalByAccess(ctx, hashToken("a1"), start); err != nil {
		t.Errorf("kept family: %v", err)
	}
	if _, err := s.PrincipalByAccess(ctx, hashToken("a2"), start); !errors.Is(err, contracts.ErrSessionNotFound) {
		t.Errorf("other family: %v", err)
	}
}

func TestConcurrentWrongPasswordsLockOnce(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	svc, n := dbService(t, pool)
	if err := svc.SignUp(t.Context(), validSignUp()); err != nil {
		t.Fatal(err)
	}
	const tries = 3 * maxLoginFailures
	var wg sync.WaitGroup
	for range tries {
		wg.Go(func() {
			if _, err := svc.Login(t.Context(), knownEmail, wrongPassword); err != contracts.ErrInvalidCredentials {
				t.Errorf("wrong password = %v", err)
			}
		})
	}
	wg.Wait()
	locks := 0
	for _, s := range n.Sent() {
		if s.Type == contracts.NotifySecurityAlert {
			locks++
		}
	}
	if locks != 1 {
		t.Errorf("%d lock alerts for %d concurrent failures, want 1", locks, tries)
	}
	u, err := svc.store.GetUserByEmail(t.Context(), knownEmail)
	if err != nil {
		t.Fatal(err)
	}
	if failures, until, _ := svc.store.LoginFailures(t.Context(), u.ID); failures != 0 || until == nil {
		t.Errorf("after the lock: failures %d, locked until %v", failures, until)
	}
}

func TestConcurrentWrongPasswordsAreAllCounted(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	svc, _ := dbService(t, pool)
	if err := svc.SignUp(t.Context(), validSignUp()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range maxLoginFailures - 1 {
		wg.Go(func() { _, _ = svc.Login(t.Context(), knownEmail, wrongPassword) })
	}
	wg.Wait()
	u, err := svc.store.GetUserByEmail(t.Context(), knownEmail)
	if err != nil {
		t.Fatal(err)
	}
	if failures, until, _ := svc.store.LoginFailures(t.Context(), u.ID); failures != maxLoginFailures-1 || until != nil {
		t.Errorf("failures %d, locked until %v; want %d, none", failures, until, maxLoginFailures-1)
	}
}

func TestStoreUpdateProfile(t *testing.T) {
	t.Parallel()
	pool := dbtest.New(t, migrations.FS)
	s := &store{db: pool}
	u := dbUser(knownEmail)
	if err := s.CreateUser(t.Context(), u); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetUserByID(t.Context(), u.ID); err != nil || got.Country != "" || got.Phone != "" {
		t.Fatalf("new user profile: %+v, %v", got, err)
	}
	at := start.Add(time.Hour)
	if err := s.UpdateProfile(t.Context(), u.ID, contracts.ProfileUpdate{
		FirstName: "Augusta", LastName: "King", Country: "NG", Phone: "+2348031234567", SalaryDay: 25, At: at}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetUserByEmail(t.Context(), knownEmail)
	if err != nil || got.FirstName != "Augusta" || got.LastName != "King" || got.Country != "NG" ||
		got.Phone != "+2348031234567" || got.SalaryDay != 25 || !got.UpdatedAt.Equal(at) {
		t.Errorf("after update: %+v, %v", got, err)
	}
	if err := s.UpdateProfile(t.Context(), uuid.Must(uuid.NewV7()), contracts.ProfileUpdate{FirstName: "A", LastName: "B", At: at}); !errors.Is(err, contracts.ErrUserNotFound) {
		t.Errorf("unknown user: %v", err)
	}
	// The database refuses a half-set profile and malformed values.
	for _, bad := range []contracts.ProfileUpdate{
		{FirstName: "A", LastName: "B", Country: "NG", At: at},
		{FirstName: "A", LastName: "B", Phone: "+2348031234567", At: at},
		{FirstName: "A", LastName: "B", Country: "ng", Phone: "+2348031234567", At: at},
		{FirstName: "A", LastName: "B", Country: "NG", Phone: "08031234567", At: at},
		{FirstName: "A", LastName: "B", SalaryDay: 32, At: at},
	} {
		if err := s.UpdateProfile(t.Context(), u.ID, bad); err == nil {
			t.Errorf("UpdateProfile(%+v) = nil", bad)
		}
	}
}

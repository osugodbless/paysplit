package auth

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/crypto"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
	"github.com/osugodbless/paysplit/test/fakes"
)

const (
	knownEmail    = "ada@example.com"
	rightPassword = "correct-horse-battery"
	wrongPassword = "wrong-horse-battery"
	unknownEmail  = "nobody@example.com"
)

var start = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

// memStore is an in-memory contracts.AuthStore keyed by email.
type memStore struct {
	mu    sync.Mutex
	users map[string]*contracts.User
	err   error // returned by every call when set
	// lostOwner makes GetUserByEmail miss, as if a taken email's row vanished.
	lostOwner bool
}

func (s *memStore) CreateUser(_ context.Context, u *contracts.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if _, ok := s.users[u.Email]; ok {
		return contracts.ErrUserAlreadyExists
	}
	c := *u
	s.users[u.Email] = &c
	return nil
}

func (s *memStore) GetUserByEmail(_ context.Context, email string) (*contracts.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	u, ok := s.users[email]
	if !ok || s.lostOwner {
		return nil, contracts.ErrUserNotFound
	}
	c := *u
	return &c, nil
}

func (s *memStore) GetUserByID(_ context.Context, id uuid.UUID) (*contracts.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	for _, u := range s.users {
		if u.ID == id {
			c := *u
			return &c, nil
		}
	}
	return nil, contracts.ErrUserNotFound
}

func (s *memStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.users)
}

// countingHasher counts calls into a real, fast hasher.
type countingHasher struct {
	*crypto.PasswordHasher
	mu                    sync.Mutex
	hashes, verifies, unk int
}

func (h *countingHasher) Hash(p string) (string, error) {
	h.mu.Lock()
	h.hashes++
	h.mu.Unlock()
	return h.PasswordHasher.Hash(p)
}

func (h *countingHasher) Verify(hash, p string) (bool, error) {
	h.mu.Lock()
	h.verifies++
	h.mu.Unlock()
	return h.PasswordHasher.Verify(hash, p)
}

func (h *countingHasher) VerifyUnknownUser(p string) {
	h.mu.Lock()
	h.unk++
	h.mu.Unlock()
	h.PasswordHasher.VerifyUnknownUser(p)
}

func (h *countingHasher) counts() (hashes, verifies, unknown int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hashes, h.verifies, h.unk
}

type env struct {
	svc      *AuthService
	store    *memStore
	hasher   *countingHasher
	uow      *fakes.UnitOfWork
	notifier *fakes.Notifier
	auditor  *fakes.Auditor
	clock    *fakes.Clock
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ph, err := crypto.NewPasswordHasher(bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{
		store: &memStore{users: map[string]*contracts.User{}}, hasher: &countingHasher{PasswordHasher: ph},
		uow: &fakes.UnitOfWork{}, notifier: &fakes.Notifier{}, auditor: &fakes.Auditor{}, clock: fakes.NewClock(start),
	}
	e.svc = &AuthService{
		store: e.store, uow: e.uow, hasher: e.hasher, notifier: e.notifier,
		auditor: e.auditor, clock: e.clock, newID: fakes.SequentialIDs(),
	}
	return e
}

func validSignUp() contracts.SignUpInput {
	return contracts.SignUpInput{
		FirstName: "Ada", LastName: "Lovelace", Email: knownEmail,
		Password: rightPassword, ConfirmPassword: rightPassword,
	}
}

// withUser signs up knownEmail and forgets the notices and events it made.
func (e *env) withUser(t *testing.T) *contracts.User {
	t.Helper()
	if err := e.svc.SignUp(t.Context(), validSignUp()); err != nil {
		t.Fatal(err)
	}
	*e.notifier = fakes.Notifier{}
	*e.auditor = fakes.Auditor{}
	u, err := e.store.GetUserByEmail(t.Context(), knownEmail)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func (e *env) post(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	NewHandler(e.svc, httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))).RegisterAuthRoutes(mux)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

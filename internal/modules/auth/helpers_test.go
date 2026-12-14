package auth

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	firstCode     = "123456"
)

var start = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

// memStore is an in-memory contracts.AuthStore keyed by email.
type memStore struct {
	mu       sync.Mutex
	users    map[string]*contracts.User
	tokens   []*contracts.Token
	sessions []*contracts.Session
	err      error // returned by every call when set
	// lostOwner makes GetUserByEmail miss, as if a taken email's row vanished.
	lostOwner bool
	failures  map[uuid.UUID]int
	locked    map[uuid.UUID]time.Time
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

func (s *memStore) LockUser(_ context.Context, _ uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *memStore) MarkEmailVerified(_ context.Context, id uuid.UUID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, u := range s.users {
		if u.ID == id {
			if u.EmailVerifiedAt == nil {
				u.EmailVerifiedAt = &at
			}
			u.UpdatedAt = at
			return nil
		}
	}
	return contracts.ErrUserNotFound
}

func (s *memStore) InsertToken(_ context.Context, t *contracts.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if s.live(t.UserID, t.Purpose) != nil {
		return contracts.ErrLiveTokenExists
	}
	c := *t
	s.tokens = append(s.tokens, &c)
	return nil
}

func (s *memStore) ConsumeLiveTokens(_ context.Context, userID uuid.UUID, p contracts.TokenPurpose, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if t := s.live(userID, p); t != nil {
		t.ConsumedAt = &at
	}
	return nil
}

func (s *memStore) LockLiveToken(_ context.Context, userID uuid.UUID, p contracts.TokenPurpose) (*contracts.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	t := s.live(userID, p)
	if t == nil {
		return nil, contracts.ErrTokenNotFound
	}
	c := *t
	return &c, nil
}

func (s *memStore) UpdateToken(_ context.Context, t *contracts.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, have := range s.tokens {
		if have.ID == t.ID {
			have.Attempts, have.ConsumedAt = t.Attempts, t.ConsumedAt
			return nil
		}
	}
	return contracts.ErrTokenNotFound
}

func (s *memStore) RecentTokens(_ context.Context, userID uuid.UUID, p contracts.TokenPurpose, since time.Time) (int, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, time.Time{}, s.err
	}
	var (
		n      int
		latest time.Time
	)
	for _, t := range s.tokens {
		if t.UserID == userID && t.Purpose == p && !t.CreatedAt.Before(since) {
			n++
			if t.CreatedAt.After(latest) {
				latest = t.CreatedAt
			}
		}
	}
	return n, latest, nil
}

func (s *memStore) CreateSession(_ context.Context, ss *contracts.Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	c := *ss
	s.sessions = append(s.sessions, &c)
	return nil
}

func (s *memStore) SessionOwner(ctx context.Context, h []byte) (uuid.UUID, error) {
	ss, err := s.LockSessionByRefresh(ctx, h)
	if err != nil {
		return uuid.Nil, err
	}
	return ss.UserID, nil
}

func (s *memStore) LockSessionByRefresh(_ context.Context, h []byte) (*contracts.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	for _, ss := range s.sessions {
		if string(ss.RefreshHash) == string(h) {
			c := *ss
			return &c, nil
		}
	}
	return nil, contracts.ErrSessionNotFound
}

func (s *memStore) MarkSessionRotated(_ context.Context, id uuid.UUID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, ss := range s.sessions {
		if ss.ID == id && ss.RotatedAt == nil {
			ss.RotatedAt = &at
			return nil
		}
	}
	return contracts.ErrSessionNotFound
}

func (s *memStore) ReplacementRotated(_ context.Context, id uuid.UUID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, s.err
	}
	for _, ss := range s.sessions {
		if ss.ParentID != nil && *ss.ParentID == id && ss.RotatedAt != nil {
			return true, nil
		}
	}
	return false, nil
}

func (s *memStore) revokeWhere(at time.Time, match func(*contracts.Session) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, ss := range s.sessions {
		if match(ss) && ss.RevokedAt == nil {
			ss.RevokedAt = &at
		}
	}
	return nil
}

func (s *memStore) RevokeFamily(_ context.Context, familyID uuid.UUID, at time.Time) error {
	return s.revokeWhere(at, func(ss *contracts.Session) bool { return ss.FamilyID == familyID })
}

func (s *memStore) RevokeUserSessions(_ context.Context, userID uuid.UUID, at time.Time) error {
	return s.revokeWhere(at, func(ss *contracts.Session) bool { return ss.UserID == userID })
}

func (s *memStore) CloseUser(_ context.Context, id uuid.UUID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, u := range s.users {
		if u.ID == id && u.ClosedAt == nil {
			u.ClosedAt, u.UpdatedAt = &at, at
			return nil
		}
	}
	return contracts.ErrUserNotFound
}

func (s *memStore) ReopenUser(_ context.Context, id uuid.UUID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, u := range s.users {
		if u.ID == id && u.ClosedAt != nil {
			u.ClosedAt, u.UpdatedAt = nil, at
			return nil
		}
	}
	return contracts.ErrUserNotFound
}

func (s *memStore) SetPassword(_ context.Context, id uuid.UUID, hash string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, u := range s.users {
		if u.ID == id {
			u.PasswordHash, u.UpdatedAt = hash, at
			delete(s.failures, id)
			delete(s.locked, id)
			return nil
		}
	}
	return contracts.ErrUserNotFound
}

func (s *memStore) LoginFailures(_ context.Context, id uuid.UUID) (int, *time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, nil, s.err
	}
	var until *time.Time
	if t, ok := s.locked[id]; ok {
		until = &t
	}
	return s.failures[id], until, nil
}

func (s *memStore) SetLoginFailures(_ context.Context, id uuid.UUID, n int, until *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if s.failures == nil {
		s.failures, s.locked = map[uuid.UUID]int{}, map[uuid.UUID]time.Time{}
	}
	s.failures[id] = n
	delete(s.locked, id)
	if until != nil {
		s.locked[id] = *until
	}
	return nil
}

func (s *memStore) RevokeOtherSessions(_ context.Context, userID, keep uuid.UUID, at time.Time) error {
	return s.revokeWhere(at, func(ss *contracts.Session) bool { return ss.UserID == userID && ss.FamilyID != keep })
}

func (s *memStore) SessionHistory(_ context.Context, userID uuid.UUID, ua string, since time.Time) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, false, s.err
	}
	var seen, known bool
	for _, ss := range s.sessions {
		if ss.UserID == userID && !ss.CreatedAt.Before(since) {
			seen = true
			known = known || ss.UserAgent == ua
		}
	}
	return seen, known, nil
}

func (s *memStore) PrincipalByAccess(_ context.Context, h []byte, now time.Time) (contracts.Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return contracts.Principal{}, s.err
	}
	for _, ss := range s.sessions {
		if string(ss.AccessHash) != string(h) || ss.RotatedAt != nil || ss.RevokedAt != nil || !now.Before(ss.AccessExpiresAt) {
			continue
		}
		for _, u := range s.users {
			if u.ID == ss.UserID {
				return contracts.Principal{UserID: u.ID, SessionID: ss.ID, FamilyID: ss.FamilyID, Role: u.Role}, nil
			}
		}
	}
	return contracts.Principal{}, contracts.ErrSessionNotFound
}

// allSessions returns copies of every session, oldest first.
func (s *memStore) allSessions() []contracts.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]contracts.Session, len(s.sessions))
	for i, ss := range s.sessions {
		out[i] = *ss
	}
	return out
}

func (s *memStore) live(userID uuid.UUID, p contracts.TokenPurpose) *contracts.Token {
	for _, t := range s.tokens {
		if t.UserID == userID && t.Purpose == p && t.ConsumedAt == nil {
			return t
		}
	}
	return nil
}

// allTokens returns copies of every token, oldest first.
func (s *memStore) allTokens() []contracts.Token {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]contracts.Token, len(s.tokens))
	for i, t := range s.tokens {
		out[i] = *t
	}
	return out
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
	codes    []string // handed out in order; then "123456"
	tokens   int      // tokens handed out so far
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
		auditor: e.auditor, clock: e.clock, newID: fakes.SequentialIDs(), newCode: e.nextCode, newToken: e.nextToken,
	}
	return e
}

func (e *env) nextCode() (string, error) {
	if len(e.codes) == 0 {
		return firstCode, nil
	}
	c := e.codes[0]
	e.codes = e.codes[1:]
	return c, nil
}

// nextToken returns tok-1, tok-2, ... so tests can name tokens.
func (e *env) nextToken() (string, error) {
	e.tokens++
	return "tok-" + strconv.Itoa(e.tokens), nil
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

// withVerifiedUser signs up knownEmail, verifies it and forgets the notices
// and events that made.
func (e *env) withVerifiedUser(t *testing.T) *contracts.User {
	t.Helper()
	e.withUser(t)
	if err := e.svc.VerifyEmail(t.Context(), contracts.VerifyEmailInput{Email: knownEmail, Code: firstCode}); err != nil {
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
	return e.postWith(t, path, body, "")
}

// postWith sends authorization as the Authorization header when it is set.
func (e *env) postWith(t *testing.T, path, body, authorization string) *httptest.ResponseRecorder {
	t.Helper()
	return e.send(t, http.MethodPost, path, body, authorization)
}

func (e *env) send(t *testing.T, method, path, body, authorization string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	res := httpx.NewResponder(slog.New(slog.NewTextHandler(io.Discard, nil)))
	NewHandler(e.svc, e.svc, res).RegisterAuthRoutes(mux)
	(&AdminHandler{admin: e.svc, auth: e.svc, verifier: e.svc, res: res}).RegisterRoutes(mux)
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func (s *memStore) UpdateProfile(_ context.Context, id uuid.UUID, p contracts.ProfileUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	for _, u := range s.users {
		if u.ID == id {
			u.FirstName, u.LastName, u.Country, u.Phone, u.SalaryDay, u.UpdatedAt = p.FirstName, p.LastName, p.Country, p.Phone, p.SalaryDay, p.At
			return nil
		}
	}
	return contracts.ErrUserNotFound
}

package notify

import (
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

var grace = uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-00000000067a")

// seed stores a notification directly, so tests control its time and id.
func (e env) seed(t *testing.T, user uuid.UUID, typ contracts.NotificationType, at time.Time, read bool) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	var readAt *time.Time
	if read {
		readAt = &at
	}
	if _, err := e.pool.Exec(t.Context(), `
		INSERT INTO notify.notifications (id, user_id, type, event_key, title, body, created_at, read_at)
		VALUES ($1, $2, $3, $4, 'Title', 'Body', $5, $6)`, id, user, typ, id.String(), at, readAt); err != nil {
		t.Fatal(err)
	}
	return id
}

func ids(entries []Entry) []uuid.UUID {
	out := make([]uuid.UUID, len(entries))
	for i, en := range entries {
		out[i] = en.ID
	}
	return out
}

// listAll follows next cursors to the end and returns every page's ids.
func (e env) listAll(t *testing.T, user uuid.UUID, in ListInput) [][]uuid.UUID {
	t.Helper()
	var pages [][]uuid.UUID
	for range 20 {
		p, err := e.m.Service().List(t.Context(), user, in)
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, ids(p.Entries))
		if p.NextCursor == "" {
			return pages
		}
		in.Cursor = p.NextCursor
	}
	t.Fatal("pagination did not end")
	return nil
}

func TestListPagesNewestFirst(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	n1 := e.seed(t, ada, contracts.NotifyWelcome, start, true)
	// Two at the same instant: the id breaks the tie.
	n2 := e.seed(t, ada, contracts.NotifySecurityAlert, start.Add(time.Minute), false)
	n3 := e.seed(t, ada, contracts.NotifySecurityAlert, start.Add(time.Minute), false)
	n4 := e.seed(t, ada, contracts.NotifyTransferFailed, start.Add(2*time.Minute), true)
	n5 := e.seed(t, ada, contracts.NotifySalaryReceived, start.Add(3*time.Minute), false)
	e.seed(t, ada, contracts.NotifyEmailVerification, start.Add(4*time.Minute), false)
	e.seed(t, ada, contracts.NotifyPasswordReset, start.Add(4*time.Minute), false)
	e.seed(t, grace, contracts.NotifyWelcome, start.Add(5*time.Minute), false)

	first, err := e.m.Service().List(t.Context(), ada, ListInput{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if first.Unread != 3 {
		t.Errorf("unread = %d, want 3 (no one-time codes, not grace's)", first.Unread)
	}
	got := e.listAll(t, ada, ListInput{Limit: 2})
	want := [][]uuid.UUID{{n5, n4}, {n3, n2}, {n1}}
	if !equalPages(got, want) {
		t.Errorf("pages = %v, want %v", got, want)
	}
	// Pages of 3 split the tied pair across a page boundary.
	if got := e.listAll(t, ada, ListInput{Limit: 3}); !equalPages(got, [][]uuid.UUID{{n5, n4, n3}, {n2, n1}}) {
		t.Errorf("pages of 3 = %v", got)
	}
	if got := e.listAll(t, ada, ListInput{Limit: 3, UnreadOnly: true}); !equalPages(got, [][]uuid.UUID{{n5, n3, n2}}) {
		t.Errorf("unread pages = %v", got)
	}
	// An exact multiple of the page size ends without an empty page.
	if got := e.listAll(t, ada, ListInput{Limit: 5}); !equalPages(got, [][]uuid.UUID{{n5, n4, n3, n2, n1}}) {
		t.Errorf("one full page = %v", got)
	}
	if got := e.listAll(t, grace, ListInput{}); len(got) != 1 || len(got[0]) != 1 {
		t.Errorf("grace's inbox = %v", got)
	}
}

func equalPages(a, b [][]uuid.UUID) bool {
	return slices.EqualFunc(a, b, slices.Equal)
}

func TestListEntryFields(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.seed(t, ada, contracts.NotifyTransferFailed, start, true)
	p, err := e.m.Service().List(t.Context(), ada, ListInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 1 {
		t.Fatalf("entries = %+v", p.Entries)
	}
	en := p.Entries[0]
	if en.ID != id || en.Type != contracts.NotifyTransferFailed || en.Title != "Title" || en.Body != "Body" ||
		!en.CreatedAt.Equal(start) || en.ReadAt == nil || !en.ReadAt.Equal(start) || p.NextCursor != "" || p.Unread != 0 {
		t.Errorf("page = %+v", p)
	}
}

func TestListDefaultPageSize(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	for i := range defaultPageSize + 1 {
		e.seed(t, ada, contracts.NotifySecurityAlert, start.Add(time.Duration(i)*time.Second), false)
	}
	p, err := e.m.Service().List(t.Context(), ada, ListInput{})
	if err != nil || len(p.Entries) != defaultPageSize || p.NextCursor == "" || p.Unread != defaultPageSize+1 {
		t.Errorf("page of %d, cursor %q, unread %d, err %v", len(p.Entries), p.NextCursor, p.Unread, err)
	}
}

func TestListRejects(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tests := []struct {
		name  string
		in    ListInput
		field string
	}{
		{"limit below 1", ListInput{Limit: -1}, "limit"},
		{"limit above 100", ListInput{Limit: maxPageSize + 1}, "limit"},
		{"cursor not base64", ListInput{Cursor: "!!"}, "cursor"},
		{"cursor without separator", ListInput{Cursor: encodeRaw("123")}, "cursor"},
		{"cursor with a bad time", ListInput{Cursor: encodeRaw("abc." + uuid.NewString())}, "cursor"},
		{"cursor with a bad id", ListInput{Cursor: encodeRaw("123.nope")}, "cursor"},
		{"cursor before 1970", ListInput{Cursor: encodeRaw("-210866803200000001." + grace.String())}, "cursor"},
		{"cursor at the lowest int64", ListInput{Cursor: encodeRaw("-9223372036854775808." + grace.String())}, "cursor"},
		{"cursor after year 9999", ListInput{Cursor: encodeRaw("253402300800000001." + grace.String())}, "cursor"},
		{"cursor with a plus sign", ListInput{Cursor: encodeRaw("+5." + grace.String())}, "cursor"},
		{"cursor with a leading zero", ListInput{Cursor: encodeRaw("05." + grace.String())}, "cursor"},
		{"cursor with a braced id", ListInput{Cursor: encodeRaw("5.{" + grace.String() + "}")}, "cursor"},
		{"cursor with an urn id", ListInput{Cursor: encodeRaw("5.urn:uuid:" + grace.String())}, "cursor"},
		{"cursor with an undashed id", ListInput{Cursor: encodeRaw("5.0193f0a27c1e7b559d2a00000000067a")}, "cursor"},
		{"cursor with an uppercase id", ListInput{Cursor: encodeRaw("5.0193F0A2-7C1E-7B55-9D2A-00000000067A")}, "cursor"},
		{"cursor with padding", ListInput{Cursor: encodeCursor(position{CreatedAt: start, ID: grace}) + "="}, "cursor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := e.m.Service().List(t.Context(), ada, tt.in)
			var ve *validator.Validator
			if !errors.As(err, &ve) || ve.Errors[tt.field] == "" || !errors.Is(err, contracts.ErrInvalidInput) {
				t.Errorf("List(%+v) = %v, want a %s field error", tt.in, err, tt.field)
			}
		})
	}
	if _, err := e.m.Service().List(t.Context(), ada, ListInput{Limit: maxPageSize}); err != nil {
		t.Errorf("limit 100 = %v", err)
	}
}

func TestCursorRoundTrip(t *testing.T) {
	t.Parallel()
	if want := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro(); maxCursorMicros != want {
		t.Errorf("maxCursorMicros = %d, want %d", maxCursorMicros, want)
	}
	for _, edge := range []time.Time{time.UnixMicro(0).UTC(), time.UnixMicro(maxCursorMicros).UTC()} {
		if _, err := decodeCursor(encodeCursor(position{CreatedAt: edge, ID: grace})); err != nil {
			t.Errorf("cursor at %v rejected: %v", edge, err)
		}
	}
	p := position{CreatedAt: time.Date(2026, 12, 12, 9, 0, 0, 123456000, time.UTC), ID: grace}
	c := encodeCursor(p)
	if strings.ContainsAny(c, "+/=") {
		t.Errorf("cursor %q is not URL-safe", c)
	}
	got, err := decodeCursor(c)
	if err != nil || got.ID != p.ID || !got.CreatedAt.Equal(p.CreatedAt) {
		t.Errorf("decode = %+v, %v; want %+v", got, err, p)
	}
}

func encodeRaw(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func TestMarkRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	mine := e.seed(t, ada, contracts.NotifySecurityAlert, start, false)
	theirs := e.seed(t, grace, contracts.NotifySecurityAlert, start, false)
	code := e.seed(t, ada, contracts.NotifyEmailVerification, start, false)
	reset := e.seed(t, ada, contracts.NotifyPasswordReset, start, false)
	svc := e.m.Service()

	e.clock.Advance(time.Minute)
	if err := svc.MarkRead(t.Context(), ada, mine); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(time.Minute)
	if err := svc.MarkRead(t.Context(), ada, mine); err != nil {
		t.Errorf("marking twice = %v, want nil", err)
	}
	p, _ := svc.List(t.Context(), ada, ListInput{})
	if len(p.Entries) != 1 || p.Entries[0].ReadAt == nil || !p.Entries[0].ReadAt.Equal(start.Add(time.Minute)) || p.Unread != 0 {
		t.Errorf("after marking: %+v, want the first read time kept", p)
	}
	for name, id := range map[string]uuid.UUID{"another user's": theirs, "a verification code": code, "a reset code": reset, "unknown": uuid.Must(uuid.NewV7())} {
		if err := svc.MarkRead(t.Context(), ada, id); err != contracts.ErrNotificationNotFound {
			t.Errorf("%s = %v, want ErrNotificationNotFound", name, err)
		}
	}
	if p, _ := svc.List(t.Context(), grace, ListInput{}); p.Unread != 1 {
		t.Errorf("grace's unread = %d, want 1", p.Unread)
	}
}

func TestMarkAllRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	old := e.seed(t, ada, contracts.NotifyWelcome, start, true)
	e.seed(t, ada, contracts.NotifySecurityAlert, start.Add(time.Minute), false)
	e.seed(t, ada, contracts.NotifyTransferFailed, start.Add(2*time.Minute), false)
	e.seed(t, grace, contracts.NotifySecurityAlert, start, false)
	svc := e.m.Service()

	e.clock.Advance(time.Hour)
	if err := svc.MarkAllRead(t.Context(), ada); err != nil {
		t.Fatal(err)
	}
	p, _ := svc.List(t.Context(), ada, ListInput{})
	if p.Unread != 0 || len(p.Entries) != 3 {
		t.Fatalf("after mark all: %+v", p)
	}
	for _, en := range p.Entries {
		want := start.Add(time.Hour)
		if en.ID == old {
			want = start
		}
		if en.ReadAt == nil || !en.ReadAt.Equal(want) {
			t.Errorf("%v read at %v, want %v", en.Type, en.ReadAt, want)
		}
	}
	if p, _ := svc.List(t.Context(), grace, ListInput{}); p.Unread != 1 {
		t.Errorf("grace's unread = %d, want 1", p.Unread)
	}
	if err := svc.MarkAllRead(t.Context(), ada); err != nil {
		t.Errorf("with nothing unread = %v", err)
	}
}

package notify

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
)

// notInInbox are the types that carry one-time codes, so they are
// delivered by email only.
func notInInbox() []string {
	return []string{string(contracts.NotifyEmailVerification), string(contracts.NotifyPasswordReset)}
}

// Entry is one notification as its owner sees it.
type Entry struct {
	ID        uuid.UUID
	Type      contracts.NotificationType
	Title     string
	Body      string
	CreatedAt time.Time
	ReadAt    *time.Time
}

type ListInput struct {
	// Limit is the page size: 0 means 20, at most 100.
	Limit      int
	Cursor     string
	UnreadOnly bool
}

type Page struct {
	Entries []Entry
	// NextCursor is empty on the last page.
	NextCursor string
	Unread     int
}

// maxCursorMicros is 10000-01-01T00:00:00Z in Unix microseconds: past any
// stored time and inside the range PostgreSQL accepts.
const maxCursorMicros = 253402300800000000

// position is where a page ends: entries sort by creation time, then id,
// both descending.
type position struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// List returns the user's notifications newest first.
func (s *Service) List(ctx context.Context, userID uuid.UUID, in ListInput) (Page, error) {
	v := validator.NewValidator()
	limit := in.Limit
	if limit == 0 {
		limit = defaultPageSize
	}
	if limit < 1 || limit > maxPageSize {
		v.AddError("limit", fmt.Sprintf("Limit must be a whole number between 1 and %d", maxPageSize))
	}
	var after *position
	if in.Cursor != "" {
		p, err := decodeCursor(in.Cursor)
		if err != nil {
			v.AddError("cursor", "Cursor is not valid; use next_cursor from the previous page")
		}
		after = p
	}
	if !v.Valid() {
		return Page{}, validator.NewValidatorError(v.Errors)
	}

	entries, err := s.store.listNotifications(ctx, userID, after, in.UnreadOnly, limit+1)
	if err != nil {
		return Page{}, err
	}
	unread, err := s.store.unreadCount(ctx, userID)
	if err != nil {
		return Page{}, err
	}
	page := Page{Entries: entries, Unread: unread}
	if len(entries) > limit {
		page.Entries = entries[:limit]
		last := page.Entries[limit-1]
		page.NextCursor = encodeCursor(position{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	return page, nil
}

// MarkRead marks one of the user's notifications read, keeping the first
// read time. Another user's notification is ErrNotificationNotFound.
func (s *Service) MarkRead(ctx context.Context, userID, id uuid.UUID) error {
	found, err := s.store.markRead(ctx, userID, id, s.clock.Now())
	if err != nil {
		return err
	}
	if !found {
		return contracts.ErrNotificationNotFound
	}
	return nil
}

// MarkAllRead marks every unread notification of the user read.
func (s *Service) MarkAllRead(ctx context.Context, userID uuid.UUID) error {
	return s.store.markAllRead(ctx, userID, s.clock.Now())
}

// encodeCursor writes "<unix microseconds>.<id>" in base64url. Clients treat
// it as opaque.
func encodeCursor(p position) string {
	return base64.RawURLEncoding.EncodeToString(
		[]byte(strconv.FormatInt(p.CreatedAt.UnixMicro(), 10) + "." + p.ID.String()))
}

func decodeCursor(c string) (*position, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return nil, err
	}
	micros, id, ok := strings.Cut(string(raw), ".")
	if !ok {
		return nil, fmt.Errorf("cursor has no separator")
	}
	n, err := strconv.ParseInt(micros, 10, 64)
	if err != nil {
		return nil, err
	}
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, err
	}
	if n < 0 || n > maxCursorMicros {
		return nil, fmt.Errorf("cursor time out of range")
	}
	p := position{CreatedAt: time.UnixMicro(n).UTC(), ID: uid}
	// Only cursors this server wrote are accepted, byte for byte.
	if encodeCursor(p) != c {
		return nil, fmt.Errorf("cursor is not canonical")
	}
	return &p, nil
}

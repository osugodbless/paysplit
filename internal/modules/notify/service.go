package notify

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

const (
	maxEventKeyLen = 200
	maxDataKeys    = 20
	maxDataLen     = 200
)

// optional types can be switched off by the user; every other type is a
// mandatory service or security notice.
var optional = map[contracts.NotificationType]bool{
	contracts.NotifySalaryReceived:      true,
	contracts.NotifyDisbursementReceipt: true,
	contracts.NotifyMonthlySummary:      true,
}

var errMandatory = contracts.NewError(contracts.ErrBusinessRule, "notification_mandatory",
	"this notification is mandatory and can't be turned off")

var _ contracts.Notifier = (*Service)(nil)

type Service struct {
	store *store
	uow   contracts.UnitOfWork
	clock contracts.Clock
	newID contracts.IDGenerator
}

// Notify records n and, unless the user switched an optional type off,
// queues its email.
func (s *Service) Notify(ctx context.Context, n contracts.Notification) error {
	if n.UserID == uuid.Nil || n.EventKey == "" || len(n.EventKey) > maxEventKeyLen ||
		!utf8.ValidString(n.EventKey) || strings.ContainsRune(n.EventKey, 0) {
		return fmt.Errorf("notify: %w: user id and an event key of 1 to %d bytes are required", contracts.ErrInvalidInput, maxEventKeyLen)
	}
	if len(n.Data) > maxDataKeys {
		return fmt.Errorf("notify: %w: at most %d data entries", contracts.ErrInvalidInput, maxDataKeys)
	}
	msg, err := render(n.Type, clean(n.Data))
	if err != nil {
		return fmt.Errorf("notify: %w", err)
	}
	now := s.clock.Now().UTC()

	return s.uow.Do(ctx, func(ctx context.Context) error {
		id, err := s.newID()
		if err != nil {
			return fmt.Errorf("notify: generate id: %w", err)
		}
		inserted, err := s.store.insertNotification(ctx, notificationRow{
			ID: id, UserID: n.UserID, Type: string(n.Type), EventKey: n.EventKey,
			Title: msg.title, Body: msg.body, CreatedAt: now,
		})
		if err != nil || !inserted {
			return err
		}
		if optional[n.Type] {
			enabled, err := s.store.emailEnabled(ctx, n.UserID, n.Type)
			if err != nil || !enabled {
				return err
			}
		}
		outboxID, err := s.newID()
		if err != nil {
			return fmt.Errorf("notify: generate id: %w", err)
		}
		return s.store.insertOutbox(ctx, outboxID, id, now)
	})
}

// SetEmailPreference switches email for an optional type on or off.
func (s *Service) SetEmailPreference(ctx context.Context, userID uuid.UUID, t contracts.NotificationType, enabled bool) error {
	if _, ok := templates[t]; !ok || userID == uuid.Nil {
		return fmt.Errorf("notify: %w: unknown user or notification type %q", contracts.ErrInvalidInput, t)
	}
	if !optional[t] {
		return errMandatory
	}
	return s.store.upsertPreference(ctx, userID, t, enabled, s.clock.Now().UTC())
}

// clean makes caller data safe to store: values may be user-entered (a
// recipient name), and a bad byte must not fail the event being reported.
func clean(data map[string]string) map[string]string {
	out := make(map[string]string, len(data))
	for k, v := range data {
		v = strings.ReplaceAll(strings.ToValidUTF8(v, "�"), "\x00", "�")
		for len(v) > maxDataLen {
			_, size := utf8.DecodeLastRuneInString(v)
			v = v[:len(v)-size]
		}
		out[k] = v
	}
	return out
}

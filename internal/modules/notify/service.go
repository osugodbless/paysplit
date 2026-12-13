package notify

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/validator"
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
	contracts.NotifySplitReminder:       true,
}

type kind struct {
	t    contracts.NotificationType
	desc string
}

// kinds lists every notice a user can receive, in the order settings show
// them, with what each is for.
var kinds = []kind{
	{contracts.NotifyWelcome, "Welcome to PaySplit"},
	{contracts.NotifyVerificationResult, "The result of your identity check"},
	{contracts.NotifySalaryReceived, "Salary arrived in your salary account"},
	{contracts.NotifySplitExecuted, "Your salary was split"},
	{contracts.NotifySplitInsufficientFunds, "A split rule was skipped because too little was left"},
	{contracts.NotifySplitReminder, "The day before your salary, and its split, is expected"},
	{contracts.NotifyDisbursementReceipt, "A receipt for each transfer that reached a beneficiary"},
	{contracts.NotifyTransferRetrying, "A transfer is being sent again"},
	{contracts.NotifyTransferFailed, "A transfer failed and its money came back"},
	{contracts.NotifyMonthlySummary, "A summary of last month's salary and splits"},
	{contracts.NotifySecurityAlert, "Sign-ins and changes to your account's security"},
	{contracts.NotifyEmailVerification, "Codes to verify your email address"},
	{contracts.NotifyPasswordReset, "Codes to reset your password"},
}

var errMandatory = contracts.ErrNotificationMandatory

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

// Preferences lists whether each notice is emailed to the user. Optional
// notices are emailed until switched off; mandatory ones always are.
func (s *Service) Preferences(ctx context.Context, userID uuid.UUID) (contracts.NotificationPreferencesResponse, error) {
	off, err := s.store.emailOff(ctx, userID)
	if err != nil {
		return contracts.NotificationPreferencesResponse{}, err
	}
	out := contracts.NotificationPreferencesResponse{Preferences: make([]contracts.NotificationPreference, len(kinds))}
	for i, k := range kinds {
		out.Preferences[i] = contracts.NotificationPreference{Type: k.t, Description: k.desc, Mandatory: !optional[k.t],
			Email: !off[k.t]}
	}
	return out, nil
}

// SetPreferences applies every update or none. Switching a mandatory notice
// on is accepted and changes nothing; switching one off is refused.
func (s *Service) SetPreferences(ctx context.Context, userID uuid.UUID, in contracts.UpdateNotificationPreferencesRequest) (contracts.NotificationPreferencesResponse, error) {
	v := validator.NewValidator()
	v.Check(len(in.Preferences) > 0, "preferences", "send at least one preference")
	v.Check(len(in.Preferences) <= len(kinds), "preferences", fmt.Sprintf("send at most %d preferences", len(kinds)))
	seen := map[contracts.NotificationType]bool{}
	for i, u := range in.Preferences {
		field := fmt.Sprintf("preferences[%d].type", i)
		v.Check(slices.ContainsFunc(kinds, func(k kind) bool { return k.t == u.Type }), field, "unknown notification type")
		v.Check(!seen[u.Type], field, "each type may appear once")
		seen[u.Type] = true
	}
	if !v.Valid() {
		return contracts.NotificationPreferencesResponse{}, v
	}
	for _, u := range in.Preferences {
		if !optional[u.Type] && !u.Email {
			return contracts.NotificationPreferencesResponse{}, errMandatory
		}
	}
	now := s.clock.Now().UTC()
	err := s.uow.Do(ctx, func(ctx context.Context) error {
		for _, u := range in.Preferences {
			if !optional[u.Type] {
				continue
			}
			if err := s.store.upsertPreference(ctx, userID, u.Type, u.Email, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return contracts.NotificationPreferencesResponse{}, fmt.Errorf("save preferences: %w", err)
	}
	return s.Preferences(ctx, userID)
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

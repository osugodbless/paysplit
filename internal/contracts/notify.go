package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// NotificationType names a notice. Each type has its own template.
type NotificationType string

const (
	NotifyWelcome             NotificationType = "welcome"
	NotifyVerificationResult  NotificationType = "verification_result"
	NotifySalaryReceived      NotificationType = "salary_received"
	NotifyDisbursementReceipt NotificationType = "disbursement_receipt"
	NotifyTransferFailed      NotificationType = "transfer_failed"
	NotifyMonthlySummary      NotificationType = "monthly_summary"
	NotifySecurityAlert       NotificationType = "security_alert"
	NotifyEmailVerification   NotificationType = "email_verification"
	NotifyPasswordReset       NotificationType = "password_reset"
	NotifySplitExecuted       NotificationType = "split_executed"
	// Some rules asked for more than was left of the salary.
	NotifySplitInsufficientFunds NotificationType = "split_insufficient_funds"
	// A payout that never reached the provider is being sent again.
	NotifyTransferRetrying NotificationType = "transfer_retrying"
	// The salary, and so a split, is expected tomorrow.
	NotifySplitReminder NotificationType = "split_reminder"
)

// Notification is one event to tell a user about.
type Notification struct {
	UserID uuid.UUID
	Type   NotificationType
	// EventKey identifies the event within its type, e.g. a transfer id.
	// The same user, type and key is delivered only once.
	EventKey string
	// Data fills the type's template. Amounts are kobo, e.g. "500000".
	Data map[string]string
}

// Notifier records a notification and queues its email. Notify joins the
// unit of work in ctx, so the notice commits with the event it reports. A
// repeated event returns nil without a second notice.
type Notifier interface {
	Notify(ctx context.Context, n Notification) error
}

// NotificationResponse is one entry in the inbox.
type NotificationResponse struct {
	ID        string           `json:"id" example:"0193f0a2-7c1e-7b55-9d2a-3f1c2b4d5e70"`
	Type      NotificationType `json:"type" example:"security_alert" swaggertype:"string" enums:"welcome,verification_result,salary_received,disbursement_receipt,transfer_failed,transfer_retrying,split_executed,split_insufficient_funds,split_reminder,monthly_summary,security_alert"`
	Title     string           `json:"title" example:"New sign-in to your PaySplit account"`
	Body      string           `json:"body" example:"A sign-in token for your PaySplit account was used twice, so we signed that session out."`
	CreatedAt time.Time        `json:"created_at" example:"2026-12-12T09:00:00Z"`
	// ReadAt is null until the notification is marked read.
	ReadAt *time.Time `json:"read_at" example:"2026-12-12T09:05:00Z" extensions:"x-nullable"`
}

// NotificationPage is one page of the inbox, newest first.
type NotificationPage struct {
	Notifications []NotificationResponse `json:"notifications"`
	// NextCursor fetches the next, older page; null on the last page.
	NextCursor *string `json:"next_cursor" example:"MTc5NzA2NjAwMDAwMDAwMC4wMTkzZjBhMi03YzFlLTdiNTUtOWQyYS0zZjFjMmI0ZDVlNzA" extensions:"x-nullable"`
	// UnreadCount covers the whole inbox, not just this page.
	UnreadCount int `json:"unread_count" example:"3"`
}

// NotificationPreference is whether one kind of notice is emailed. Every
// notice also appears in the inbox, whatever its preference.
type NotificationPreference struct {
	Type        NotificationType `json:"type" example:"monthly_summary" swaggertype:"string" enums:"welcome,verification_result,salary_received,split_executed,split_insufficient_funds,split_reminder,disbursement_receipt,transfer_retrying,transfer_failed,monthly_summary,security_alert,email_verification,password_reset"`
	Description string           `json:"description" example:"A summary of last month's salary and splits"`
	// Mandatory notices (security, service and account notices) are always
	// emailed and can't be switched off.
	Mandatory bool `json:"mandatory" example:"false"`
	Email     bool `json:"email" example:"true"`
}

type NotificationPreferencesResponse struct {
	Preferences []NotificationPreference `json:"preferences"`
}

// NotificationPreferenceUpdate switches email for one optional notice.
type NotificationPreferenceUpdate struct {
	Type  NotificationType `json:"type" example:"monthly_summary" swaggertype:"string" enums:"salary_received,disbursement_receipt,split_reminder,monthly_summary"`
	Email bool             `json:"email" example:"false"`
}

// UpdateNotificationPreferencesRequest changes only the notices it names.
type UpdateNotificationPreferencesRequest struct {
	Preferences []NotificationPreferenceUpdate `json:"preferences"`
}

var ErrNotificationMandatory = NewError(ErrBusinessRule, "notification_mandatory",
	"this notification is mandatory and can't be turned off")

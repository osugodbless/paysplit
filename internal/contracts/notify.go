package contracts

import (
	"context"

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

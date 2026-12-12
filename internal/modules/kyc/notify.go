package kyc

import (
	"strconv"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// resultNotices words the notice for each status the user must hear about.
// A status not listed, such as in_progress, sends nothing.
var resultNotices = map[contracts.KYCStatus]struct{ result, message string }{
	contracts.KYCApproved: {"approved",
		"Your identity is verified. You can now get your salary account and run splits."},
	contracts.KYCActionRequired: {"needs your attention",
		"We couldn't verify your identity yet. Open PaySplit to see what to do next."},
	contracts.KYCPendingReview: {"in review",
		"We're reviewing your verification and will let you know when it's done."},
	contracts.KYCRejected: {"unsuccessful",
		"We couldn't verify your identity. Contact support if you think this is a mistake."},
	contracts.KYCReverificationRequired: {"needed again",
		"Verify your identity again to keep using financial features."},
}

// resultNotice is the notice for a move from one status to next, if any.
// The event key holds the status and the time of the change, so one change
// is told once however often it is applied.
func resultNotice(from contracts.KYCStatus, next profile) (contracts.Notification, bool) {
	n, ok := resultNotices[next.Status]
	if !ok || from == next.Status && next.Status != contracts.KYCActionRequired {
		return contracts.Notification{}, false
	}
	message := n.message
	if next.Status == contracts.KYCActionRequired || next.Status == contracts.KYCRejected {
		if next.Reason != "" {
			message = next.Reason
		}
	}
	return contracts.Notification{UserID: next.UserID, Type: contracts.NotifyVerificationResult,
		EventKey: string(next.Status) + ":" + strconv.FormatInt(next.UpdatedAt.UnixMicro(), 10),
		Data:     map[string]string{"result": n.result, "message": message}}, true
}

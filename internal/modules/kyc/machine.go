package kyc

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

type profile struct {
	UserID      uuid.UUID
	Status      contracts.KYCStatus
	Method      *string
	Last4       *string
	IdentityAt  *time.Time
	LivenessAt  *time.Time
	Provider    string
	ProviderRef string
	Reason      string
	ApprovedAt  *time.Time
	// IdentityHash is the keyed hash of the verified BVN or NIN.
	IdentityHash []byte
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type event int

const (
	identityVerified event = iota + 1
	identityFailed
	livenessPassed
	livenessFailed
	sentToReview
	approvedByProvider
	rejectedByProvider
	reverificationDue
)

type resultKey struct{ provider, check, outcome string }

// providerResults maps every provider outcome PaySplit understands to one
// event. An outcome missing here is refused, never guessed.
var providerResults = map[resultKey]event{
	{"dojah", "lookup", "found"}:               identityVerified,
	{"dojah", "lookup", "not_found"}:           identityFailed,
	{"dojah", "lookup", "mismatch"}:            identityFailed,
	{"dojah", "liveness", "passed"}:            livenessPassed,
	{"dojah", "liveness", "failed"}:            livenessFailed,
	{"dojah", "liveness", "review"}:            sentToReview,
	{"dojah", "decision", "approved"}:          approvedByProvider,
	{"dojah", "decision", "denied"}:            rejectedByProvider,
	{"dojah", "decision", "review"}:            sentToReview,
	{"paysplit", "reverification", "required"}: reverificationDue,
}

func mapResult(r contracts.ProviderResult) (event, error) {
	k := resultKey{strings.ToLower(r.Provider), strings.ToLower(r.Check), strings.ToLower(r.Outcome)}
	ev, ok := providerResults[k]
	if !ok {
		return 0, fmt.Errorf("unmapped provider result %s/%s/%s", k.provider, k.check, k.outcome)
	}
	return ev, nil
}

const maxReason = 300

var defaultReasons = map[event]string{
	identityFailed:     "We couldn't verify that number. Check it and try again, or use your other ID.",
	livenessFailed:     "We couldn't confirm your selfie. Try again in good light with your face fully visible.",
	rejectedByProvider: "We couldn't verify your identity. Contact support for help.",
}

func (p profile) active() bool {
	switch p.Status {
	case contracts.KYCInProgress, contracts.KYCActionRequired, contracts.KYCPendingReview:
		return true
	}
	return false
}

// apply returns the profile after ev, or ErrKYCTransitionNotAllowed. A
// repeat of an event already applied changes nothing, so duplicate
// provider callbacks are harmless.
// requireLiveness makes a passed identity check wait for liveness; off,
// it approves.
func apply(p profile, ev event, reason string, now time.Time, requireLiveness bool) (profile, bool, error) {
	if reason == "" {
		reason = defaultReasons[ev]
	}
	if len(reason) > maxReason {
		reason = reason[:maxReason]
	}
	refuse := func() (profile, bool, error) { return p, false, contracts.ErrKYCTransitionNotAllowed }
	switch ev {
	case identityVerified:
		if p.IdentityAt != nil && (p.active() || p.Status == contracts.KYCApproved) {
			return p, false, nil
		}
		if !p.active() {
			return refuse()
		}
		p.IdentityAt, p.Status, p.Reason = &now, contracts.KYCInProgress, ""
		if !requireLiveness {
			p.Status, p.ApprovedAt = contracts.KYCApproved, &now
		}
	case identityFailed:
		if !p.active() || p.IdentityAt != nil {
			return refuse()
		}
		p.Status, p.Reason = contracts.KYCActionRequired, reason
	case livenessPassed:
		if p.Status == contracts.KYCApproved && p.LivenessAt != nil {
			return p, false, nil
		}
		if !p.active() || p.IdentityAt == nil {
			return refuse()
		}
		p.LivenessAt, p.Status, p.Reason, p.ApprovedAt = &now, contracts.KYCApproved, "", &now
	case livenessFailed:
		if !p.active() || p.IdentityAt == nil || p.LivenessAt != nil {
			return refuse()
		}
		p.Status, p.Reason = contracts.KYCActionRequired, reason
	case sentToReview:
		if p.Status == contracts.KYCPendingReview {
			return p, false, nil
		}
		if !p.active() {
			return refuse()
		}
		p.Status, p.Reason = contracts.KYCPendingReview, ""
	case approvedByProvider:
		if p.Status == contracts.KYCApproved {
			return p, false, nil
		}
		if !p.active() || p.IdentityAt == nil {
			return refuse()
		}
		if p.LivenessAt == nil && requireLiveness {
			p.LivenessAt = &now
		}
		p.Status, p.Reason, p.ApprovedAt = contracts.KYCApproved, "", &now
	case rejectedByProvider:
		if p.Status == contracts.KYCRejected {
			return p, false, nil
		}
		if !p.active() {
			return refuse()
		}
		p.Status, p.Reason = contracts.KYCRejected, reason
	case reverificationDue:
		if p.Status == contracts.KYCReverificationRequired {
			return p, false, nil
		}
		if p.Status != contracts.KYCApproved {
			return refuse()
		}
		p.Status, p.IdentityAt, p.LivenessAt, p.ApprovedAt, p.Reason = contracts.KYCReverificationRequired, nil, nil, nil, ""
	default:
		return p, false, fmt.Errorf("unknown kyc event %d", ev)
	}
	p.UpdatedAt = now
	return p, true, nil
}

// begin starts (or restarts) the identity step with a new document.
func begin(p profile, method, last4 string, now time.Time) (profile, error) {
	switch {
	case p.Status == contracts.KYCNotStarted, p.Status == contracts.KYCReverificationRequired:
	case (p.Status == contracts.KYCInProgress || p.Status == contracts.KYCActionRequired) && p.IdentityAt == nil:
	default:
		return p, contracts.ErrKYCTransitionNotAllowed
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.Status, p.Method, p.Last4, p.Reason = contracts.KYCInProgress, &method, &last4, ""
	p.IdentityAt, p.LivenessAt, p.ApprovedAt = nil, nil, nil
	p.UpdatedAt = now
	return p, nil
}

func nextStep(p profile) *contracts.KYCNextStep {
	step := func(code, msg string) *contracts.KYCNextStep { return &contracts.KYCNextStep{Code: code, Message: msg} }
	switch p.Status {
	case contracts.KYCNotStarted:
		return step("start_verification", "Choose BVN or NIN and submit it to verify your identity.")
	case contracts.KYCReverificationRequired:
		return step("start_verification", "Verify your identity again to keep using financial features.")
	case contracts.KYCInProgress:
		if p.IdentityAt == nil {
			return step("verify_identity", "Finish verifying your BVN or NIN.")
		}
		return step("complete_liveness", "Take a selfie to finish verifying your identity.")
	case contracts.KYCActionRequired:
		if p.IdentityAt == nil {
			return step("retry_identity", p.Reason)
		}
		return step("retry_liveness", p.Reason)
	case contracts.KYCPendingReview:
		return step("wait_for_review", "We're reviewing your verification. We'll let you know when it's done.")
	case contracts.KYCRejected:
		return step("contact_support", p.Reason)
	}
	return nil
}

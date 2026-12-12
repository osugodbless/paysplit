package kyc

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var (
	t0  = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	now = t0.Add(time.Hour)
)

func at(status contracts.KYCStatus, identity, liveness bool) profile {
	p := profile{Status: status, UpdatedAt: t0}
	if identity {
		p.IdentityAt = &t0
	}
	if liveness {
		p.LivenessAt = &t0
	}
	if status == contracts.KYCApproved {
		p.ApprovedAt = &t0
	}
	return p
}

const (
	S  = contracts.KYCNotStarted
	IP = contracts.KYCInProgress
	PR = contracts.KYCPendingReview
	AR = contracts.KYCActionRequired
	AP = contracts.KYCApproved
	RJ = contracts.KYCRejected
	RV = contracts.KYCReverificationRequired
)

func TestApply(t *testing.T) {
	t.Parallel()
	const refused, same = contracts.KYCStatus("refused"), contracts.KYCStatus("same")
	tests := []struct {
		name string
		from profile
		ev   event
		want contracts.KYCStatus
	}{
		{"identity verified moves on", at(IP, false, false), identityVerified, IP},
		{"identity verified after action required", at(AR, false, false), identityVerified, IP},
		{"identity verified twice is a no-op", at(IP, true, false), identityVerified, same},
		{"identity verified late after approval is a no-op", at(AP, true, true), identityVerified, same},
		{"identity verified before starting", at(S, false, false), identityVerified, refused},
		{"identity verified after rejection", at(RJ, false, false), identityVerified, refused},
		{"identity failed", at(IP, false, false), identityFailed, AR},
		{"identity failed after it passed", at(IP, true, false), identityFailed, refused},
		{"liveness passed approves", at(IP, true, false), livenessPassed, AP},
		{"liveness passed after a retry", at(AR, true, false), livenessPassed, AP},
		{"liveness passed from review", at(PR, true, false), livenessPassed, AP},
		{"liveness passed before identity", at(IP, false, false), livenessPassed, refused},
		{"liveness passed twice is a no-op", at(AP, true, true), livenessPassed, same},
		{"liveness failed", at(IP, true, false), livenessFailed, AR},
		{"liveness failed before identity", at(IP, false, false), livenessFailed, refused},
		{"liveness failed after approval", at(AP, true, true), livenessFailed, refused},
		{"review", at(IP, true, false), sentToReview, PR},
		{"review twice is a no-op", at(PR, true, false), sentToReview, same},
		{"review after approval", at(AP, true, true), sentToReview, refused},
		{"decision approves after identity", at(PR, true, false), approvedByProvider, AP},
		{"decision cannot approve without identity", at(PR, false, false), approvedByProvider, refused},
		{"decision approve twice is a no-op", at(AP, true, true), approvedByProvider, same},
		{"decision rejects", at(PR, true, false), rejectedByProvider, RJ},
		{"decision rejects twice is a no-op", at(RJ, true, false), rejectedByProvider, same},
		{"decision cannot reject an approved user", at(AP, true, true), rejectedByProvider, refused},
		{"reverification after approval", at(AP, true, true), reverificationDue, RV},
		{"reverification twice is a no-op", at(RV, false, false), reverificationDue, same},
		{"reverification before approval", at(IP, true, false), reverificationDue, refused},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, changed, err := apply(tt.from, tt.ev, "", now, true)
			switch tt.want {
			case refused:
				if !errors.Is(err, contracts.ErrKYCTransitionNotAllowed) || changed {
					t.Fatalf("err = %v, want refused", err)
				}
			case same:
				if err != nil || changed || !got.UpdatedAt.Equal(t0) || got.Status != tt.from.Status {
					t.Fatalf("got %s updated %v, %v; want unchanged", got.Status, got.UpdatedAt, err)
				}
			default:
				if err != nil || !changed || got.Status != tt.want || !got.UpdatedAt.Equal(now) {
					t.Fatalf("got %s, %v; want %s", got.Status, err, tt.want)
				}
			}
		})
	}
}

func TestApprovedMeansEveryCheckPassed(t *testing.T) {
	t.Parallel()
	for _, ev := range []event{livenessPassed, approvedByProvider} {
		got, _, err := apply(at(PR, true, false), ev, "", now, true)
		if err != nil || got.IdentityAt == nil || got.LivenessAt == nil || got.ApprovedAt == nil {
			t.Errorf("event %d: approved without every check: %+v %v", ev, got, err)
		}
	}
	got, _, _ := apply(at(AP, true, true), reverificationDue, "", now, true)
	if got.IdentityAt != nil || got.LivenessAt != nil || got.ApprovedAt != nil {
		t.Errorf("reverification kept old checks: %+v", got)
	}
}

func TestReasons(t *testing.T) {
	t.Parallel()
	got, _, _ := apply(at(IP, false, false), identityFailed, "", now, true)
	if got.Reason != defaultReasons[identityFailed] {
		t.Errorf("default reason = %q", got.Reason)
	}
	got, _, _ = apply(at(IP, false, false), identityFailed, strings.Repeat("x", 500), now, true)
	if len(got.Reason) != maxReason {
		t.Errorf("reason length = %d", len(got.Reason))
	}
	got, _, _ = apply(at(AR, false, false), identityVerified, "", now, true)
	if got.Reason != "" {
		t.Errorf("reason kept after progress: %q", got.Reason)
	}
}

func TestBegin(t *testing.T) {
	t.Parallel()
	tests := []struct {
		from profile
		ok   bool
	}{
		{at(S, false, false), true},
		{at(IP, false, false), true},
		{at(AR, false, false), true},
		{at(RV, false, false), true},
		{at(IP, true, false), false},
		{at(AR, true, false), false},
		{at(PR, true, false), false},
		{at(AP, true, true), false},
		{at(RJ, false, false), false},
	}
	for _, tt := range tests {
		got, err := begin(tt.from, "bvn", "1234", now)
		if tt.ok != (err == nil) {
			t.Errorf("begin from %s (identity %v): %v", tt.from.Status, tt.from.IdentityAt != nil, err)
			continue
		}
		if tt.ok && (got.Status != IP || *got.Last4 != "1234" || got.IdentityAt != nil || got.CreatedAt.IsZero()) {
			t.Errorf("begin from %s: %+v", tt.from.Status, got)
		}
	}
}

func TestProviderMapping(t *testing.T) {
	t.Parallel()
	for k, want := range providerResults {
		got, err := mapResult(contracts.ProviderResult{Provider: strings.ToUpper(k.provider), Check: k.check,
			Outcome: strings.ToUpper(k.outcome)})
		if err != nil || got != want {
			t.Errorf("%v = %d, %v; want %d", k, got, err, want)
		}
	}
	for _, r := range []contracts.ProviderResult{
		{Provider: "dojah", Check: "lookup", Outcome: "maybe"},
		{Provider: "other", Check: "lookup", Outcome: "found"},
		{},
	} {
		if _, err := mapResult(r); err == nil {
			t.Errorf("%+v mapped", r)
		}
	}
}

func TestNextStep(t *testing.T) {
	t.Parallel()
	reason := at(AR, false, false)
	reason.Reason = "check the number"
	tests := []struct {
		p    profile
		code string
	}{
		{at(S, false, false), "start_verification"},
		{at(IP, false, false), "verify_identity"},
		{at(IP, true, false), "complete_liveness"},
		{reason, "retry_identity"},
		{at(AR, true, false), "retry_liveness"},
		{at(PR, true, false), "wait_for_review"},
		{at(RJ, false, false), "contact_support"},
		{at(RV, false, false), "start_verification"},
	}
	for _, tt := range tests {
		got := nextStep(tt.p)
		if got == nil || got.Code != tt.code {
			t.Errorf("%s: %+v, want %s", tt.p.Status, got, tt.code)
		}
	}
	if got := nextStep(reason); got.Message != "check the number" {
		t.Errorf("action required message = %q", got.Message)
	}
	if got := nextStep(at(AP, true, true)); got != nil {
		t.Errorf("approved next step = %+v", got)
	}
}

func TestIdentityApprovesWithoutLiveness(t *testing.T) {
	t.Parallel()
	for _, from := range []profile{at(IP, false, false), at(AR, false, false), at(PR, false, false)} {
		got, changed, err := apply(from, identityVerified, "", now, false)
		if err != nil || !changed || got.Status != AP || got.IdentityAt == nil || got.ApprovedAt == nil || got.LivenessAt != nil {
			t.Errorf("from %s: %+v, %v", from.Status, got, err)
		}
	}
	got, changed, err := apply(at(AP, true, false), identityVerified, "", now, false)
	if err != nil || changed || got.Status != AP {
		t.Errorf("repeat after approval: %s %v %v", got.Status, changed, err)
	}
	got, _, err = apply(at(PR, true, false), approvedByProvider, "", now, false)
	if err != nil || got.Status != AP || got.LivenessAt != nil {
		t.Errorf("decision without liveness recorded one: %+v %v", got, err)
	}
	if _, _, err := apply(at(IP, false, false), livenessPassed, "", now, false); err == nil {
		t.Error("liveness passed before identity")
	}
}

// Package kyc tracks each user's identity verification status and decides
// which financial actions they may take.
package kyc

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	DB      database.Querier
	UoW     contracts.UnitOfWork
	Auditor contracts.Auditor
	// Notifier tells the user each verification result.
	Notifier  contracts.Notifier
	Clock     contracts.Clock
	Verifier  contracts.SessionVerifier
	Responder *httpx.Responder
	// Identity routes identity checks to the provider for a country.
	Identity contracts.IdentityVerifier
	// RequireLiveness makes approval wait for a liveness check after the
	// identity check. Off, a passed identity check approves.
	RequireLiveness bool
	// Profiles gives the names checked against a BVN or NIN.
	Profiles contracts.ProfileSource
	// IdentityHashKey keys the hash of verified identities. Empty turns
	// identity submission off.
	IdentityHashKey []byte
	IDs             contracts.IDGenerator
}

type Module struct {
	service  *Service
	handler  *Handler
	identity contracts.IdentityVerifier
}

func New(d Deps) *Module {
	s := &Service{store: &store{db: d.DB}, uow: d.UoW, auditor: d.Auditor, notifier: d.Notifier, clock: d.Clock, requireLiveness: d.RequireLiveness,
		identity: d.Identity, profiles: d.Profiles, hashKey: d.IdentityHashKey, ids: d.IDs}
	return &Module{service: s, handler: &Handler{service: s, verifier: d.Verifier, res: d.Responder}, identity: d.Identity}
}

// KYC is for the modules that run verification checks.
func (m *Module) KYC() contracts.KYC { return m.service }

// Identity checks a BVN or NIN with the provider for the user's country.
func (m *Module) Identity() contracts.IdentityVerifier { return m.identity }

// Eligibility is for every module with a restricted financial action.
func (m *Module) Eligibility() contracts.Eligibility { return m.service }

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	authed := httpx.RequireCustomer(m.handler.verifier, m.handler.res)
	mux.Handle("GET /v1/kyc/status", authed(http.HandlerFunc(m.handler.handleStatus)))
	mux.Handle("POST /v1/kyc/identity", authed(http.HandlerFunc(m.handler.handleIdentity)))
}

// AddApprovalListener lets a module act on each approval, such as opening
// the salary account. Call it while wiring, before the server starts.
func (m *Module) AddApprovalListener(l contracts.KYCApprovalListener) {
	m.service.listeners = append(m.service.listeners, l)
}

// OnboardingCheck reports the kyc onboarding step, done once approved.
func (m *Module) OnboardingCheck() contracts.OnboardingCheck { return onboarding{m.service} }

type onboarding struct{ s *Service }

func (onboarding) Step() string { return contracts.StepKYC }

func (o onboarding) StepDone(ctx context.Context, userID uuid.UUID) (bool, error) {
	p, err := o.s.store.get(ctx, userID)
	return err == nil && p.Status == contracts.KYCApproved, err
}

// Directory gives admin views verification for many users at once.
func (m *Module) Directory() contracts.KYCDirectory { return m.service }

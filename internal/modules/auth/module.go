// Package auth owns user accounts: signup, email verification, login,
// sessions and contact details.
package auth

import (
	"context"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Deps struct {
	Responder *httpx.Responder
	DB        database.Querier
	UoW       contracts.UnitOfWork
	Hasher    PasswordHasher
	Notifier  contracts.Notifier
	Auditor   contracts.Auditor
	Clock     contracts.Clock
	IDs       contracts.IDGenerator
}

type Module struct {
	httpHandler  *Handler
	adminHandler *AdminHandler
	service      *AuthService
	db           database.Querier
}

func New(d Deps) *Module {
	s := &AuthService{
		store: &store{db: d.DB}, uow: d.UoW, hasher: d.Hasher,
		notifier: d.Notifier, auditor: d.Auditor, clock: d.Clock, newID: d.IDs, newCode: randomCode, newToken: randomToken,
	}
	return &Module{httpHandler: NewHandler(s, s, d.Responder), service: s, db: d.DB,
		adminHandler: &AdminHandler{admin: s, auth: s, verifier: s, res: d.Responder}}
}

// SessionVerifier checks access tokens, for other modules' protected routes.
func (m *Module) SessionVerifier() contracts.SessionVerifier { return m.service }

// Profiles gives other modules the signed-in user's profile.
func (m *Module) Profiles() contracts.ProfileSource { return m.service }

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	m.httpHandler.RegisterAuthRoutes(mux)
	m.adminHandler.RegisterRoutes(mux)
}

// SalaryCalendar finds users whose salary is expected on a given day.
func (m *Module) SalaryCalendar() contracts.SalaryCalendar { return calendar{db: m.db} }

// Admins creates admin accounts, for the admin CLI.
func (m *Module) Admins() contracts.AdminAuthService { return m.service }

// NewDirectory gives other modules users' contact details. It needs only the
// database, so modules that auth depends on can use it too.
func NewDirectory(db database.Querier) contracts.UserDirectory {
	return &directory{store: &store{db: db}}
}

type directory struct{ store contracts.AuthStore }

// ContactEmail returns ErrUserNotFound, an ErrNotFound, for an unknown user.
func (d *directory) ContactEmail(ctx context.Context, userID uuid.UUID) (string, error) {
	user, err := d.store.GetUserByID(ctx, userID)
	if err != nil {
		return "", err
	}
	return user.Email, nil
}

// AddOnboardingCheck reports an onboarding step another module owns.
func (m *Module) AddOnboardingCheck(c contracts.OnboardingCheck) error {
	return m.service.AddOnboardingCheck(c)
}

// AddClosureCheck lets a module block an account from closing while it
// holds money or work for the user.
func (m *Module) AddClosureCheck(c contracts.ClosureCheck) { m.service.AddClosureCheck(c) }

// AddClosureListener lets a module close what it holds for a user, in the
// unit of work that closes the account.
func (m *Module) AddClosureListener(l contracts.ClosureListener) { m.service.AddClosureListener(l) }

// AddReopenListener lets a module reopen what it holds for a user, in the
// unit of work that reopens the account.
func (m *Module) AddReopenListener(l contracts.ReopenListener) { m.service.AddReopenListener(l) }

// Customers finds customers for admin views.
func (m *Module) Customers() contracts.CustomerDirectory { return customers{db: m.db} }

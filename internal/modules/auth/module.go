package auth

import (
	"github.com/osugodbless/paysplit/internal/platform/database"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

type Module struct {
	httpHandler *Handler
}

type Deps struct {
	Responder *httpx.Responder
	DB        database.Querier
}

func New(d Deps) *Module {
	store := NewUserModel(d.DB)

	authService := NewAuthService(store)
	authHandler := NewHandler(authService, d.Responder)

	return &Module{httpHandler: authHandler}
}

func (m *Module) RegisterRoutes(mux httpx.Routes) {
	m.httpHandler.RegisterAuthRoutes(mux)
}

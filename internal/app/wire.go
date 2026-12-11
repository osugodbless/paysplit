package app

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osugodbless/paysplit/internal/modules/auth"
	"github.com/osugodbless/paysplit/internal/platform/httpx"
)

// wireModules builds every module with its dependencies and returns them in
// the order their routes are registered.
func wireModules(pool *pgxpool.Pool, responder *httpx.Responder) []Module {
	// txManager := database.NewTxManager(pool)

	auth := auth.New(auth.Deps{
		Responder: responder,
		DB:        pool,
	})

	return []Module{auth}
}

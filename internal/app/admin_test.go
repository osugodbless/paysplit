package app

import (
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
	"github.com/osugodbless/paysplit/internal/platform/database/dbtest"
	"github.com/osugodbless/paysplit/migrations"
)

func TestCreateAdmin(t *testing.T) {
	t.Parallel()
	pool, dsn := dbtest.NewWithURL(t, migrations.FS)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	in := contracts.CreateAdminInput{Email: "grace@paysplit.test", FirstName: "Grace", LastName: "Hopper", Phone: "08031234567",
		Password: "staple-orbit-lantern"}
	u, err := CreateAdmin(t.Context(), dsn, log, in)
	if err != nil {
		t.Fatal(err)
	}
	var role, phone string
	var verified bool
	if err := pool.QueryRow(t.Context(), `SELECT role, phone, email_verified_at IS NOT NULL FROM auth.users WHERE id = $1`, u.ID).
		Scan(&role, &phone, &verified); err != nil {
		t.Fatal(err)
	}
	if role != "admin" || phone != "+2348031234567" || !verified {
		t.Errorf("stored %s %s %v", role, phone, verified)
	}
	var audited int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit.audit_logs WHERE action = 'auth.admin_created' AND entity_id = $1`, u.ID).
		Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 1 {
		t.Errorf("%d audit records", audited)
	}
	if _, err := CreateAdmin(t.Context(), dsn, log, in); !errors.Is(err, contracts.ErrUserAlreadyExists) {
		t.Errorf("again: %v", err)
	}
}

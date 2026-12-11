package dbtest

import (
	"context"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
)

func TestCheckLocal(t *testing.T) {
	t.Parallel()
	tests := []struct {
		url string
		ok  bool
	}{
		{"postgres://u:p@localhost:5433/postgres", true},
		{"postgresql://u:p@127.0.0.1:5433/postgres", true},
		{"postgres://u:p@127.0.0.2/postgres", true},
		{"postgres://u:p@[::1]:5433/postgres", true},
		{"postgres://u:p@db.example.com:5432/postgres", false},
		{"postgres://u:p@10.0.0.5:5432/postgres", false},
		{"postgres://u:p@localhost.evil.test/postgres", false},
		{"mysql://u:p@localhost/db", false},
		{"postgres://u:p@[::1", false},
	}
	for _, tc := range tests {
		err := checkLocal(tc.url)
		if (err == nil) != tc.ok {
			t.Errorf("checkLocal(%q) = %v, want ok=%v", tc.url, err, tc.ok)
		}
		if err != nil && strings.Contains(err.Error(), ":p@") {
			t.Errorf("error echoes the URL: %v", err)
		}
	}
}

func TestWithDatabase(t *testing.T) {
	t.Parallel()
	got := withDatabase("postgres://u:p@localhost:5433/postgres?sslmode=disable", "paysplit_test_ab")
	if want := "postgres://u:p@localhost:5433/paysplit_test_ab?sslmode=disable"; got != want {
		t.Errorf("withDatabase() = %q, want %q", got, want)
	}
}

func TestNewGivesIsolatedDatabaseAndDropsIt(t *testing.T) {
	if os.Getenv(EnvURL) == "" {
		t.Skipf("set %s to run", EnvURL)
	}
	migrations := fstest.MapFS{
		"000001_t.up.sql":   {Data: []byte(`CREATE TABLE t (id int);`)},
		"000001_t.down.sql": {Data: []byte(`DROP TABLE t;`)},
	}

	var names [2]string
	for i := range names {
		t.Run("database", func(t *testing.T) {
			pool := New(t, migrations)
			if err := pool.QueryRow(t.Context(), `SELECT current_database()`).Scan(&names[i]); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(names[i], NamePrefix) {
				t.Errorf("database %q lacks prefix %q", names[i], NamePrefix)
			}
			// Migrations ran, and the pool has the app's session settings.
			if _, err := pool.Exec(t.Context(), `INSERT INTO t VALUES (1)`); err != nil {
				t.Errorf("migrated table missing: %v", err)
			}
			var tz string
			if err := pool.QueryRow(t.Context(), `SHOW timezone`).Scan(&tz); err != nil || tz != "UTC" {
				t.Errorf("timezone = %q, %v; want UTC (pool not from database.OpenDB?)", tz, err)
			}
		})
	}
	if names[0] == names[1] {
		t.Fatalf("two tests got the same database %q", names[0])
	}

	// Both subtests have ended, so both databases must be gone.
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, os.Getenv(EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	var left int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM pg_database WHERE datname = ANY($1)`, names[:]).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Errorf("%d test databases left behind after cleanup", left)
	}
}

func TestPoolSessionSettings(t *testing.T) {
	if os.Getenv(EnvURL) == "" {
		t.Skipf("set %s to run", EnvURL)
	}
	pool := New(t, nil)
	want := map[string]string{
		"timezone":                            "UTC",
		"application_name":                    "paysplit",
		"statement_timeout":                   "30s",
		"idle_in_transaction_session_timeout": "1min",
	}
	for setting, v := range want {
		var got string
		if err := pool.QueryRow(t.Context(), "SHOW "+setting).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != v {
			t.Errorf("%s = %q, want %q", setting, got, v)
		}
	}
}

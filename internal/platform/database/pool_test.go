package database

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestOpenDBBadDSNReturnsWrappedLowercaseError(t *testing.T) {
	t.Parallel()
	_, err := OpenDB("postgres://user:pw@localhost:notaport/db")
	if err == nil {
		t.Fatal("OpenDB() = nil error, want a parse error")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "parse database config: ") {
		t.Errorf("error = %q, want prefix %q", msg, "parse database config: ")
	}
	if strings.HasSuffix(msg, "\n") || strings.HasSuffix(msg, ".") {
		t.Errorf("error ends with punctuation or newline: %q", msg)
	}
	// %w, not %s: callers can still inspect the pgx error.
	if _, ok := errors.AsType[*pgconn.ParseConfigError](err); !ok {
		t.Errorf("error does not wrap *pgconn.ParseConfigError: %#v", err)
	}
	if strings.Contains(msg, "pw@") {
		t.Errorf("error leaks the DSN password: %q", msg)
	}
}

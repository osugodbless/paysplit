package contracts_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// The production implementations the contracts promise must keep compiling
// against them.
var _ contracts.IDGenerator = uuid.NewV7

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

var _ contracts.Clock = wallClock{}

func TestUUIDv7SatisfiesIDGenerator(t *testing.T) {
	t.Parallel()
	var gen contracts.IDGenerator = uuid.NewV7
	a, err := gen()
	if err != nil {
		t.Fatalf("gen: %v", err)
	}
	b, err := gen()
	if err != nil {
		t.Fatalf("gen: %v", err)
	}
	if a.Version() != 7 {
		t.Errorf("version = %d, want 7", a.Version())
	}
	if a == b {
		t.Error("two calls returned the same id")
	}
}

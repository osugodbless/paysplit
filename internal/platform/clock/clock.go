// Package clock provides the production contracts.Clock.
package clock

import (
	"time"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.Clock = System{}

// System is the wall clock. It always returns UTC, so stored and compared
// times never depend on the server's local time zone.
type System struct{}

// Now returns the current time in UTC.
func (System) Now() time.Time { return time.Now().UTC() }

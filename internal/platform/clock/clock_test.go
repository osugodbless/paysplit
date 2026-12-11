package clock

import (
	"testing"
	"time"
)

func TestSystemNowIsCurrentUTC(t *testing.T) {
	t.Parallel()
	before := time.Now()
	got := System{}.Now()
	after := time.Now()

	if got.Location() != time.UTC {
		t.Errorf("location = %v, want UTC", got.Location())
	}
	if got.Before(before) || got.After(after) {
		t.Errorf("Now() = %v, want between %v and %v", got, before, after)
	}
}

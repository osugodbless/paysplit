package fakes

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

var _ contracts.TransactionRecorder = (*History)(nil)

// History keeps the transaction history in memory. Like the real one, a
// source is recorded once and its status only moves forward.
type History struct {
	mu      sync.Mutex
	entries []contracts.HistoryEntry
	// Err, if set, fails Record and Progress.
	Err error
}

func (h *History) Record(_ context.Context, e contracts.HistoryEntry) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Err != nil {
		return h.Err
	}
	if h.find(e.Source, e.SourceID) >= 0 {
		return nil
	}
	h.entries = append(h.entries, e)
	return nil
}

func (h *History) Progress(_ context.Context, source contracts.TransactionSource, sourceID uuid.UUID,
	status contracts.TransactionStatus, reference string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Err != nil {
		return h.Err
	}
	i := h.find(source, sourceID)
	if i < 0 {
		return nil
	}
	e := &h.entries[i]
	switch e.Status {
	case contracts.TransactionPending, contracts.TransactionRetrying:
	case contracts.TransactionSuccessful:
		if status != contracts.TransactionReversed {
			return nil
		}
	default:
		return nil
	}
	e.Status = status
	if reference != "" {
		e.Reference = reference
	}
	return nil
}

// Entries returns copies, in the order recorded.
func (h *History) Entries() []contracts.HistoryEntry {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]contracts.HistoryEntry(nil), h.entries...)
}

func (h *History) find(source contracts.TransactionSource, id uuid.UUID) int {
	for i, e := range h.entries {
		if e.Source == source && e.SourceID == id {
			return i
		}
	}
	return -1
}

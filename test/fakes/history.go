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
	// failures is indexed like entries.
	failures map[int]string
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
	if h.failures == nil {
		h.failures = map[int]string{}
	}
	return nil
}

func (h *History) Progress(_ context.Context, u contracts.HistoryUpdate) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.Err != nil {
		return h.Err
	}
	i := h.find(u.Source, u.SourceID)
	if i < 0 {
		return nil
	}
	e := &h.entries[i]
	if u.Status != "" {
		switch e.Status {
		case contracts.TransactionPending, contracts.TransactionRetrying:
		case contracts.TransactionSuccessful:
			if u.Status != contracts.TransactionReversed {
				return nil
			}
		default:
			return nil
		}
		e.Status = u.Status
	}
	if u.Reference != "" {
		e.Reference = u.Reference
	}
	if u.ProviderReference != "" {
		e.ProviderReference = u.ProviderReference
	}
	if u.FailureReason != "" {
		h.failures[i] = u.FailureReason
	}
	if u.JournalID != nil {
		e.Settlement = u.Settlement
	}
	return nil
}

// Failure returns the failure reason recorded for a source.
func (h *History) Failure(source contracts.TransactionSource, id uuid.UUID) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failures[h.find(source, id)]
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

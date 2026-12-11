package fakes

import (
	"sync/atomic"

	"github.com/google/uuid"

	"github.com/osugodbless/paysplit/internal/contracts"
)

// SequentialIDs returns a contracts.IDGenerator that yields
// 00000000-0000-0000-0000-000000000001, then ...0002, and so on, so tests can
// assert exact ids. Each call to SequentialIDs starts its own sequence.
func SequentialIDs() contracts.IDGenerator {
	var n atomic.Uint64
	return func() (uuid.UUID, error) {
		v := n.Add(1)
		var id uuid.UUID
		for i := range 8 {
			id[15-i] = byte(v >> (8 * i))
		}
		return id, nil
	}
}

// FailingIDs returns a contracts.IDGenerator that always fails with err, for
// testing the error path of id generation.
func FailingIDs(err error) contracts.IDGenerator {
	return func() (uuid.UUID, error) {
		return uuid.Nil, err
	}
}

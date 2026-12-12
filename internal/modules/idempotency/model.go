package idempotency

import (
	"time"

	"github.com/google/uuid"
)

type status string

const (
	statusInFlight status = "in_flight"
	statusDone     status = "done"
)

type record struct {
	ID          uuid.UUID
	UserID      uuid.UUID
	Key         string
	RequestHash []byte
	Status      status
	// Set once Status is done.
	ResponseStatus int
	ContentType    string
	ResponseBody   []byte
	CreatedAt      time.Time
	LockedUntil    time.Time
	ExpiresAt      time.Time
}

type response struct {
	Status      int
	ContentType string
	Body        []byte
}

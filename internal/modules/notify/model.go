package notify

import (
	"time"

	"github.com/google/uuid"
)

type notificationRow struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	Type      string
	EventKey  string
	Title     string
	Body      string
	CreatedAt time.Time
}

// claimed is an outbox row taken by a worker, with what it needs to send.
type claimed struct {
	ID       uuid.UUID
	Attempts int
	UserID   uuid.UUID
	Title    string
	Body     string
}

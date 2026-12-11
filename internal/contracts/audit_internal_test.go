package contracts

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAuditEventValidate(t *testing.T) {
	t.Parallel()
	id := uuid.MustParse("0193f0a2-7c1e-7b55-9d2a-3f4e5a6b7c8d")
	ok := AuditEvent{ActorType: ActorUser, ActorID: id, Action: "wallet.created"}
	with := func(f func(*AuditEvent)) AuditEvent { e := ok; f(&e); return e }
	many := map[string]string{}
	for i := range MaxAuditMetadataKeys + 1 {
		many[strings.Repeat("k", i+1)] = "v"
	}
	tests := []struct {
		name  string
		event AuditEvent
		want  error
	}{
		{"valid user event", ok, nil},
		{"valid system event", AuditEvent{ActorType: ActorSystem, Action: "jobs.ran"}, nil},
		{"valid anonymous event", AuditEvent{ActorType: ActorAnonymous, Action: "auth.login_failed"}, nil},
		{"valid with entity and metadata", with(func(e *AuditEvent) {
			e.EntityType, e.EntityID, e.Metadata = "wallet", id, map[string]string{"name": "Rent"}
		}), nil},
		{"unknown actor type", with(func(e *AuditEvent) { e.ActorType = "robot" }), errAuditActorType},
		{"empty actor type", with(func(e *AuditEvent) { e.ActorType = "" }), errAuditActorType},
		{"system with an actor id", with(func(e *AuditEvent) { e.ActorType = ActorSystem }), errAuditActorIDSet},
		{"anonymous with an actor id", with(func(e *AuditEvent) { e.ActorType = ActorAnonymous }), errAuditActorIDSet},
		{"user without an actor id", with(func(e *AuditEvent) { e.ActorID = uuid.Nil }), errAuditActorIDNeeded},
		{"admin without an actor id", with(func(e *AuditEvent) { e.ActorType, e.ActorID = ActorAdmin, uuid.Nil }), errAuditActorIDNeeded},
		{"action without module", with(func(e *AuditEvent) { e.Action = "created" }), errAuditAction},
		{"action upper case", with(func(e *AuditEvent) { e.Action = "Wallet.Created" }), errAuditAction},
		{"action with spaces", with(func(e *AuditEvent) { e.Action = "wallet.created now" }), errAuditAction},
		{"action too long", with(func(e *AuditEvent) { e.Action = "wallet." + strings.Repeat("a", MaxAuditActionLen) }), errAuditAction},
		{"entity type without id", with(func(e *AuditEvent) { e.EntityType = "wallet" }), errAuditEntityPair},
		{"entity id without type", with(func(e *AuditEvent) { e.EntityID = id }), errAuditEntityPair},
		{"entity type bad", with(func(e *AuditEvent) { e.EntityType, e.EntityID = "Wallet!", id }), errAuditEntityType},
		{"entity type too long", with(func(e *AuditEvent) {
			e.EntityType, e.EntityID = strings.Repeat("w", MaxAuditEntityTypeLen+1), id
		}), errAuditEntityType},
		{"too many metadata keys", with(func(e *AuditEvent) { e.Metadata = many }), errAuditMetadataCount},
		{"empty metadata key", with(func(e *AuditEvent) { e.Metadata = map[string]string{"": "v"} }), errAuditMetadataKey},
		{"metadata key not snake case", with(func(e *AuditEvent) { e.Metadata = map[string]string{"walletName": "v"} }), errAuditMetadataKey},
		{"metadata key with NUL", with(func(e *AuditEvent) { e.Metadata = map[string]string{"name\x00": "v"} }), errAuditMetadataKey},
		{"metadata key too long", with(func(e *AuditEvent) {
			e.Metadata = map[string]string{strings.Repeat("k", MaxAuditMetadataKeyLen+1): "v"}
		}), errAuditMetadataKey},
		{"metadata value too long", with(func(e *AuditEvent) {
			e.Metadata = map[string]string{"note": strings.Repeat("x", MaxAuditMetadataValueLen+1)}
		}), errAuditMetadataValue},
	}
	for _, tt := range tests {
		err := tt.event.Validate()
		if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
			t.Errorf("%s: Validate() = %v, want %v", tt.name, err, tt.want)
		}
		if err != nil && !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v is not ErrInvalidInput", tt.name, err)
		}
	}
}

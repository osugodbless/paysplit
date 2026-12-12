package contracts

import (
	"bytes"
	"encoding/json"
)

// Nullable is a PATCH field that tells "absent" (Set false) from an
// explicit null (Set true, Null true) and a value.
type Nullable[T any] struct {
	Set   bool
	Null  bool
	Value T
}

func (n *Nullable[T]) UnmarshalJSON(b []byte) error {
	n.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		n.Null = true
		return nil
	}
	return json.Unmarshal(b, &n.Value)
}

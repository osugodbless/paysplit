package config

import "log/slog"

// redacted is what a Secret prints as, everywhere.
const redacted = "[REDACTED]"

// Secret holds a sensitive string, such as a key or a database URL. It
// prints, logs and encodes as "[REDACTED]", so a config struct can be
// logged or dumped without leaking. Call Reveal only where the raw value is
// handed to the client that needs it.
type Secret string

// Reveal returns the raw value.
func (s Secret) Reveal() string { return string(s) }

// String implements fmt.Stringer (used by %v, %s and %q).
func (Secret) String() string { return redacted }

// GoString implements fmt.GoStringer (used by %#v).
func (Secret) GoString() string { return redacted }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalText implements encoding.TextMarshaler, which encoding/json uses.
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

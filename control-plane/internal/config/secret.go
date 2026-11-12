package config

import "log/slog"

// Secret holds a credential and never reveals it through fmt, slog or JSON (SEC-SEC-03).
type Secret struct{ v string }

// NewSecret wraps a raw value.
func NewSecret(v string) Secret { return Secret{v: v} }

// Reveal returns the raw value; call only at the point of use.
func (s Secret) Reveal() string { return s.v }

func (Secret) String() string               { return "[REDACTED]" }
func (Secret) GoString() string             { return "[REDACTED]" }
func (Secret) LogValue() slog.Value         { return slog.StringValue("[REDACTED]") }
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"[REDACTED]"`), nil }
func (Secret) MarshalText() ([]byte, error) { return []byte("[REDACTED]"), nil }

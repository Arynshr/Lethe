package store

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Cursor is an opaque, strictly parsed (created_at, id) page marker (SEC-API-05).
type Cursor struct {
	Ts time.Time `json:"t"`
	Id uuid.UUID `json:"i"`
}

// ErrBadCursor is returned for any malformed cursor.
var ErrBadCursor = errors.New("invalid cursor")

// T returns the timestamp or nil for the first page (nil-safe for SQL params).
func (c *Cursor) T() any {
	if c == nil {
		return nil
	}
	return c.Ts
}

// ID returns the id or nil for the first page.
func (c *Cursor) ID() any {
	if c == nil {
		return nil
	}
	return c.Id
}

// Encode serialises a cursor.
func (c Cursor) Encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ParseCursor decodes a cursor; empty means first page.
func ParseCursor(s string) (*Cursor, error) {
	if s == "" {
		return nil, nil
	}
	if len(s) > 200 {
		return nil, ErrBadCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	var c Cursor
	d := json.NewDecoder(bytesReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil || c.Id == uuid.Nil || c.Ts.IsZero() {
		return nil, ErrBadCursor
	}
	return &c, nil
}

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/store"
)

const (
	maxJSONDepth = 16
	keyRID       = "rid"
	keyActor     = "actor"
	keyWorker    = "worker"
)

func rid(c *fiber.Ctx) string {
	if v, ok := c.Locals(keyRID).(string); ok {
		return v
	}
	return ""
}

// readBody returns a copy of the body, enforcing cap for both buffered and streamed bodies
// (a lying Content-Length cannot exceed it).
func readBody(c *fiber.Ctx, cap int64) ([]byte, error) {
	if cl := int64(c.Request().Header.ContentLength()); cl > cap {
		return nil, store.ErrTooLarge
	}
	if c.Request().IsBodyStream() {
		b, err := io.ReadAll(io.LimitReader(c.Request().BodyStream(), cap+1))
		if err != nil {
			return nil, errBadRequest
		}
		if int64(len(b)) > cap {
			return nil, store.ErrTooLarge
		}
		return b, nil
	}
	b := c.Body()
	if int64(len(b)) > cap {
		return nil, store.ErrTooLarge
	}
	return append([]byte(nil), b...), nil
}

func jsonDepthOK(b []byte) bool {
	depth, inStr, esc := 0, false, false
	for _, ch := range b {
		switch {
		case inStr:
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
		case ch == '"':
			inStr = true
		case ch == '{' || ch == '[':
			if depth++; depth > maxJSONDepth {
				return false
			}
		case ch == '}' || ch == ']':
			depth--
		}
	}
	return true
}

// decodeStrict enforces Content-Type, size, depth, unknown-field rejection and exactly one JSON
// value (SEC-API-01). It returns the raw body so callers can hash it for idempotency.
func decodeStrict(c *fiber.Ctx, cap int64, dst any) ([]byte, error) {
	mt, params, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType))
	if err != nil || mt != "application/json" {
		return nil, errUnsupportedMedia
	}
	if cs, ok := params["charset"]; ok && !strings.EqualFold(cs, "utf-8") {
		return nil, errUnsupportedMedia
	}
	b, err := readBody(c, cap)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 || !jsonDepthOK(b) {
		return nil, errBadRequest
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return nil, errBadRequest
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errBadRequest // trailing data
	}
	return b, nil
}

func rctx(c *fiber.Ctx, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.UserContext(), d)
}

func pathID(c *fiber.Ctx, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params(name))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, errBadRequest
	}
	return id, nil
}

func pageParams(c *fiber.Ctx) (*store.Cursor, int, error) {
	limit := 50
	if v := c.Query("limit"); v != "" {
		n := 0
		for _, ch := range v {
			if ch < '0' || ch > '9' || n > 1000 {
				return nil, 0, errBadRequest
			}
			n = n*10 + int(ch-'0')
		}
		if n < 1 || n > 200 {
			return nil, 0, errBadRequest
		}
		limit = n
	}
	cur, err := store.ParseCursor(c.Query("cursor"))
	return cur, limit, err
}

// --- middleware ---

func requestID(c *fiber.Ctx) error {
	id := uuid.NewString() // never trust an inbound id
	c.Locals(keyRID, id)
	c.Set("X-Request-Id", id)
	return c.Next()
}

func recoverer(log *slog.Logger) fiber.Handler {
	return func(c *fiber.Ctx) (err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("panic.recovered", "request_id", rid(c), "route", c.Route().Path) // no panic args (SEC-LOG-02)
				err = fiber.ErrInternalServerError
			}
		}()
		return c.Next()
	}
}

func securityHeaders(c *fiber.Ctx) error {
	c.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Referrer-Policy", "no-referrer")
	c.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	c.Set("X-Frame-Options", "DENY")
	if c.Secure() {
		c.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
	}
	if strings.HasPrefix(c.Path(), "/v1/") || c.Path() == "/v1" {
		c.Set("Cache-Control", "no-store")
	}
	return c.Next()
}

func accessLog(log *slog.Logger, now func() time.Time) fiber.Handler {
	return func(c *fiber.Ctx) error {
		start := now()
		err := c.Next()
		attrs := []any{"request_id", rid(c), "method", c.Method(), "route", c.Route().Path, "status", c.Response().StatusCode(),
			"duration_ms", now().Sub(start).Milliseconds()}
		if a, ok := c.Locals(keyActor).(registry.Actor); ok {
			attrs = append(attrs, "user_id", a.ID)
		} else if w, ok := c.Locals(keyWorker).(store.Worker); ok {
			attrs = append(attrs, "worker_id", w.ID)
		}
		log.Info("http.request", attrs...)
		return err
	}
}

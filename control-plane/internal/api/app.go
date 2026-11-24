package api

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"lethe/contracts"
	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/auth"
	"lethe/control-plane/internal/config"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/repair"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/workerapi"
)

var (
	errTooLarge  = store.ErrTooLarge
	errThrottled = auth.ErrThrottled
)

// Deps are the injected collaborators.
type Deps struct {
	Cfg       config.Config
	DB        *store.DB
	Auth      *auth.Service
	Reg       *registry.Service
	Worker    *workerapi.Service
	Repair    *repair.Service
	Agg       *audit.Aggregator
	Log       *slog.Logger
	Contracts contracts.Enums
	Now       func() time.Time
	UI        fs.FS // optional embedded SPA (frontend/dist); nil disables UI serving
}

type app struct {
	Deps
	fib    *fiber.App
	routes []Route
}

// New builds the Fiber app with the hardening profile of lethe_implementation.md §6.1. Boot fails
// if any route lacks annotations or the router holds an unregistered route.
func New(d Deps) (*fiber.App, []Route, error) {
	a := &app{Deps: d}
	cfg := fiber.Config{
		AppName: "", ServerHeader: "", DisableStartupMessage: true, Immutable: true,
		StrictRouting: true, CaseSensitive: true,
		BodyLimit: int(d.Cfg.MaxUploadBytes) + 4096, StreamRequestBody: true, ReadBufferSize: 8192,
		ReadTimeout: 120 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second,
		Concurrency: 4096, ErrorHandler: errorHandler(d.Contracts, d.Log),
	}
	if len(d.Cfg.TrustedProxies) > 0 {
		cfg.EnableTrustedProxyCheck, cfg.TrustedProxies, cfg.ProxyHeader = true, d.Cfg.TrustedProxies, fiber.HeaderXForwardedFor
	}
	a.fib = fiber.New(cfg)
	// Order: request-id → recover → headers → access log → (limit → authn → role → cap → handler per route).
	a.fib.Use(requestID, recoverer(d.Log), securityHeaders, accessLog(d.Log, d.Now))
	if err := a.mount(a.routeTable()); err != nil {
		return nil, nil, err
	}
	a.fib.Use(a.notFound) // unknown paths → JSON 404; known paths with another method → 405
	return a.fib, a.routes, nil
}

// Verify re-checks that no route bypassed the registry (called at boot and in tests).
func Verify(f *fiber.App, routes []Route) error {
	return (&app{fib: f, routes: routes}).verify()
}

func bearer(c *fiber.Ctx) (string, bool) {
	h := c.Get(fiber.HeaderAuthorization)
	if len(h) < 8 || len(h) > 4200 || !strings.EqualFold(h[:7], "bearer ") {
		return "", false
	}
	return h[7:], true
}

func (a *app) userAuth(c *fiber.Ctx) error {
	tok, ok := bearer(c)
	if !ok {
		return auth.ErrInvalidToken
	}
	ctx, cancel := rctx(c, 10*time.Second)
	defer cancel()
	id, err := a.Auth.Authenticate(ctx, tok)
	if err != nil {
		return err
	}
	c.Locals(keyActor, registry.Actor{ID: id.UserID, Role: id.Role})
	return c.Next()
}

func (a *app) workerAuth(c *fiber.Ctx) error {
	tok, ok := bearer(c)
	if !ok {
		return auth.ErrInvalidToken
	}
	ctx, cancel := rctx(c, 10*time.Second)
	defer cancel()
	w, err := a.Auth.AuthenticateWorker(ctx, tok)
	switch {
	case err == nil:
		c.Locals(keyWorker, w)
		return c.Next()
	case errors.Is(err, auth.ErrRevokedToken):
		a.securityEvent(ctx, audit.RevokedTokenUse, "worker:"+w.ID.String(), c)
		a.Log.Warn("worker.auth_rejected", "request_id", rid(c), "worker_id", w.ID, "code", "revoked")
		return auth.ErrInvalidToken
	case errors.Is(err, auth.ErrInvalidToken):
		a.Log.Warn("worker.auth_rejected", "request_id", rid(c), "code", "invalid")
		return err
	}
	return err
}

func (a *app) roleGuard(min string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		ac, _ := c.Locals(keyActor).(registry.Actor)
		if roleRank(ac.Role) < roleRank(min) {
			return registry.ErrForbidden
		}
		return c.Next()
	}
}

func principalKey(c *fiber.Ctx) string {
	if w, ok := c.Locals(keyWorker).(store.Worker); ok {
		return w.ID.String()
	}
	if u, ok := c.Locals(keyActor).(registry.Actor); ok {
		return u.ID.String()
	}
	return c.IP()
}

// securityEvent writes an aggregated audit row (one per source per window, SEC-LOG-09).
func (a *app) securityEvent(ctx context.Context, action, source string, c *fiber.Ctx) {
	ok, n := a.Agg.Admit(action, source)
	if !ok {
		return
	}
	_ = a.DB.Tx(ctx, func(q store.Q) error {
		return audit.Write(ctx, q, audit.Entry{Action: action, ResourceType: "security", Meta: map[string]any{"count": n, "window_s": a.Agg.WindowSeconds()}})
	})
}

func (a *app) rateLimited(c *fiber.Ctx, r Route) {
	ok, n := a.Agg.Admit(audit.RateLimitTrip, r.key()+"|"+c.IP())
	if !ok {
		return
	}
	ctx, cancel := rctx(c, 5*time.Second)
	defer cancel()
	_ = a.DB.Tx(ctx, func(q store.Q) error {
		return audit.Write(ctx, q, audit.Entry{Action: audit.RateLimitTrip, ResourceType: "security",
			Meta: map[string]any{"route": r.Path, "count": n, "window_s": a.Agg.WindowSeconds()}})
	})
}

// notFound answers 405 (with Allow) when the path exists under other methods, else 404 (SEC-API-13).
func (a *app) notFound(c *fiber.Ctx) error {
	if (c.Method() == fiber.MethodGet || c.Method() == fiber.MethodHead) && !isAPIPath(c.Path()) {
		if handled, err := a.serveUI(c); handled || err != nil {
			return err
		}
	}
	var allow []string
	for _, r := range a.routes {
		if pathMatches(r.Path, c.Path()) {
			allow = append(allow, r.Method)
		}
	}
	if len(allow) > 0 {
		c.Set(fiber.HeaderAllow, strings.Join(allow, ", "))
		return fiber.ErrMethodNotAllowed
	}
	return fiber.ErrNotFound
}

func pathMatches(pattern, path string) bool {
	ps, xs := strings.Split(strings.Trim(pattern, "/"), "/"), strings.Split(strings.Trim(path, "/"), "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if strings.HasPrefix(ps[i], ":") {
			if xs[i] == "" {
				return false
			}
			continue
		}
		if ps[i] != xs[i] {
			return false
		}
	}
	return true
}

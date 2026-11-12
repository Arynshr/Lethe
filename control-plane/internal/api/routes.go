package api

import (
	"fmt"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"
)

// Chain selects the authentication middleware chain; user JWTs and worker tokens never cross (SEC-AUTH-07).
type Chain int

// Chains.
const (
	ChainPublic Chain = iota + 1
	ChainUser
	ChainWorker
)

// Limit is a per-route rate limit (SEC-API-11).
type Limit struct {
	Max         int
	Window      time.Duration
	ByPrincipal bool // key by authenticated principal instead of source address
}

// Route is the only way to register an endpoint: chain, role and body cap are mandatory (SEC-AUTHZ-01).
type Route struct {
	Method, Path string
	Chain        Chain
	Role         string // ChainUser only: viewer|operator|admin
	BodyCap      int64  // required for bodies (POST/PUT/PATCH)
	Limit        *Limit
	Handler      fiber.Handler
}

var publicAllowlist = map[string]bool{"POST /v1/auth/login": true, "GET /healthz": true, "GET /readyz": true}

func (r Route) key() string { return r.Method + " " + r.Path }

// Validate rejects any route missing its annotations; boot fails on error (SEC-AUTH-08).
func Validate(routes []Route) error {
	seen := map[string]bool{}
	for _, r := range routes {
		k := r.key()
		if seen[k] {
			return fmt.Errorf("duplicate route %s", k)
		}
		seen[k] = true
		if r.Handler == nil || r.Chain == 0 {
			return fmt.Errorf("route %s lacks handler or auth chain", k)
		}
		switch r.Chain {
		case ChainPublic:
			if !publicAllowlist[k] {
				return fmt.Errorf("route %s is not on the unauthenticated allowlist", k)
			}
		case ChainUser:
			if roleRank(r.Role) == 0 {
				return fmt.Errorf("route %s lacks a valid role", k)
			}
		case ChainWorker:
			if r.Role != "" {
				return fmt.Errorf("worker route %s must not carry a user role", k)
			}
		}
		if (r.Method == fiber.MethodPost || r.Method == fiber.MethodPut || r.Method == fiber.MethodPatch) && r.BodyCap <= 0 {
			return fmt.Errorf("route %s lacks a body cap", k)
		}
	}
	return nil
}

func roleRank(r string) int { return map[string]int{"viewer": 1, "operator": 2, "admin": 3}[r] }

// mount registers validated routes with the fixed middleware order:
// limit(ip) → authn → role → limit(principal) → body cap → handler.
func (a *app) mount(routes []Route) error {
	if err := Validate(routes); err != nil {
		return err
	}
	for _, r := range routes {
		var hs []fiber.Handler
		if r.Limit != nil && !r.Limit.ByPrincipal {
			hs = append(hs, a.limiter(r))
		}
		switch r.Chain {
		case ChainUser:
			hs = append(hs, a.userAuth, a.roleGuard(r.Role))
		case ChainWorker:
			hs = append(hs, a.workerAuth)
		}
		if r.Limit != nil && r.Limit.ByPrincipal {
			hs = append(hs, a.limiter(r))
		}
		if r.BodyCap > 0 {
			hs = append(hs, capMiddleware(r.BodyCap))
		}
		hs = append(hs, r.Handler)
		a.fib.Add(r.Method, r.Path, hs...)
	}
	a.routes = routes
	return nil
}

// verify fails if the Fiber router holds any route that did not come through the registry.
func (a *app) verify() error {
	want := map[string]bool{}
	for _, r := range a.routes {
		want[r.key()] = true
	}
	for _, fr := range a.fib.GetRoutes(true) {
		if fr.Method == fiber.MethodHead {
			continue // Fiber derives HEAD from GET
		}
		if !want[fr.Method+" "+fr.Path] {
			return fmt.Errorf("unregistered route %s %s", fr.Method, fr.Path)
		}
	}
	return nil
}

// RoleTable exposes the central route→role table for completeness tests.
func RoleTable(routes []Route) map[string]string {
	t := map[string]string{}
	for _, r := range routes {
		t[r.key()] = fmt.Sprintf("%d:%s", r.Chain, r.Role)
	}
	return t
}

func capMiddleware(cap int64) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if int64(c.Request().Header.ContentLength()) > cap {
			return errTooLarge
		}
		return c.Next()
	}
}

func (a *app) limiter(r Route) fiber.Handler {
	l := r.Limit
	return limiter.New(limiter.Config{
		Max: l.Max, Expiration: l.Window,
		KeyGenerator: func(c *fiber.Ctx) string {
			if l.ByPrincipal {
				return r.key() + principalKey(c)
			}
			return r.key() + c.IP()
		},
		LimitReached: func(c *fiber.Ctx) error {
			a.rateLimited(c, r)
			return errThrottled
		},
	})
}

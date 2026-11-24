package api

import (
	"io/fs"
	"path"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// CSPs: the API keeps the locked-down policy; UI documents allow same-origin script/style/connect only, no inline,
// no eval, no third parties (SEC-UI-03). Vite output must therefore contain no inline script or style.
const (
	apiCSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'"
	uiCSP  = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; " +
		"connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	cacheImmutable  = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache"
)

// isAPIPath reports paths that must never be answered with the SPA (SEC-UI-05).
func isAPIPath(p string) bool {
	return p == "/v1" || strings.HasPrefix(p, "/v1/") || p == "/healthz" || p == "/readyz" || p == "/metrics"
}

// serveUI serves an embedded asset or the SPA shell for a non-API GET/HEAD. It returns handled=false when no UI is
// embedded (no index.html) so the caller falls through to the JSON 404. User input is never path-joined: the name is
// validated with fs.ValidPath and only read from the embedded FS; directories are never listed.
func (a *app) serveUI(c *fiber.Ctx) (handled bool, err error) {
	if a.UI == nil {
		return false, nil
	}
	if _, err := fs.Stat(a.UI, "index.html"); err != nil {
		return false, nil // UI not built into this binary
	}
	raw := c.Path()
	if strings.ContainsAny(raw, "\\\x00") || strings.Contains(raw, "%") {
		return false, nil
	}
	name := strings.TrimPrefix(path.Clean("/"+raw), "/")
	if name == "" {
		name = "index.html"
	}
	if !fs.ValidPath(name) {
		return false, nil
	}
	if st, err := fs.Stat(a.UI, name); err != nil || st.IsDir() {
		if path.Ext(name) != "" { // a missing asset is a 404, never HTML served as script/style
			return false, nil
		}
		name = "index.html" // client-side route
	}
	b, err := fs.ReadFile(a.UI, name)
	if err != nil {
		return false, nil
	}
	cache := cacheRevalidate
	if strings.HasPrefix(name, "assets/") {
		cache = cacheImmutable // hashed Vite output (SEC-UI-06)
	}
	c.Set(fiber.HeaderCacheControl, cache)
	c.Type(strings.TrimPrefix(path.Ext(name), "."))
	return true, c.Send(b)
}

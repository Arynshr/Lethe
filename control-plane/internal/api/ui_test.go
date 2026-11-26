package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gofiber/fiber/v2"
)

func uiTestApp(ui fstest.MapFS) *fiber.App {
	a := &app{Deps: Deps{UI: ui}}
	f := fiber.New(fiber.Config{Immutable: true, StrictRouting: true, DisableStartupMessage: true})
	f.Use(securityHeaders)
	f.Get("/v1/ping", func(c *fiber.Ctx) error { return c.SendString("ok") })
	f.Use(a.notFound)
	return f
}

func get(t *testing.T, f *fiber.App, method, target string) (*http.Response, string) {
	t.Helper()
	resp, err := f.Test(httptest.NewRequest(method, target, nil), 2000)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func built() fstest.MapFS {
	return fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html><title>lethe</title>")},
		"assets/app-abc.js": {Data: []byte("console.log(1)")},
		"secret/.keep":      {Data: []byte("x")},
	}
}

func TestUI_ServesShellAndHashedAssetsWithCacheAndCSP(t *testing.T) {
	f := uiTestApp(built())
	r, body := get(t, f, "GET", "/")
	if r.StatusCode != 200 || !strings.Contains(body, "<title>lethe</title>") || r.Header.Get("Cache-Control") != cacheRevalidate {
		t.Fatalf("shell: %d %q %q", r.StatusCode, body, r.Header.Get("Cache-Control"))
	}
	if csp := r.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-") {
		t.Fatalf("ui csp: %q", csp)
	}
	r, _ = get(t, f, "GET", "/assets/app-abc.js")
	if r.StatusCode != 200 || r.Header.Get("Cache-Control") != cacheImmutable {
		t.Fatalf("asset: %d %q", r.StatusCode, r.Header.Get("Cache-Control"))
	}
}

func TestUI_ClientRouteFallsBackToShell_MissingAssetAndDirsDoNot(t *testing.T) {
	f := uiTestApp(built())
	if r, body := get(t, f, "GET", "/strategies"); r.StatusCode != 200 || !strings.Contains(body, "<title>lethe</title>") {
		t.Fatalf("client route: %d", r.StatusCode)
	}
	if r, _ := get(t, f, "GET", "/assets/missing.js"); r.StatusCode != 404 {
		t.Fatalf("missing asset must 404, got %d", r.StatusCode)
	}
	if r, body := get(t, f, "GET", "/secret"); r.StatusCode != 200 || strings.Contains(body, ".keep") {
		t.Fatalf("directory must not list: %d %q", r.StatusCode, body)
	}
}

func TestUI_NeverAnswersAPIPathsAndRejectsTraversal(t *testing.T) {
	f := uiTestApp(built())
	for _, p := range []string{"/v1/unknown", "/v1", "/metrics"} {
		r, body := get(t, f, "GET", p)
		if r.StatusCode != 404 || strings.Contains(body, "<title>") {
			t.Errorf("%s: SPA must not answer API paths: %d", p, r.StatusCode)
		}
		if csp := r.Header.Get("Content-Security-Policy"); csp != apiCSP {
			t.Errorf("%s: api csp: %q", p, csp)
		}
	}
	for _, p := range []string{"/..%2f..%2fetc/passwd", "/%2e%2e/x", "/a%00b", "/a%5cb"} {
		if r, body := get(t, f, "GET", p); strings.Contains(body, "<title>") || r.StatusCode == 500 {
			t.Errorf("%s: must not serve shell for encoded paths (%d)", p, r.StatusCode)
		}
	}
	if r, _ := get(t, f, "POST", "/"); r.StatusCode == 200 {
		t.Fatal("non-GET must not be served the UI")
	}
}

func TestUI_NotBuiltFallsThroughTo404(t *testing.T) {
	f := uiTestApp(fstest.MapFS{".gitkeep": {}})
	if r, _ := get(t, f, "GET", "/"); r.StatusCode != 404 {
		t.Fatalf("no index.html must 404, got %d", r.StatusCode)
	}
}

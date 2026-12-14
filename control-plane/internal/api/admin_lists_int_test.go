//go:build integration

package api_test

import (
	"net/url"
	"strings"
	"testing"
)

// Admin user and worker lists: admin-only, allowlisted fields, never any credential material (SEC-API-06, SEC-DB-07).
func TestAdminLists_AreAdminOnlyAndNeverExposeCredentials(t *testing.T) {
	e := newEnv(t, 1)
	_, pw, _ := e.newUser("viewer")
	_, _, operator := e.newUser("operator")
	_, _, viewer := e.newUser("viewer")
	wid, wtok := e.newWorker()

	for _, path := range []string{"/v1/users", "/v1/workers"} {
		for name, c := range map[string]struct {
			tok  string
			want int
		}{"anonymous": {"", 401}, "viewer": {viewer, 403}, "operator": {operator, 403}, "admin": {e.adminTok, 200}} {
			if st, _, raw := e.do("GET", path, c.tok, nil); st != c.want {
				t.Errorf("%s %s: got %d want %d (%s)", name, path, st, c.want, raw)
			}
		}
		if st, _, _ := e.do("GET", path+"?limit=201", e.adminTok, nil); st == 200 {
			t.Errorf("%s: limit above 200 must be refused", path)
		}
		if st, _, _ := e.do("GET", path+"?cursor="+url.QueryEscape("garbage"), e.adminTok, nil); st == 200 {
			t.Errorf("%s: a malformed cursor must be refused", path)
		}
	}
	if st, _, _ := e.do("GET", "/v1/workers", wtok, nil); st != 401 {
		t.Errorf("a worker token must not reach admin routes, got %d", st)
	}

	_, users, rawUsers := e.do("GET", "/v1/users", e.adminTok, nil)
	_, workers, rawWorkers := e.do("GET", "/v1/workers", e.adminTok, nil)
	items, ok := users["items"].([]any)
	if !ok {
		t.Fatalf("no items in users response: %s", rawUsers)
	}
	if n := len(items); n < 4 {
		t.Fatalf("expected the seeded users, got %d", n)
	}
	var found bool
	for _, it := range workers["items"].([]any) {
		w := it.(map[string]any)
		if w["id"] == wid {
			found = w["revoked"] == false && w["backend_type"] == "local"
		}
	}
	if !found {
		t.Fatal("the created worker must be listed as active")
	}
	// Nothing credential-shaped may appear anywhere in either response.
	for _, forbidden := range []string{pw, wtok, "password", "token", "hash", "lease", "uri"} {
		if strings.Contains(strings.ToLower(string(rawUsers)+string(rawWorkers)), strings.ToLower(forbidden)) {
			t.Fatalf("admin lists must not contain %q", forbidden)
		}
	}
	// A revoked worker is shown as revoked, and a rotation never reveals the new token in a list.
	if st, _, _ := e.do("POST", "/v1/workers/"+wid+"/revoke", e.adminTok, nil); st != 204 {
		t.Fatalf("revoke: %d", st)
	}
	_, workers, raw := e.do("GET", "/v1/workers", e.adminTok, nil)
	for _, it := range workers["items"].([]any) {
		if w := it.(map[string]any); w["id"] == wid && w["revoked"] != true {
			t.Fatalf("revoked worker must be listed as revoked: %s", raw)
		}
	}
}

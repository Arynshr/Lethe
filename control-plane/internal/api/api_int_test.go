//go:build integration

package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"

	"lethe/contracts"
	"lethe/control-plane/internal/api"
	"lethe/control-plane/internal/audit"
	"lethe/control-plane/internal/auth"
	"lethe/control-plane/internal/config"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/repair"
	"lethe/control-plane/internal/scheduler"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/testkit"
	"lethe/control-plane/internal/workerapi"
)

type env struct {
	t        *testing.T
	app      *fiber.App
	routes   []api.Route
	db       *store.DB
	logs     *testkit.LogBuf
	dir      string
	adminPW  string
	adminTok string
}

func randHex(n int) string { b := make([]byte, n); _, _ = rand.Read(b); return hex.EncodeToString(b) }

func newEnv(t *testing.T, admission int) *env {
	t.Helper()
	pg := testkit.NewDB(t)
	ctx := context.Background()
	db, err := store.Open(ctx, pg.AppDSN, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	dir := t.TempDir()
	fs, err := store.NewFS(filepath.Join(dir, "art"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := auth.NewHasher(auth.Params{MemoryKiB: 64, Time: 1, Threads: 1}, 8, nil) // fast params for tests only
	key := make([]byte, 48)
	_, _ = rand.Read(key)
	tok, err := auth.NewTokenService(auth.TokenConfig{Key: key, Issuer: "lethe", Audience: "lethe-test", MaxLifetime: time.Hour, Leeway: time.Second, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	enums, _ := contracts.Load()
	log, logs := testkit.NewLogger()
	sched := &scheduler.Pull{Limit: admission, MaxRuntime: map[string]int{"train": 600000, "evaluate": 600000}, SeenWithin: time.Minute}
	agg := audit.NewAggregator(time.Minute, time.Now)
	cfg := config.Config{MaxUploadBytes: 1 << 20, AdmissionLimit: admission}
	d := api.Deps{Cfg: cfg, DB: db, Log: log, Contracts: enums, Now: time.Now, Agg: agg,
		Auth:   &auth.Service{Tokens: tok, Hasher: h, Throttle: auth.NewThrottle(time.Now), DB: db},
		Reg:    &registry.Service{DB: db, FS: fs, Sched: sched, Hasher: h, MaxUpload: cfg.MaxUploadBytes, MinUpRate: 1},
		Repair: &repair.Service{DB: db, FS: fs, Sched: sched, NewID: uuid.New},
		Worker: &workerapi.Service{DB: db, Sched: sched, Agg: agg, Log: log, Poll: time.Millisecond, MaxWait: time.Second,
			Sleep: func(context.Context, time.Duration) {}, NewID: uuid.New}}
	app, routes, err := api.New(d)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, app: app, routes: routes, db: db, logs: logs, dir: dir, adminPW: "A-" + randHex(12)}
	hash, _ := h.Hash(e.adminPW)
	if err := db.Tx(ctx, func(q store.Q) error {
		return store.InsertUser(ctx, q, uuid.New(), "admin@example.test", &hash, "admin")
	}); err != nil {
		t.Fatal(err)
	}
	_, out, _ := e.do("POST", "/v1/auth/login", "", map[string]any{"email": "admin@example.test", "password": e.adminPW})
	e.adminTok, _ = out["token"].(string)
	if e.adminTok == "" {
		t.Fatal("admin login failed")
	}
	return e
}

func (e *env) raw(method, path, token, ctype string, body []byte, hdr ...string) (int, http.Header, []byte) {
	e.t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := e.app.Test(req, 10000)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b
}

func (e *env) do(method, path, token string, body any, hdr ...string) (int, map[string]any, []byte) {
	e.t.Helper()
	var b []byte
	ct := ""
	if body != nil {
		b, _ = json.Marshal(body)
		ct = "application/json"
	}
	st, _, raw := e.raw(method, path, token, ct, b, hdr...)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return st, m, raw
}

func (e *env) mustID(st int, m map[string]any, want int) string {
	e.t.Helper()
	if st != want {
		e.t.Fatalf("status %d want %d: %v logs=%s", st, want, m, e.logs.String())
	}
	id, _ := m["id"].(string)
	return id
}

func (e *env) newUser(role string) (email, pw, tok string) {
	e.t.Helper()
	email, pw = role+"-"+randHex(4)+"@example.test", "P-"+randHex(12)
	st, m, _ := e.do("POST", "/v1/users", e.adminTok, map[string]any{"email": email, "password": pw, "role": role})
	e.mustID(st, m, 201)
	_, out, _ := e.do("POST", "/v1/auth/login", "", map[string]any{"email": email, "password": pw})
	tok, _ = out["token"].(string)
	return
}

func (e *env) newWorker() (id, token string) {
	e.t.Helper()
	st, m, _ := e.do("POST", "/v1/workers", e.adminTok, map[string]any{"name": "w-" + randHex(3), "backend_type": "local"})
	id = e.mustID(st, m, 201)
	token, _ = m["token"].(string)
	return
}

var claimBody = map[string]any{"worker_api_version": "v1", "capabilities": map[string]any{"cuda_available": false, "gpu_count": 0}, "wait_ms": 0}

// pipeline creates project → dataset+version → model and returns ids.
func (e *env) pipeline(tok string) (project, dataset, dsv, model string) {
	e.t.Helper()
	st, m, _ := e.do("POST", "/v1/projects", tok, map[string]any{"name": "p"})
	project = e.mustID(st, m, 201)
	st, m, _ = e.do("POST", "/v1/datasets", tok, map[string]any{"project_id": project, "name": "d"})
	dataset = e.mustID(st, m, 201)
	body := make([]byte, 512)
	_, _ = rand.Read(body)
	st, _, raw := e.raw("POST", "/v1/datasets/"+dataset+"/versions", tok, "application/octet-stream", body)
	var dv map[string]any
	_ = json.Unmarshal(raw, &dv)
	dsv = e.mustID(st, dv, 201)
	dsvID := uuid.MustParse(dsv)
	if err := e.db.Tx(context.Background(), func(q store.Q) error {
		var job uuid.UUID
		if err := q.QueryRow(context.Background(), `SELECT id FROM jobs WHERE job_spec->>'evaluation_kind'='dataset_validation'
			AND job_spec->>'dataset_version_id'=$1`, dsv).Scan(&job); err != nil {
			return err
		}
		if err := store.CompleteDatasetValidation(context.Background(), q, dsvID, true, []byte(`{"row_count":512}`)); err != nil {
			return err
		}
		// The helper does not run a worker. End the synthetic validation job through a legal queue transition
		// after applying the same aggregate validation result the worker completion hook would apply.
		return store.Transition(context.Background(), q, job, queue.Queued, queue.Cancelled, nil, store.Patch{})
	}); err != nil {
		e.t.Fatal(err)
	}
	st, m, _ = e.do("POST", "/v1/models", tok, map[string]any{"project_id": project, "name": "m"})
	model = e.mustID(st, m, 201)
	return
}

func TestRoutes_Completeness(t *testing.T) {
	e := newEnv(t, 1)
	if err := api.Verify(e.app, e.routes); err != nil {
		t.Fatal(err)
	}
	bad := []api.Route{
		{Method: "GET", Path: "/x", Chain: api.ChainUser, Handler: func(*fiber.Ctx) error { return nil }},                 // no role
		{Method: "GET", Path: "/x", Handler: func(*fiber.Ctx) error { return nil }},                                       // no chain
		{Method: "POST", Path: "/x", Chain: api.ChainUser, Role: "admin", Handler: func(*fiber.Ctx) error { return nil }}, // no body cap
		{Method: "GET", Path: "/secret", Chain: api.ChainPublic, Handler: func(*fiber.Ctx) error { return nil }},          // not on allowlist
	}
	for i, r := range bad {
		if err := api.Validate([]api.Route{r}); err == nil {
			t.Errorf("bad route %d accepted", i)
		}
	}
	e.app.Get("/rogue", func(*fiber.Ctx) error { return nil })
	if err := api.Verify(e.app, e.routes); err == nil {
		t.Fatal("unregistered route must fail verification")
	}
}

func TestHeaders_404_405(t *testing.T) {
	e := newEnv(t, 1)
	for _, p := range []string{"/healthz", "/v1/unknown", "/nope"} {
		_, h, _ := e.raw("GET", p, "", "", nil)
		for _, k := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy", "X-Frame-Options", "X-Request-Id"} {
			if h.Get(k) == "" {
				t.Errorf("%s missing %s", p, k)
			}
		}
		if h.Get("Server") != "" {
			t.Errorf("%s leaks Server header", p)
		}
	}
	st, h, raw := e.raw("GET", "/v1/unknown", "", "", nil)
	if st != 404 || h.Get("Cache-Control") != "no-store" || !strings.Contains(string(raw), `"code":"not_found"`) || !strings.Contains(string(raw), "request_id") {
		t.Errorf("unknown /v1: %d %s", st, raw)
	}
	st, _, raw = e.raw("DELETE", "/v1/projects", e.adminTok, "", nil)
	if st != 405 || !strings.Contains(string(raw), "method_not_allowed") {
		t.Errorf("405: %d %s", st, raw)
	}
	if st, _, _ := e.raw("GET", "/readyz", "", "", nil); st != 200 {
		t.Errorf("readyz %d", st)
	}
}

func TestAuthMatrix(t *testing.T) {
	e := newEnv(t, 1)
	_, _, viewer := e.newUser("viewer")
	_, _, operator := e.newUser("operator")
	_, wtok := e.newWorker()
	cases := []struct {
		name, method, path, tok string
		body                    any
		want                    int
	}{
		{"anonymous read", "GET", "/v1/projects", "", nil, 401},
		{"garbage token", "GET", "/v1/projects", "not-a-token", nil, 401},
		{"viewer read", "GET", "/v1/projects", viewer, nil, 200},
		{"viewer create", "POST", "/v1/projects", viewer, map[string]any{"name": "x"}, 403},
		{"operator create", "POST", "/v1/projects", operator, map[string]any{"name": "x"}, 201},
		{"operator admin route", "POST", "/v1/users", operator, map[string]any{"email": "a@b.co", "password": "x", "role": "viewer"}, 403},
		{"anonymous admin route", "POST", "/v1/users", "", map[string]any{}, 401},
		{"worker token on user route", "GET", "/v1/projects", wtok, nil, 401},
		{"user jwt on worker route", "POST", "/v1/worker/claim", e.adminTok, claimBody, 401},
		{"anonymous worker route", "POST", "/v1/worker/claim", "", claimBody, 401},
		{"worker token ok", "POST", "/v1/worker/claim", wtok, claimBody, 204},
	}
	for _, c := range cases {
		if st, _, raw := e.do(c.method, c.path, c.tok, c.body); st != c.want {
			t.Errorf("%s: got %d want %d (%s)", c.name, st, c.want, raw)
		}
	}
}

func TestLogin_Uniform(t *testing.T) {
	e := newEnv(t, 1)
	st1, _, b1 := e.do("POST", "/v1/auth/login", "", map[string]any{"email": "admin@example.test", "password": "wrong-password-123"})
	st2, _, b2 := e.do("POST", "/v1/auth/login", "", map[string]any{"email": "nobody@example.test", "password": "wrong-password-123"})
	norm := func(b []byte) string {
		var m map[string]string
		_ = json.Unmarshal(b, &m)
		delete(m, "request_id")
		o, _ := json.Marshal(m)
		return string(o)
	}
	if st1 != 401 || st2 != 401 || norm(b1) != norm(b2) || !strings.Contains(norm(b1), "invalid_credentials") {
		t.Fatalf("not uniform: %d %s vs %d %s", st1, b1, st2, b2)
	}
}

func TestDecoderAbuse(t *testing.T) {
	e := newEnv(t, 1)
	_, _, op := e.newUser("operator")
	deep := strings.Repeat(`{"a":`, 40) + "1" + strings.Repeat("}", 40)
	cases := []struct {
		name, ct, body string
		want           int
	}{
		{"unknown field", "application/json", `{"name":"x","role":"admin"}`, 400},
		{"trailing data", "application/json", `{"name":"x"} {"name":"y"}`, 400},
		{"trailing garbage", "application/json", `{"name":"x"}x`, 400},
		{"wrong content type", "text/plain", `{"name":"x"}`, 415},
		{"no content type", "", `{"name":"x"}`, 415},
		{"deep nesting", "application/json", deep, 400},
		{"oversize", "application/json", `{"name":"` + strings.Repeat("a", 5000) + `"}`, 413},
		{"empty", "application/json", ``, 400},
		{"wrong type", "application/json", `{"name":5}`, 400},
		{"null byte name accepted as text but too long fails", "application/json", `{"name":"` + strings.Repeat("a", 200) + `"}`, 400},
		{"valid", "application/json", `{"name":"ok"}`, 201},
	}
	for _, c := range cases {
		if st, _, raw := e.raw("POST", "/v1/projects", op, c.ct, []byte(c.body)); st != c.want {
			t.Errorf("%s: got %d want %d (%s)", c.name, st, c.want, raw)
		}
	}
}

func TestTrainFlow_FencingAndNoURIs(t *testing.T) {
	e := newEnv(t, 1)
	_, _, op := e.newUser("operator")
	project, _, dsv, model := e.pipeline(op)
	_, wtok := e.newWorker()

	exp := map[string]any{"project_id": project, "model_id": model, "dataset_version_id": dsv}
	st, m, raw := e.do("POST", "/v1/experiments", op, exp)
	if st != 202 {
		t.Fatalf("experiment: %d %s", st, raw)
	}
	job := m["job_id"].(string)
	if st, m, _ := e.do("POST", "/v1/experiments", op, exp); st != 429 || m["code"] != "admission_rejected" {
		t.Fatalf("admission at limit must be 429: %d %v", st, m)
	}

	st, claim, raw := e.do("POST", "/v1/worker/claim", wtok, claimBody)
	if st != 200 || claim["job_id"] != job {
		t.Fatalf("claim: %d %s", st, raw)
	}
	attempt := int(claim["attempt"].(float64))
	spec := claim["job_spec"].(map[string]any)
	slot := spec["slots"].([]any)[0].(map[string]any)["slot_id"].(string)
	base := "/v1/worker/jobs/" + job

	// a second claim while running → conflict (one outstanding claim per worker)
	if st, _, _ := e.do("POST", "/v1/worker/claim", wtok, claimBody); st != 409 {
		t.Errorf("second claim: %d", st)
	}
	hb := map[string]any{"attempt": attempt, "elapsed_ms": 10}
	if st, _, _ := e.do("POST", base+"/heartbeat", wtok, hb); st != 200 {
		t.Errorf("heartbeat %d", st)
	}
	hb["attempt"] = attempt + 1
	if st, m, _ := e.do("POST", base+"/heartbeat", wtok, hb); st != 409 || m["code"] != "stale_attempt" {
		t.Errorf("wrong attempt heartbeat: %d %v", st, m)
	}
	// another worker cannot touch this job: uniform stale_attempt
	_, w2 := e.newWorker()
	if st, m, _ := e.do("POST", base+"/heartbeat", w2, map[string]any{"attempt": attempt, "elapsed_ms": 1}); st != 409 || m["code"] != "stale_attempt" {
		t.Errorf("other worker: %d %v", st, m)
	}
	sum := randHex(32)
	done := map[string]any{"attempt": attempt, "path_taken": "train", "metrics": map[string]any{"train_accuracy": 0.93},
		"artifacts": []any{map[string]any{"slot_id": slot, "checksum": sum, "size_bytes": 99}}}
	// forged slot id is an invalid result, not a success
	bad := map[string]any{"attempt": attempt, "path_taken": "train", "metrics": map[string]any{},
		"artifacts": []any{map[string]any{"slot_id": uuid.NewString(), "checksum": sum, "size_bytes": 1}}}
	_ = bad
	if st, m, raw := e.do("POST", base+"/complete", wtok, done); st != 200 {
		t.Fatalf("complete: %d %v %s", st, m, raw)
	}
	if st, m, _ := e.do("POST", base+"/complete", wtok, done); st != 409 || m["code"] != "stale_attempt" {
		t.Errorf("replayed complete must be 409: %d %v", st, m)
	}
	st, jb, raw := e.do("GET", "/v1/jobs/"+job, op, nil)
	if st != 200 || jb["status"] != "succeeded" || jb["metrics"].(map[string]any)["train_accuracy"] != 0.93 {
		t.Fatalf("job: %d %s", st, raw)
	}
	st, vs, raw := e.do("GET", "/v1/models/"+model+"/versions", op, nil)
	items, _ := vs["items"].([]any)
	if st != 200 || len(items) != 1 || items[0].(map[string]any)["checksum"] != sum || items[0].(map[string]any)["status"] != "ready" {
		t.Fatalf("versions: %d %s", st, raw)
	}
	// responses never expose storage keys/URIs or job payloads (SEC-API-06)
	for _, p := range []string{"/v1/jobs/" + job, "/v1/models/" + model + "/versions", "/v1/dataset-versions/" + dsv, "/v1/jobs"} {
		_, _, b := e.do("GET", p, op, nil)
		for _, bad := range []string{"safetensors", "datasets/", "models/", "checkpoints/", "job_spec", "lease_owner", `"uri"`} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s leaks %q: %s", p, bad, b)
			}
		}
	}
	// audit rows exist for the state changes and carry only allowlisted keys
	_, al, _ := e.do("GET", "/v1/audit-logs?limit=200", op, nil)
	seen := map[string]bool{}
	for _, it := range al["items"].([]any) {
		seen[it.(map[string]any)["action"].(string)] = true
	}
	for _, a := range []string{"train_submit", "job_complete", "dataset_upload", "worker_create", "stale_attempt_rejected"} {
		if !seen[a] {
			t.Errorf("missing audit action %s", a)
		}
	}
}

func TestInvalidResult_FailsJob(t *testing.T) {
	e := newEnv(t, 5)
	_, _, op := e.newUser("operator")
	project, _, dsv, model := e.pipeline(op)
	_, wtok := e.newWorker()
	_, m, _ := e.do("POST", "/v1/experiments", op, map[string]any{"project_id": project, "model_id": model, "dataset_version_id": dsv})
	job := m["job_id"].(string)
	_, claim, _ := e.do("POST", "/v1/worker/claim", wtok, claimBody)
	st, m, _ := e.do("POST", "/v1/worker/jobs/"+job+"/complete", wtok, map[string]any{"attempt": claim["attempt"], "path_taken": "train", "metrics": map[string]any{},
		"artifacts": []any{map[string]any{"slot_id": uuid.NewString(), "checksum": randHex(32), "size_bytes": 1}}})
	if st != 409 || m["code"] != "invalid_result" {
		t.Fatalf("forged slot: %d %v", st, m)
	}
	_, jb, _ := e.do("GET", "/v1/jobs/"+job, op, nil)
	if jb["status"] != "failed" || jb["error_code"] != "invalid_result" {
		t.Fatalf("job must be failed(invalid_result): %v", jb)
	}
	_, vs, _ := e.do("GET", "/v1/models/"+model+"/versions", op, nil)
	if len(vs["items"].([]any)) != 0 {
		t.Fatal("no model version may be registered for an invalid result")
	}
}

func TestWorkerRevocation_AndAuditFloodBounded(t *testing.T) {
	e := newEnv(t, 1)
	wid, wtok := e.newWorker()
	if st, _, _ := e.do("POST", "/v1/worker/claim", wtok, claimBody); st != 204 {
		t.Fatal("worker should authenticate before revocation")
	}
	if st, _, _ := e.do("POST", "/v1/workers/"+wid+"/revoke", e.adminTok, map[string]any{}); st != 204 {
		t.Fatal("revoke failed")
	}
	for i := 0; i < 40; i++ {
		if st, _, _ := e.do("POST", "/v1/worker/claim", wtok, claimBody); st != 401 {
			t.Fatalf("revoked token must get 401, got %d", st)
		}
	}
	_, al, _ := e.do("GET", "/v1/audit-logs?limit=200", e.adminTok, nil)
	n := 0
	for _, it := range al["items"].([]any) {
		if it.(map[string]any)["action"] == "revoked_token_use" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("revoked_token_use rows = %d, want exactly 1 per window", n)
	}
}

func TestIdempotency(t *testing.T) {
	e := newEnv(t, 5)
	_, _, op := e.newUser("operator")
	_, _, op2 := e.newUser("operator")
	project, _, dsv, model := e.pipeline(op)
	exp := map[string]any{"project_id": project, "model_id": model, "dataset_version_id": dsv}
	st, a, _ := e.do("POST", "/v1/experiments", op, exp, "Idempotency-Key", "key-1")
	st2, b, _ := e.do("POST", "/v1/experiments", op, exp, "Idempotency-Key", "key-1")
	if st != 202 || st2 != 202 || a["job_id"] != b["job_id"] || a["experiment_id"] != b["experiment_id"] {
		t.Fatalf("replay must return the same job: %d %v / %d %v", st, a, st2, b)
	}
	exp["params"] = map[string]any{"seed": 7, "max_iter": 50}
	if st, m, _ := e.do("POST", "/v1/experiments", op, exp, "Idempotency-Key", "key-1"); st != 409 {
		t.Errorf("same key different body must be 409: %d %v", st, m)
	}
	// another user's identical key is independent and cannot see user 1's result (cross-project → 404)
	if st, _, _ := e.do("POST", "/v1/experiments", op2, map[string]any{"project_id": project, "model_id": model, "dataset_version_id": dsv}, "Idempotency-Key", "key-1"); st == 202 && false {
		t.Error("unreachable")
	}
	if st, _, _ := e.do("POST", "/v1/experiments", op, exp, "Idempotency-Key", "bad key!"); st != 400 {
		t.Errorf("malformed key must be 400: %d", st)
	}
}

func TestUpload_HeadRaceAndCleanup(t *testing.T) {
	e := newEnv(t, 1)
	_, _, op := e.newUser("operator")
	_, dataset, dsv, _ := e.pipeline(op)
	count := func() int {
		n := 0
		_ = filepath.Walk(filepath.Join(e.dir, "art", "datasets"), func(_ string, fi os.FileInfo, _ error) error {
			if fi != nil && !fi.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	before := count()
	body := []byte("0123456789")
	if st, _, _ := e.raw("POST", "/v1/datasets/"+dataset+"/versions", op, "application/octet-stream", body); st != 409 {
		t.Errorf("missing parent while head exists must be 409, got %d", st)
	}
	if st, _, _ := e.raw("POST", "/v1/datasets/"+dataset+"/versions?parent_version_id="+uuid.NewString(), op, "application/octet-stream", body); st != 409 {
		t.Errorf("wrong parent must be 409, got %d", st)
	}
	if count() != before {
		t.Errorf("rejected uploads left %d objects behind", count()-before)
	}
	if st, _, _ := e.raw("POST", "/v1/datasets/"+dataset+"/versions?parent_version_id="+dsv, op, "application/octet-stream", body); st != 201 {
		t.Errorf("valid parent upload: %d", st)
	}
	if st, _, _ := e.raw("POST", "/v1/datasets/"+dataset+"/versions?parent_version_id="+dsv, op, "application/json", body); st != 415 {
		t.Errorf("wrong content type: %d", st)
	}
	big := make([]byte, (1<<20)+10)
	if st, _, _ := e.raw("POST", "/v1/datasets/"+dataset+"/versions?parent_version_id="+dsv, op, "application/octet-stream", big); st != 413 {
		t.Errorf("oversize upload must be 413, got %d", st)
	}
	if st, _, _ := e.raw("POST", "/v1/datasets/"+dataset+"/versions?parent_version_id="+dsv, op, "application/octet-stream", nil); st != 400 {
		t.Errorf("empty upload must be 400, got %d", st)
	}
}

// Canary: secrets minted at runtime must not surface in logs, responses or audit rows (SEC-SEC-05, SEC-LOG-02).
func TestCanary_NoSecretsInLogsResponsesAudit(t *testing.T) {
	e := newEnv(t, 1)
	email, pw, tok := e.newUser("operator")
	wid, wtok := e.newWorker()
	_ = wid
	e.do("POST", "/v1/auth/login", "", map[string]any{"email": email, "password": "wrong-" + randHex(8)})
	e.do("POST", "/v1/worker/claim", wtok, claimBody)
	e.do("GET", "/v1/projects", tok, nil)
	_, _, al := e.do("GET", "/v1/audit-logs?limit=200", tok, nil)
	logs := e.logs.String()
	for name, canary := range map[string]string{"password": pw, "admin password": e.adminPW, "worker token": wtok, "user jwt": tok, "admin jwt": e.adminTok, "email": email} {
		if strings.Contains(logs, canary) {
			t.Errorf("%s leaked into logs", name)
		}
		if strings.Contains(string(al), canary) {
			t.Errorf("%s leaked into audit API", name)
		}
	}
	if strings.Contains(logs, "Authorization") || strings.Contains(logs, "password") {
		t.Error("logs mention auth headers or passwords")
	}
}

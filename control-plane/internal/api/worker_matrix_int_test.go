//go:build integration

package api_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// run is one claimed job: the worker holding the lease, its attempt and its server-allocated output slot.
type run struct {
	job, slot, wtok string
	attempt         int
}

func (r run) base() string { return "/v1/worker/jobs/" + r.job }

func (r run) done() map[string]any {
	return map[string]any{"attempt": r.attempt, "path_taken": "train", "metrics": map[string]any{"train_accuracy": 0.9},
		"artifacts": []any{map[string]any{"slot_id": r.slot, "checksum": randHex(32), "size_bytes": 10}}}
}

func (e *env) startRun(op string) run {
	e.t.Helper()
	project, _, dsv, model := e.pipeline(op)
	_, wtok := e.newWorker()
	st, m, raw := e.do("POST", "/v1/experiments", op, map[string]any{"project_id": project, "model_id": model, "dataset_version_id": dsv})
	if st != 202 {
		e.t.Fatalf("experiment: %d %s", st, raw)
	}
	job := m["job_id"].(string)
	st, claim, raw := e.do("POST", "/v1/worker/claim", wtok, claimBody)
	if st != 200 || claim["job_id"] != job {
		e.t.Fatalf("claim: %d %s", st, raw)
	}
	slot := claim["job_spec"].(map[string]any)["slots"].([]any)[0].(map[string]any)["slot_id"].(string)
	return run{job: job, slot: slot, wtok: wtok, attempt: int(claim["attempt"].(float64))}
}

func (e *env) jobStatus(tok, job string) map[string]any {
	e.t.Helper()
	_, m, _ := e.do("GET", "/v1/jobs/"+job, tok, nil)
	return m
}

// SEC-WRK-05: malformed or hostile result bodies are rejected whole, leave the job running, and a valid
// completion still works afterwards (no partial state).
func TestWorkerPayloadBombs_RejectedWithoutPartialState(t *testing.T) {
	e := newEnv(t, 50)
	_, _, op := e.newUser("operator")
	r := e.startRun(op)
	art := fmt.Sprintf(`{"slot_id":"%s","checksum":"%s","size_bytes":10}`, r.slot, randHex(32))
	mk := func(attempt int, path, metrics, arts, extra string) string {
		return fmt.Sprintf(`{"attempt":%d,"path_taken":"%s","metrics":%s,"artifacts":[%s]%s}`, attempt, path, metrics, arts, extra)
	}
	many := strings.Repeat(art+",", 16) + art // 17 artifacts
	var bigMetrics []string
	for i := 0; i < 1000; i++ {
		bigMetrics = append(bigMetrics, fmt.Sprintf(`"m%d":1`, i))
	}
	cases := map[string]struct{ ctype, body string }{
		"nan_metric":         {"application/json", mk(r.attempt, "train", `{"a":NaN}`, art, "")},
		"inf_metric":         {"application/json", mk(r.attempt, "train", `{"a":Infinity}`, art, "")},
		"huge_metric":        {"application/json", mk(r.attempt, "train", `{"a":1e31}`, art, "")},
		"bad_metric_name":    {"application/json", mk(r.attempt, "train", `{"Bad Name":1}`, art, "")},
		"too_many_metrics":   {"application/json", mk(r.attempt, "train", "{"+strings.Join(bigMetrics, ",")+"}", art, "")},
		"too_many_artifacts": {"application/json", mk(r.attempt, "train", `{}`, many, "")},
		"unknown_field":      {"application/json", mk(r.attempt, "train", `{}`, art, `,"guarantee":"exact"`)},
		"bad_path_taken":     {"application/json", mk(r.attempt, "Train!", `{}`, art, "")},
		"attempt_zero":       {"application/json", mk(0, "train", `{}`, art, "")},
		"bad_checksum":       {"application/json", mk(r.attempt, "train", `{}`, fmt.Sprintf(`{"slot_id":"%s","checksum":"zz","size_bytes":1}`, r.slot), "")},
		"trailing_data":      {"application/json", mk(r.attempt, "train", `{}`, art, "") + `{}`},
		"wrong_content_type": {"text/plain", mk(r.attempt, "train", `{}`, art, "")},
		"oversize_body":      {"application/json", mk(r.attempt, "train", `{}`, art, `,"pad":"`+strings.Repeat("a", 2<<20)+`"`)},
	}
	for name, c := range cases {
		st, _, raw := e.raw("POST", r.base()+"/complete", r.wtok, c.ctype, []byte(c.body))
		if st < 400 || st >= 500 || st == 401 || st == 404 || st == 409 {
			t.Errorf("%s: want a 4xx validation rejection (not 401/404/409), got %d %.120s", name, st, raw)
		}
		if s := e.jobStatus(op, r.job)["status"]; s != "running" {
			t.Fatalf("%s must not change the job, status=%v", name, s)
		}
	}
	if st, m, raw := e.do("POST", r.base()+"/complete", r.wtok, r.done()); st != 200 {
		t.Fatalf("valid completion after rejected bombs: %d %v %s", st, m, raw)
	}
	if s := e.jobStatus(op, r.job)["status"]; s != "succeeded" {
		t.Fatalf("job must succeed after the valid completion, status=%v", s)
	}
}

func TestWorkerFencing_CancelledOtherWorkerTerminal(t *testing.T) {
	e := newEnv(t, 50)
	_, _, op := e.newUser("operator")

	// other worker's complete is a uniform stale_attempt and changes nothing
	r := e.startRun(op)
	_, w2 := e.newWorker()
	if st, m, _ := e.do("POST", r.base()+"/complete", w2, r.done()); st != 409 || m["code"] != "stale_attempt" {
		t.Fatalf("other worker complete: %d %v", st, m)
	}
	if e.jobStatus(op, r.job)["status"] != "running" {
		t.Fatal("foreign complete must not change the job")
	}

	// cancelled job: heartbeat/complete/fail from its former holder are all 409
	if st, _, _ := e.do("POST", "/v1/jobs/"+r.job+"/cancel", op, map[string]any{}); st != 200 && st != 202 && st != 204 {
		t.Fatalf("cancel: %d", st)
	}
	hb := map[string]any{"attempt": r.attempt, "elapsed_ms": 5}
	for name, call := range map[string]func() (int, map[string]any){
		"heartbeat": func() (int, map[string]any) { s, m, _ := e.do("POST", r.base()+"/heartbeat", r.wtok, hb); return s, m },
		"complete": func() (int, map[string]any) {
			s, m, _ := e.do("POST", r.base()+"/complete", r.wtok, r.done())
			return s, m
		},
		"fail": func() (int, map[string]any) {
			s, m, _ := e.do("POST", r.base()+"/fail", r.wtok, map[string]any{"attempt": r.attempt, "code": "internal", "message": "x"})
			return s, m
		},
	} {
		if st, m := call(); st != 409 || m["code"] != "stale_attempt" {
			t.Errorf("cancelled %s: %d %v", name, st, m)
		}
	}
	if s := e.jobStatus(op, r.job)["status"]; s != "cancelled" {
		t.Fatalf("job must stay cancelled, got %v", s)
	}

	// terminal job: a later fail cannot rewrite history
	r2 := e.startRun(op)
	if st, _, _ := e.do("POST", r2.base()+"/complete", r2.wtok, r2.done()); st != 200 {
		t.Fatal("complete failed")
	}
	if st, m, _ := e.do("POST", r2.base()+"/fail", r2.wtok, map[string]any{"attempt": r2.attempt, "code": "internal", "message": "x"}); st != 409 {
		t.Fatalf("fail after success: %d %v", st, m)
	}
	if e.jobStatus(op, r2.job)["status"] != "succeeded" {
		t.Fatal("terminal states never change")
	}
}

func TestHeartbeatCheckpoint_ValidationAndNoLeak(t *testing.T) {
	e := newEnv(t, 50)
	_, _, op := e.newUser("operator")
	r := e.startRun(op)
	sum := randHex(32)
	own := "checkpoints/" + r.job + "/" + fmt.Sprint(r.attempt) + "_shard0.safetensors"
	bad := map[string]string{
		"other_job_prefix": "checkpoints/" + uuid.NewString() + "/1_s.safetensors",
		"traversal":        "checkpoints/" + r.job + "/../x",
		"outside_prefix":   "models/" + r.job + "/m",
		"percent_encoded":  "checkpoints/" + r.job + "/%2e%2e/x",
	}
	for name, key := range bad {
		st, _, _ := e.do("POST", r.base()+"/heartbeat", r.wtok, map[string]any{"attempt": r.attempt, "elapsed_ms": 1, "checkpoint": map[string]any{"key": key, "checksum": sum}})
		if st != 400 {
			t.Errorf("%s: want 400, got %d", name, st)
		}
	}
	if st, _, _ := e.do("POST", r.base()+"/heartbeat", r.wtok, map[string]any{"attempt": r.attempt, "elapsed_ms": 1, "checkpoint": map[string]any{"key": own, "checksum": "zz"}}); st != 400 {
		t.Errorf("bad checksum: want 400, got %d", st)
	}
	if e.jobStatus(op, r.job)["has_checkpoint"] != false {
		t.Fatal("rejected checkpoints must not be stored")
	}
	if st, _, _ := e.do("POST", r.base()+"/heartbeat", r.wtok, map[string]any{"attempt": r.attempt, "elapsed_ms": 1, "checkpoint": map[string]any{"key": own, "checksum": sum}}); st != 200 {
		t.Fatalf("valid checkpoint: %d", st)
	}
	_, _, raw := e.do("GET", "/v1/jobs/"+r.job, op, nil)
	if !strings.Contains(string(raw), `"has_checkpoint":true`) || strings.Contains(string(raw), "checkpoints/") {
		t.Fatalf("job must expose only has_checkpoint=true, never the key: %s", raw)
	}
	// a stale attempt cannot overwrite it
	if st, m, _ := e.do("POST", r.base()+"/heartbeat", r.wtok, map[string]any{"attempt": r.attempt + 1, "elapsed_ms": 1, "checkpoint": map[string]any{"key": own, "checksum": randHex(32)}}); st != 409 {
		t.Fatalf("stale attempt checkpoint: %d %v", st, m)
	}
}

func manifest(name, minHW string, schema map[string]any) map[string]any {
	return map[string]any{"name": name, "version": "1.0.0", "api_version": "v1", "min_hardware": minHW, "exact_unlearning": true,
		"supported_metrics": []any{"x"}, "max_state_bytes": 1024, "max_runtime_ms": 1000, "job_spec_schema": schema}
}

func TestStrategies_AuthzRegistrationAndJobCreation(t *testing.T) {
	e := newEnv(t, 50)
	_, _, op := e.newUser("operator")
	_, _, viewer := e.newUser("viewer")
	_, wtok := e.newWorker()
	open := map[string]any{"type": "object"}
	reg := func(m map[string]any) (int, map[string]any) {
		s, out, _ := e.do("POST", "/v1/worker/strategies", wtok, map[string]any{"manifests": []any{m}})
		return s, out
	}

	if st, _, _ := e.do("GET", "/v1/strategies", "", nil); st != 401 {
		t.Errorf("anonymous list: %d", st)
	}
	if st, _, _ := e.do("GET", "/v1/strategies", wtok, nil); st != 401 {
		t.Errorf("worker token on user route: %d", st)
	}
	if st, _, _ := e.do("POST", "/v1/worker/strategies", e.adminTok, map[string]any{"manifests": []any{manifest("sisa", "cpu", open)}}); st != 401 {
		t.Errorf("user JWT on worker route: %d", st)
	}
	if st, _ := reg(manifest("sisa", "cpu", open)); st != 200 {
		t.Fatalf("register: %d", st)
	}
	if st, _ := reg(manifest("sisa", "cpu", open)); st != 200 {
		t.Fatalf("identical re-registration must be idempotent: %d", st)
	}
	if st, m := reg(manifest("sisa", "gpu", open)); st != 409 {
		t.Fatalf("changed manifest must be 409: %d %v", st, m)
	}
	for name, m := range map[string]map[string]any{
		"unknown_api_version": func() map[string]any { x := manifest("b_two", "cpu", open); x["api_version"] = "v9"; return x }(),
		"schema_not_object":   manifest("b_two", "cpu", nil),
		"bad_name":            manifest("Bad-Name", "cpu", open),
	} {
		if st, _ := reg(m); st != 400 {
			t.Errorf("%s: want 400, got %d", name, st)
		}
	}

	st, list, _ := e.do("GET", "/v1/strategies", viewer, nil)
	items, _ := list["items"].([]any)
	if st != 200 || len(items) != 1 || items[0].(map[string]any)["enabled"] != false {
		t.Fatalf("viewer list / disabled by default: %d %v", st, list)
	}
	sid := items[0].(map[string]any)["id"].(string)
	if st, _, _ := e.do("POST", "/v1/strategies/"+sid+"/enable", op, map[string]any{}); st != 403 {
		t.Errorf("operator enable: %d", st)
	}
	_, al, _ := e.do("GET", "/v1/audit-logs?limit=200", e.adminTok, nil)
	seen := map[string]bool{}
	for _, it := range al["items"].([]any) {
		seen[it.(map[string]any)["action"].(string)] = true
	}
	for _, a := range []string{"strategy_register", "manifest_conflict"} {
		if !seen[a] {
			t.Errorf("missing audit action %s", a)
		}
	}

	// experiments: disabled / unknown strategy are rejected at the API; enabled one is accepted
	project, _, dsv, model := e.pipeline(op)
	exp := func(id string) (int, map[string]any) {
		s, m, _ := e.do("POST", "/v1/experiments", op, map[string]any{"project_id": project, "model_id": model, "dataset_version_id": dsv,
			"strategy_id": id, "params": map[string]any{"seed": 1, "max_iter": 10, "shards": 4}})
		return s, m
	}
	if st, _ := exp(sid); st != 400 && st != 422 {
		t.Errorf("disabled strategy must be rejected, got %d", st)
	}
	if st, _ := exp(uuid.NewString()); st != 400 && st != 422 {
		t.Errorf("unknown strategy must be rejected, got %d", st)
	}
	if st, _, _ := e.do("POST", "/v1/strategies/"+sid+"/enable", e.adminTok, map[string]any{}); st != 200 {
		t.Fatalf("admin enable: %d", st)
	}
	if st, m := exp(sid); st != 202 {
		t.Fatalf("enabled strategy experiment: %d %v", st, m)
	}
}

func TestStrategies_SchemaViolationAndGPURouting(t *testing.T) {
	e := newEnv(t, 50)
	_, _, op := e.newUser("operator")
	_, wtok := e.newWorker()
	strict := map[string]any{"type": "object", "properties": map[string]any{"kind": map[string]any{"const": "never"}}}
	strictSISA := manifest("sisa", "cpu", strict)
	gpuSISA := manifest("sisa", "gpu", map[string]any{"type": "object"})
	gpuSISA["version"] = "1.1.0"
	for _, m := range []map[string]any{strictSISA, gpuSISA, manifest("stub_one", "cpu", map[string]any{"type": "object"})} {
		if st, _, _ := e.do("POST", "/v1/worker/strategies", wtok, map[string]any{"manifests": []any{m}}); st != 200 {
			t.Fatalf("register %v: %d", m["name"], st)
		}
	}
	_, list, _ := e.do("GET", "/v1/strategies", e.adminTok, nil)
	ids := map[string]string{}
	for _, it := range list["items"].([]any) {
		row := it.(map[string]any)
		ids[row["name"].(string)+"@"+row["version"].(string)] = row["id"].(string)
		if st, _, _ := e.do("POST", "/v1/strategies/"+row["id"].(string)+"/enable", e.adminTok, map[string]any{}); st != 200 {
			t.Fatal("enable failed")
		}
	}
	project, _, dsv, model := e.pipeline(op)
	body := func(id string) map[string]any {
		return map[string]any{"project_id": project, "model_id": model, "dataset_version_id": dsv, "strategy_id": id,
			"params": map[string]any{"seed": 1, "max_iter": 10, "shards": 4}}
	}
	// the built spec violates the strategy's JSON Schema → rejected to the requester, never queued
	if st, _, _ := e.do("POST", "/v1/experiments", op, body(ids["sisa@1.0.0"])); st != 400 {
		t.Errorf("schema violation must be rejected, got %d", st)
	}
	// GPU-required strategy with no GPU worker → 422, never queued
	if st, m, _ := e.do("POST", "/v1/experiments", op, body(ids["sisa@1.1.0"])); st != 422 {
		t.Errorf("gpu strategy on a cpu-only pool must be 422, got %d %v", st, m)
	}
	// Enabling a registered strategy does not bypass the platform train-capability allowlist.
	if st, m, _ := e.do("POST", "/v1/experiments", op, body(ids["stub_one@1.0.0"])); st != 400 || m["code"] != "validation_failed" {
		t.Errorf("enabled unallowlisted strategy must be rejected, got %d %v", st, m)
	}
	_, jobs, _ := e.do("GET", "/v1/jobs", op, nil)
	n := 0
	for _, item := range jobs["items"].([]any) {
		if item.(map[string]any)["type"] == "train" {
			n++
		}
	}
	if n != 0 {
		t.Errorf("rejected experiments must not create jobs, found %d", n)
	}
}

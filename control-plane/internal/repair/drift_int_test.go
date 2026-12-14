//go:build integration

package repair_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/repair"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/testkit"
	"lethe/control-plane/internal/workerapi"
)

// driftWorld is a promoted model with an optional safe rollback target, seeded via the superuser connection.
type driftWorld struct {
	svc                          *repair.Service
	db                           *store.DB
	pg                           testkit.PG
	project, model, dataset, dsv uuid.UUID
	current, target              uuid.UUID
	owner                        uuid.UUID
}

func newDriftWorld(t *testing.T, withTarget bool) driftWorld {
	t.Helper()
	pg := testkit.NewDB(t)
	ctx := context.Background()
	su, err := pgx.Connect(ctx, pg.SuperDSN)
	if err != nil {
		t.Fatal("superuser connect failed")
	}
	defer su.Close(ctx)
	db, err := store.Open(ctx, pg.AppDSN, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	fs, err := store.NewFS(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	w := driftWorld{db: db, pg: pg, project: uuid.New(), model: uuid.New(), dataset: uuid.New(), dsv: uuid.New(), current: uuid.New(), target: uuid.New()}
	owner := uuid.New()
	w.owner = owner
	sum := strings.Repeat("b", 64)
	steps := []struct {
		sql string
		a   []any
	}{
		{`INSERT INTO users(id,email,password_hash,role) VALUES ($1,'o@x.zz','h','admin')`, []any{owner}},
		{`INSERT INTO projects(id,name,owner_id) VALUES ($1,'p',$2)`, []any{w.project, owner}},
		{`INSERT INTO models(id,project_id,name,template_name,template_version,training_mode) VALUES ($1,$2,'m','logreg_softmax','1','standard')`, []any{w.model, w.project}},
		{`INSERT INTO datasets(id,project_id,name) VALUES ($1,$2,'d')`, []any{w.dataset, w.project}},
		{`INSERT INTO dataset_versions(id,dataset_id,version_no,status,uri,checksum,size_bytes,forget_seq,validation_status) VALUES ($1,$2,1,'head',$3,$4,14,0,'valid')`,
			[]any{w.dsv, w.dataset, "datasets/" + w.dataset.String() + "/" + w.dsv.String() + "/data.parquet", sum}},
		{`UPDATE datasets SET head_version_id=$2 WHERE id=$1`, []any{w.dataset, w.dsv}},
		{`INSERT INTO model_versions(id,model_id,version_no,trained_on_dataset_version_id,applied_forget_seq,status,uri,checksum) VALUES ($1,$2,2,$3,0,'current',$4,$5)`,
			[]any{w.current, w.model, w.dsv, "models/" + w.model.String() + "/cur/model.safetensors", sum}},
		{`UPDATE models SET current_version_id=$2 WHERE id=$1`, []any{w.model, w.current}},
	}
	if withTarget {
		steps = append(steps, struct {
			sql string
			a   []any
		}{`INSERT INTO model_versions(id,model_id,version_no,trained_on_dataset_version_id,applied_forget_seq,status,uri,checksum) VALUES ($1,$2,1,$3,0,'superseded',$4,$5)`,
			[]any{w.target, w.model, w.dsv, "models/" + w.model.String() + "/old/model.safetensors", sum}})
	}
	for _, s := range steps {
		if _, err := su.Exec(ctx, s.sql, s.a...); err != nil {
			t.Fatalf("seed failed: %v\n%s", err, s.sql)
		}
	}
	if err := db.Tx(ctx, func(q store.Q) error { return store.EnsureSystemUser(ctx, q) }); err != nil {
		t.Fatal(err)
	}
	w.svc = &repair.Service{DB: db, FS: fs, Thresholds: policy.DefaultThresholds(), NewID: uuid.New}
	return w
}

type driftCase struct {
	base       *uuid.UUID // spec base version (default: the current one)
	rollbackID *uuid.UUID // rollback version the worker scored (nil: none)
	metrics    map[string]float64
}

func (w driftWorld) check(t *testing.T, c driftCase) {
	t.Helper()
	base := w.current
	if c.base != nil {
		base = *c.base
	}
	spec := queue.DriftSpec{Kind: "drift_check", ProjectID: w.project, ModelID: w.model, BaseModelVersionID: base, DatasetVersionID: w.dsv,
		Dataset: queue.DatasetRef{Key: "datasets/x", Checksum: strings.Repeat("b", 64)}, Batch: queue.ArtifactRef{Key: "drift/x", Checksum: strings.Repeat("c", 64)},
		Alpha: 0.01, Slots: []queue.Slot{}, RollbackModelVersionID: c.rollbackID}
	raw, _ := json.Marshal(spec)
	ctx := context.Background()
	err := w.db.Tx(ctx, func(q store.Q) error {
		return w.svc.OnDriftChecked(ctx, q, workerapi.Completed{Job: uuid.New(), Type: "drift_check", Spec: raw, Metrics: c.metrics})
	})
	if err != nil {
		t.Fatalf("OnDriftChecked: %v", err)
	}
}

func (w driftWorld) n(t *testing.T, sql string, args ...any) int {
	t.Helper()
	c, err := pgx.Connect(context.Background(), w.pg.SuperDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	var n int
	if err := c.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func ks(p float64) map[string]float64 {
	return map[string]float64{"drift_score": 0.3, "drift_p_value": p}
}

func labelled(p, cur, rb, low, high float64) map[string]float64 {
	m := ks(p)
	m["batch.n"], m["batch.current.accuracy"], m["batch.rollback.accuracy"] = 300, cur, rb
	m["batch.delta.accuracy"], m["batch.delta.accuracy.ci_low"], m["batch.delta.accuracy.ci_high"] = rb-cur, low, high
	return m
}

func (w driftWorld) lastEvent(t *testing.T) (rec, basis string, regression bool) {
	t.Helper()
	c, _ := pgx.Connect(context.Background(), w.pg.SuperDSN)
	defer c.Close(context.Background())
	if err := c.QueryRow(context.Background(), `SELECT recommendation, evidence_basis, regression FROM drift_events ORDER BY detected_at DESC, id DESC LIMIT 1`).
		Scan(&rec, &basis, &regression); err != nil {
		t.Fatal(err)
	}
	return
}

func TestDriftRouting_DecisionIsServerDerivedAndEvidenceBased(t *testing.T) {
	cases := []struct {
		name       string
		withTarget bool
		c          func(w driftWorld) driftCase
		rec, basis string
		regression bool
		repairs    int
	}{
		{"no signal records an event only", true, func(w driftWorld) driftCase {
			return driftCase{rollbackID: &w.target, metrics: labelled(.5, .8, .8, -.03, .03)}
		}, "none", "labelled", false, 0},
		{"unlabelled KS drift proposes the base-spec rollback, flagged covariate_only", true, func(w driftWorld) driftCase { return driftCase{metrics: ks(1e-6)} }, "rollback", "covariate_only", false, 1},
		{"KS drift but the older model is not better: review, no repair", true, func(w driftWorld) driftCase {
			return driftCase{rollbackID: &w.target, metrics: labelled(1e-6, .70, .71, -.04, .06)}
		}, "review", "labelled", false, 0},
		{"KS drift and the older model is worse: review", true, func(w driftWorld) driftCase {
			return driftCase{rollbackID: &w.target, metrics: labelled(1e-6, .80, .60, -.3, -.1)}
		}, "review", "labelled", false, 0},
		{"older model measurably better: rollback repair", true, func(w driftWorld) driftCase {
			return driftCase{rollbackID: &w.target, metrics: labelled(1e-6, .60, .85, .15, .35)}
		}, "rollback", "labelled", true, 1},
		{"regression without KS drift still routes", true, func(w driftWorld) driftCase {
			return driftCase{rollbackID: &w.target, metrics: labelled(.5, .60, .85, .15, .35)}
		}, "rollback", "labelled", true, 1},
		{"no safe rollback target: review", false, func(w driftWorld) driftCase { return driftCase{metrics: ks(1e-6)} }, "review", "covariate_only", false, 0},
		{"the base moved while the job ran: review", true, func(w driftWorld) driftCase {
			old := uuid.New()
			return driftCase{base: &old, metrics: ks(1e-6)}
		}, "review", "covariate_only", false, 0},
		{"labelled evidence about a different target than the safe one: review", true, func(w driftWorld) driftCase {
			other := uuid.New()
			return driftCase{rollbackID: &other, metrics: labelled(1e-6, .60, .85, .15, .35)}
		}, "review", "labelled", true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newDriftWorld(t, tc.withTarget)
			w.check(t, tc.c(w))
			rec, basis, regression := w.lastEvent(t)
			if rec != tc.rec || basis != tc.basis || regression != tc.regression {
				t.Fatalf("got rec=%s basis=%s regression=%v, want %s/%s/%v", rec, basis, regression, tc.rec, tc.basis, tc.regression)
			}
			if n := w.n(t, `SELECT count(*) FROM repair_requests`); n != tc.repairs {
				t.Fatalf("want %d repairs, got %d", tc.repairs, n)
			}
			if tc.repairs == 1 {
				if n := w.n(t, `SELECT count(*) FROM repair_requests WHERE type='drift' AND status='pending_approval' AND requested_by=$1 AND rollback_to_version_id=$2 AND approved_by IS NULL`,
					store.SystemUserID(), w.target); n != 1 {
					t.Fatal("the proposal must be a pending drift rollback to the safe target, requested by the system user, never approved by it")
				}
			}
		})
	}
}

func TestDriftRouting_StoresOnlyAggregatesAndNeverBatchContents(t *testing.T) {
	w := newDriftWorld(t, true)
	w.check(t, driftCase{rollbackID: &w.target, metrics: labelled(1e-6, .60, .85, .15, .35)})
	if n := w.n(t, `SELECT count(*) FROM drift_events WHERE batch_n=300 AND current_accuracy=.60 AND rollback_accuracy=.85 AND delta_ci_low=.15 AND delta_ci_high=.35`); n != 1 {
		t.Fatal("the labelled aggregates must be recorded")
	}
	if n := w.n(t, `SELECT count(*) FROM audit_logs WHERE action='drift_detected' AND metadata->>'recommendation'='rollback' AND metadata->>'basis'='labelled'`); n != 1 {
		t.Fatal("the decision must be audited with enum values only")
	}
}

func TestDriftRouting_AnOpenRepairIsNeverDuplicated(t *testing.T) {
	w := newDriftWorld(t, true)
	w.check(t, driftCase{metrics: ks(1e-6)})
	w.check(t, driftCase{metrics: ks(1e-7)})
	if n := w.n(t, `SELECT count(*) FROM repair_requests`); n != 1 {
		t.Fatalf("one open drift repair per model, got %d", n)
	}
	if n := w.n(t, `SELECT count(*) FROM drift_events`); n != 2 {
		t.Fatalf("both detector runs are still recorded, got %d", n)
	}
}

// ADR-0015 invariant: a drift score or a metric drop never creates a forget request. Whatever the detector and the
// labelled accuracies say, the only repair that can exist is a system-requested drift rollback.
func TestInvariant_DriftOrMetricDropNeverCreatesAForgetRequest(t *testing.T) {
	scenarios := []driftCase{
		{metrics: ks(0)}, // maximal drift
		{metrics: ks(1e-300)},
		{metrics: labelled(0, 0.0, 0.0, -.01, .01)},    // accuracy collapsed to zero
		{metrics: labelled(1e-9, 0.01, 0.99, .9, 1.0)}, // collapse, with an excellent older model
		{metrics: labelled(0.5, 0.05, 0.9, .8, .9)},    // metric drop without KS drift
	}
	for i, sc := range scenarios {
		w := newDriftWorld(t, true)
		sc2 := sc
		if len(sc.metrics) > 2 {
			sc2.rollbackID = &w.target
		}
		w.check(t, sc2)
		if n := w.n(t, `SELECT count(*) FROM repair_requests WHERE type <> 'drift'`); n != 0 {
			t.Fatalf("scenario %d: a drift signal created a non-drift repair", i)
		}
		if n := w.n(t, `SELECT count(*) FROM repair_requests WHERE requested_by <> $1`, store.SystemUserID()); n != 0 {
			t.Fatalf("scenario %d: drift routing must only act as the system user", i)
		}
		if n := w.n(t, `SELECT count(*) FROM repair_requests WHERE type='forget' OR id_list_artifact_id IS NOT NULL OR justification_category IS NOT NULL`); n != 0 {
			t.Fatalf("scenario %d: a forget request must never come from drift", i)
		}
		if n := w.n(t, `SELECT count(*) FROM artifacts WHERE kind='id_list'`); n != 0 {
			t.Fatalf("scenario %d: drift routing must never author a forget list", i)
		}
	}
}

// seedBaseline records a succeeded baseline evaluation of the current version with the given test accuracy.
func (w driftWorld) seedBaseline(t *testing.T, acc float64) {
	t.Helper()
	su, err := pgx.Connect(context.Background(), w.pg.SuperDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer su.Close(context.Background())
	job := uuid.New()
	spec := `{"evaluation_kind":"baseline","model_version_id":"` + w.current.String() + `"}`
	if _, err := su.Exec(context.Background(), `INSERT INTO jobs(id,dedup_key,type,status,backend_type,max_runtime_ms,job_spec,job_spec_schema_version,created_by)
		VALUES ($1,$2,'evaluate','succeeded','local',1000,$3::jsonb,'v1',$4)`, job, "baseline-"+job.String(), spec, w.owner); err != nil {
		t.Fatal(err)
	}
	if _, err := su.Exec(context.Background(), `INSERT INTO metrics(id,job_id,name,value) VALUES ($1,$2,'base.test.accuracy',$3)`, uuid.New(), job, acc); err != nil {
		t.Fatal(err)
	}
}

func labelledCurrentOnly(p, cur float64) map[string]float64 {
	m := ks(p)
	m["batch.n"], m["batch.current.accuracy"] = 300, cur
	return m
}

func (w driftWorld) baselineColumns(t *testing.T) (acc *float64, degraded *bool) {
	t.Helper()
	c, _ := pgx.Connect(context.Background(), w.pg.SuperDSN)
	defer c.Close(context.Background())
	if err := c.QueryRow(context.Background(), `SELECT baseline_accuracy, baseline_degraded FROM drift_events ORDER BY detected_at DESC LIMIT 1`).Scan(&acc, &degraded); err != nil {
		t.Fatal(err)
	}
	return
}

func TestDriftRouting_BaselineDegradationIsFlaggedButNeverRollsBackAlone(t *testing.T) {
	t.Run("accuracy far below the baseline: review, no repair, recorded", func(t *testing.T) {
		w := newDriftWorld(t, true)
		w.seedBaseline(t, .95)
		w.check(t, driftCase{metrics: labelledCurrentOnly(.5, .62)})
		if rec, basis, regression := w.lastEvent(t); rec != "review" || basis != "labelled" || regression {
			t.Fatalf("got %s/%s/%v", rec, basis, regression)
		}
		acc, degraded := w.baselineColumns(t)
		if acc == nil || *acc != .95 || degraded == nil || !*degraded {
			t.Fatalf("baseline and verdict must be recorded: %v %v", acc, degraded)
		}
		if n := w.n(t, `SELECT count(*) FROM repair_requests`); n != 0 {
			t.Fatalf("degradation alone must never create a repair, got %d", n)
		}
	})
	t.Run("accuracy close to the baseline: no signal", func(t *testing.T) {
		w := newDriftWorld(t, true)
		w.seedBaseline(t, .95)
		w.check(t, driftCase{metrics: labelledCurrentOnly(.5, .94)})
		if rec, _, _ := w.lastEvent(t); rec != "none" {
			t.Fatalf("got %s", rec)
		}
		if _, d := w.baselineColumns(t); d == nil || *d {
			t.Fatal("verdict must be recorded as not degraded")
		}
	})
	t.Run("no baseline recorded: nothing is recorded or flagged", func(t *testing.T) {
		w := newDriftWorld(t, true)
		w.check(t, driftCase{metrics: labelledCurrentOnly(.5, .30)})
		if rec, _, _ := w.lastEvent(t); rec != "none" {
			t.Fatalf("got %s", rec)
		}
		if a, d := w.baselineColumns(t); a != nil || d != nil {
			t.Fatal("without a baseline both columns stay NULL")
		}
	})
	t.Run("unlabelled batches never consult the baseline", func(t *testing.T) {
		w := newDriftWorld(t, true)
		w.seedBaseline(t, .95)
		w.check(t, driftCase{metrics: ks(.5)})
		if a, d := w.baselineColumns(t); a != nil || d != nil {
			t.Fatal("an unlabelled batch has no accuracy to compare")
		}
	})
	t.Run("invalid baseline does not fail completion or persist an invalid accuracy", func(t *testing.T) {
		w := newDriftWorld(t, true)
		w.seedBaseline(t, 1.5)
		w.check(t, driftCase{metrics: labelledCurrentOnly(.5, .30)})
		if rec, _, _ := w.lastEvent(t); rec != "none" {
			t.Fatalf("invalid baseline must not create a signal, got %s", rec)
		}
		if a, d := w.baselineColumns(t); a != nil || d != nil {
			t.Fatal("invalid baseline must leave both columns NULL")
		}
	})
}

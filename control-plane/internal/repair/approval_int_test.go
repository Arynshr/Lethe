//go:build integration

package repair_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"lethe/control-plane/internal/policy"
	"lethe/control-plane/internal/queue"
	"lethe/control-plane/internal/registry"
	"lethe/control-plane/internal/repair"
	"lethe/control-plane/internal/store"
	"lethe/control-plane/internal/testkit"
	"lethe/control-plane/internal/workerapi"
)

// world is a forget repair waiting for approval, seeded through the superuser connection (test-only). Everything
// the approval gate and the evidence builder read is real: no mocks of the code under test (testing.md §10).
type world struct {
	svc                         *repair.Service
	db                          *store.DB
	pg                          testkit.PG
	requester, approver         uuid.UUID
	project, model              uuid.UUID
	baseMV, candMV              uuid.UUID
	baseDS, candDS              uuid.UUID
	repairID, evalJob, strategy uuid.UUID
}

type seedOpts struct {
	status    string // repair status
	guarantee string // stored on the repair and the candidate model version
	strategy  string
	version   string
	manifest  bool
	path      string
	required  string
}

func newWorld(t *testing.T, o seedOpts) world {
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
	w := world{db: db, pg: pg, requester: uuid.New(), approver: uuid.New(), project: uuid.New(), model: uuid.New(),
		baseMV: uuid.New(), candMV: uuid.New(), baseDS: uuid.New(), candDS: uuid.New(), repairID: uuid.New(), evalJob: uuid.New(), strategy: uuid.New()}
	dataset, idJob, idArtifact, preJob, worker := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	baseKey := "datasets/" + dataset.String() + "/" + w.baseDS.String() + "/data.parquet"
	candKey := "datasets/" + dataset.String() + "/" + w.candDS.String() + "/data.parquet"
	if _, _, err := fs.Put(ctx, baseKey, []string{"datasets"}, bytes.NewReader([]byte("synthetic rows")), 1<<20, 0); err != nil {
		t.Fatal(err)
	}
	sum := strings.Repeat("a", 64)
	profile := `{"id":"default","version":"1","min_forget_n":10,"bootstrap_b":1000,"confidence":0.95,"retain_sample":5000,"loss_margin":0.02,"mia_margin":0.02,"asr_floor":0.1,"retain_drop_max":0.02}`
	manifest, _ := json.Marshal(map[string]any{"name": o.strategy, "version": o.version, "min_hardware": "cpu", "exact_unlearning": o.manifest,
		"compatible_templates": []string{"logreg_softmax@1"}, "compatible_training_modes": []string{"standard"},
		"job_spec_schema": map[string]any{"type": "object"}})
	steps := []struct {
		sql string
		a   []any
	}{
		{`INSERT INTO users(id,email,password_hash,role) VALUES ($1,'req@x.zz','h','admin'),($2,'apr@x.zz','h','admin')`, []any{w.requester, w.approver}},
		{`INSERT INTO projects(id,name,owner_id) VALUES ($1,'p',$2)`, []any{w.project, w.requester}},
		{`INSERT INTO models(id,project_id,name,template_name,template_version,training_mode) VALUES ($1,$2,'m','logreg_softmax','1','standard')`, []any{w.model, w.project}},
		{`INSERT INTO datasets(id,project_id,name) VALUES ($1,$2,'d')`, []any{dataset, w.project}},
		{`INSERT INTO dataset_versions(id,dataset_id,version_no,status,uri,checksum,size_bytes,forget_seq,validation_status) VALUES ($1,$2,1,'head',$3,$4,14,0,'valid')`, []any{w.baseDS, dataset, baseKey, sum}},
		{`UPDATE datasets SET head_version_id=$2 WHERE id=$1`, []any{dataset, w.baseDS}},
		{`INSERT INTO dataset_versions(id,dataset_id,version_no,parent_version_id,status,uri,checksum,size_bytes,forget_seq,exclusion_uri,exclusion_checksum,validation_status) VALUES ($1,$2,2,$3,'candidate',$4,$5,14,1,$6,$5,'valid')`,
			[]any{w.candDS, dataset, w.baseDS, candKey, sum, "models/" + w.model.String() + "/x/exclusion.json"}},
		{`INSERT INTO model_versions(id,model_id,version_no,trained_on_dataset_version_id,applied_forget_seq,status,uri,checksum) VALUES ($1,$2,1,$3,0,'current',$4,$5)`,
			[]any{w.baseMV, w.model, w.baseDS, "models/" + w.model.String() + "/b/model.safetensors", sum}},
		{`UPDATE models SET current_version_id=$2 WHERE id=$1`, []any{w.model, w.baseMV}},
		{`INSERT INTO model_versions(id,model_id,version_no,parent_model_version_id,trained_on_dataset_version_id,applied_forget_seq,status,guarantee,path_taken,uri,checksum) VALUES ($1,$2,2,$3,$4,1,$9,$5,$6,$7,$8)`,
			[]any{w.candMV, w.model, w.baseMV, w.candDS, o.guarantee, o.path, "models/" + w.model.String() + "/c/model.safetensors", sum, candidateStatus(o.status)}},
		{`INSERT INTO workers(id,name,backend_type) VALUES ($1,'w','local')`, []any{worker}},
		{`INSERT INTO unlearning_strategies(id,name,version,api_version,manifest,enabled,registered_by) VALUES ($1,$2,$3,'v1',$4::jsonb,true,$5)`, []any{w.strategy, o.strategy, o.version, string(manifest), worker}},
		{`INSERT INTO jobs(id,dedup_key,type,status,backend_type,max_runtime_ms,job_spec,job_spec_schema_version,created_by) VALUES ($1,'k-id','evaluate','succeeded','local',1000,'{}'::jsonb,'v1',$2)`, []any{idJob, w.requester}},
		{`INSERT INTO artifacts(id,job_id,kind,uri,checksum,size_bytes) VALUES ($1,$2,'id_list',$3,$4,10)`, []any{idArtifact, idJob, "repairs/" + w.model.String() + "/ids.json", sum}},
		{`INSERT INTO repair_requests(id,type,project_id,target_model_id,base_model_version_id,base_dataset_version_id,id_list_artifact_id,strategy_id,required_guarantee,status,
			unknown_count,already_forgotten_count,forgotten_count,guarantee,path_taken,candidate_dataset_version_id,candidate_model_version_id,requested_by,submitted_count,
			justification_category,attempt_no,precheck_outcome)
			VALUES ($1,'forget',$2,$3,$4,$5,$6,$7,$8,$9,0,0,2,$10,$11,$12,$13,$14,2,'data_subject_request',1,'influence_detected')`,
			[]any{w.repairID, w.project, w.model, w.baseMV, w.baseDS, idArtifact, w.strategy, o.required, o.status, o.guarantee, o.path, w.candDS, w.candMV, w.requester}},
		{`INSERT INTO jobs(id,dedup_key,type,status,backend_type,max_runtime_ms,job_spec,job_spec_schema_version,created_by,repair_request_id) VALUES ($1,'k-pre','evaluate','succeeded','local',1000,$2::jsonb,'v1',$3,$4)`,
			[]any{preJob, `{"evaluation_kind":"influence_precheck","seed":7,"profile":` + profile + `}`, w.requester, w.repairID}},
		{`INSERT INTO jobs(id,dedup_key,type,status,backend_type,max_runtime_ms,job_spec,job_spec_schema_version,created_by,repair_request_id) VALUES ($1,'k-cand','evaluate','running','local',1000,$2::jsonb,'v1',$3,$4)`,
			[]any{w.evalJob, `{"evaluation_kind":"candidate","seed":7,"profile":` + profile + `}`, w.requester, w.repairID}},
	}
	for _, s := range steps {
		if _, err := su.Exec(ctx, s.sql, s.a...); err != nil {
			t.Fatalf("seed failed: %v\n%s", err, s.sql)
		}
	}
	w.svc = &repair.Service{DB: db, FS: fs, Thresholds: policy.DefaultThresholds(), NewID: uuid.New}
	return w
}

// candidateStatus mirrors the lifecycle: the candidate model version waits as `candidate` until the evaluation
// finishes, then as `pending_approval`.
func candidateStatus(repair string) string {
	if repair == policy.StPendingApproval {
		return "pending_approval"
	}
	return "candidate"
}

func (w world) admin(id uuid.UUID) registry.Actor { return registry.Actor{ID: id, Role: "admin"} }

func (w world) count(t *testing.T, sql string, args ...any) int {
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

// Approval writes exactly one immutable evidence snapshot in the decision transaction; a replay writes none (ADR-0011).
func TestApprove_WritesExactlyOneSnapshotAndAReplayWritesNone(t *testing.T) {
	w := newWorld(t, seedOpts{status: policy.StPendingApproval, guarantee: "approximate", strategy: "gradient_reversal", version: "1.0.0", path: "gradient_reversal", required: "any"})
	ctx := context.Background()
	pool := w.db.Pool()

	if _, _, err := store.GetEvidenceSnapshot(ctx, pool, w.repairID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no snapshot may exist before approval, got %v", err)
	}
	if err := w.svc.Approve(ctx, w.admin(w.requester), w.repairID); !errors.Is(err, policy.ErrSelfApproval) {
		t.Fatalf("self approval must be refused, got %v", err)
	}
	if _, _, err := store.GetEvidenceSnapshot(ctx, pool, w.repairID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a refused approval must write no snapshot, got %v", err)
	}

	if err := w.svc.Approve(ctx, w.admin(w.approver), w.repairID); err != nil {
		t.Fatalf("different admin approval: %v", err)
	}
	text, sum, err := store.GetEvidenceSnapshot(ctx, pool, w.repairID)
	if err != nil {
		t.Fatal(err)
	}
	if digest := sha256.Sum256([]byte(text)); !bytes.Equal(digest[:], sum) {
		t.Fatal("stored digest must be the SHA-256 of the exact stored text")
	}
	for _, forbidden := range []string{"datasets/", "models/", "repairs/", "checkpoints/", "uri", "lease_owner", "job_spec", "reason"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("snapshot must be an allowlisted DTO: found %q", forbidden)
		}
	}
	var report map[string]any
	if err := json.Unmarshal([]byte(text), &report); err != nil {
		t.Fatal(err)
	}
	if got := report["snapshot"]; got == nil || report["repair"].(map[string]any)["status"] != "completed" {
		t.Fatalf("snapshot must record the completed decision and its marker: %v", report["snapshot"])
	}
	if n := w.count(t, `SELECT count(*) FROM audit_logs WHERE action='forget_applied' AND metadata->>'evidence_sha256'=$1`, hex.EncodeToString(sum)); n != 1 {
		t.Fatalf("exactly one forget_applied audit row carrying the digest, got %d", n)
	}

	// Replay: refused, writes nothing, and the snapshot and audit trail are unchanged.
	if err := w.svc.Approve(ctx, w.admin(w.approver), w.repairID); err == nil {
		t.Fatal("a replayed approval must be refused")
	}
	text2, sum2, err := store.GetEvidenceSnapshot(ctx, pool, w.repairID)
	if err != nil || text2 != text || !bytes.Equal(sum2, sum) {
		t.Fatal("a replay must leave the snapshot byte for byte unchanged")
	}
	if n := w.count(t, `SELECT count(*) FROM audit_logs WHERE action='forget_applied'`); n != 1 {
		t.Fatalf("a replay must not add a forget_applied row, got %d", n)
	}
	if n := w.count(t, `SELECT count(*) FROM repair_requests WHERE id=$1 AND evidence_snapshot IS NOT NULL`, w.repairID); n != 1 {
		t.Fatalf("exactly one snapshot, got %d", n)
	}
}

// The write-once guarantee holds at the store layer and at the database, independently of the handler.
func TestSnapshot_IsWriteOnceAtTheStoreAndAtTheDatabase(t *testing.T) {
	w := newWorld(t, seedOpts{status: policy.StPendingApproval, guarantee: "approximate", strategy: "gradient_reversal", version: "1.0.0", path: "gradient_reversal", required: "any"})
	ctx := context.Background()
	if err := w.svc.Approve(ctx, w.admin(w.approver), w.repairID); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteEvidenceSnapshot(ctx, w.db.Pool(), w.repairID, "{}", make([]byte, 32)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second write must conflict, got %v", err)
	}
	c, err := pgx.Connect(ctx, w.pg.AppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if _, err := c.Exec(ctx, `UPDATE repair_requests SET evidence_snapshot='{}', evidence_snapshot_sha256=$2 WHERE id=$1`, w.repairID, make([]byte, 32)); err == nil {
		t.Fatal("the trigger must refuse an in-place rewrite as lethe_app")
	}
	if _, err := c.Exec(ctx, `UPDATE repair_requests SET evidence_snapshot=NULL, evidence_snapshot_sha256=NULL WHERE id=$1`, w.repairID); err == nil {
		t.Fatal("the trigger must refuse clearing the snapshot as lethe_app")
	}
}

// SEC-ART-10: a snapshot whose bytes no longer match its digest is never served.
func TestSnapshot_ServeRefusesCorruptedContent(t *testing.T) {
	w := newWorld(t, seedOpts{status: policy.StPendingApproval, guarantee: "approximate", strategy: "gradient_reversal", version: "1.0.0", path: "gradient_reversal", required: "any"})
	ctx := context.Background()
	if err := w.svc.Approve(ctx, w.admin(w.approver), w.repairID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.svc.Snapshot(ctx, registry.Actor{ID: w.approver, Role: "operator"}, w.repairID); err != nil {
		t.Fatalf("intact snapshot must be served: %v", err)
	}
	su, _ := pgx.Connect(ctx, w.pg.SuperDSN)
	defer su.Close(ctx)
	for _, sql := range []string{`ALTER TABLE repair_requests DISABLE TRIGGER repair_snapshot_write_once`,
		`UPDATE repair_requests SET evidence_snapshot = evidence_snapshot || ' ' WHERE id='` + w.repairID.String() + `'`} {
		if _, err := su.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := w.svc.Snapshot(ctx, registry.Actor{ID: w.approver, Role: "operator"}, w.repairID); !errors.Is(err, store.ErrCorrupt) {
		t.Fatalf("a tampered snapshot must fail integrity verification, got %v", err)
	}
	if _, _, err := w.svc.Snapshot(ctx, registry.Actor{ID: w.approver, Role: "viewer"}, w.repairID); !errors.Is(err, registry.ErrForbidden) {
		t.Fatalf("a viewer must not read the snapshot, got %v", err)
	}
}

func completedEvaluation(w world, metrics map[string]float64) workerapi.Completed {
	spec, _ := json.Marshal(queue.EvaluateSpecV2{Kind: "evaluate", EvaluationKind: "candidate", Profile: &queue.EvaluationProfile{
		ID: "default", Version: "1", MinForgetN: 10, BootstrapB: 1000, Confidence: .95, RetainSample: 5000, LossMargin: .02, MIAMargin: .02, ASRFloor: .1, RetainDropMax: .02}})
	return workerapi.Completed{Job: w.evalJob, Type: "evaluate", Spec: spec, Metrics: metrics}
}

// retain accuracy delta that passes the hard rule, plus the reference evidence under test.
func evidenceMetrics(paramL2, divergenceHigh float64) map[string]float64 {
	return map[string]float64{
		"delta.retain.accuracy": 0, "delta.retain.accuracy.ci_low": -0.001, "delta.retain.accuracy.ci_high": 0.001, "delta.retain.accuracy.n": 500,
		"ref.param_l2":                      paramL2,
		"ref.holdout.prediction_divergence": divergenceHigh / 2, "ref.holdout.prediction_divergence.ci_low": 0,
		"ref.holdout.prediction_divergence.ci_high": divergenceHigh, "ref.holdout.prediction_divergence.n": 200,
	}
}

func complete(t *testing.T, w world, m map[string]float64) {
	t.Helper()
	ctx := context.Background()
	if err := w.db.Tx(ctx, func(q store.Q) error { return w.svc.OnCompleted(ctx, q, completedEvaluation(w, m)) }); err != nil {
		t.Fatalf("OnCompleted: %v", err)
	}
}

func guarantees(t *testing.T, w world) (repairG, versionG, status string) {
	t.Helper()
	c, _ := pgx.Connect(context.Background(), w.pg.SuperDSN)
	defer c.Close(context.Background())
	if err := c.QueryRow(context.Background(), `SELECT r.guarantee, mv.guarantee, r.status FROM repair_requests r JOIN model_versions mv ON mv.id=r.candidate_model_version_id WHERE r.id=$1`, w.repairID).
		Scan(&repairG, &versionG, &status); err != nil {
		t.Fatal(err)
	}
	return
}

// ADR-0014: measured equivalence to the reference retrain establishes `exact` (and only then).
func TestCandidateEvaluation_NumericExactnessIsEstablishedOnlyFromMeasuredEquivalence(t *testing.T) {
	nb := seedOpts{status: policy.StEvaluating, guarantee: "approximate", strategy: "nb_decrement", version: "1.1.0", manifest: true, path: "nb_decrement", required: "any"}

	t.Run("equivalent to the reference becomes exact, audited", func(t *testing.T) {
		w := newWorld(t, nb)
		complete(t, w, evidenceMetrics(2e-12, 5e-13))
		if r, v, s := guarantees(t, w); r != "exact" || v != "exact" || s != policy.StPendingApproval {
			t.Fatalf("want exact/exact/pending_approval, got %s/%s/%s", r, v, s)
		}
		if n := w.count(t, `SELECT count(*) FROM audit_logs WHERE action='guarantee_established' AND metadata->>'basis'='numerical_equivalence'`); n != 1 {
			t.Fatalf("one guarantee_established audit row expected, got %d", n)
		}
	})
	for name, m := range map[string]map[string]float64{
		"parameter distance above tolerance": evidenceMetrics(3e-9, 5e-13),
		"divergence above tolerance":         evidenceMetrics(2e-12, 4e-9),
		"reference metrics missing":          {"delta.retain.accuracy": 0, "delta.retain.accuracy.ci_low": -0.001, "delta.retain.accuracy.ci_high": 0.001, "delta.retain.accuracy.n": 500},
	} {
		t.Run("stays approximate: "+name, func(t *testing.T) {
			w := newWorld(t, nb)
			complete(t, w, m)
			if r, v, s := guarantees(t, w); r != "approximate" || v != "approximate" || s != policy.StPendingApproval {
				t.Fatalf("want approximate/approximate/pending_approval, got %s/%s/%s", r, v, s)
			}
			if n := w.count(t, `SELECT count(*) FROM audit_logs WHERE action='guarantee_established'`); n != 0 {
				t.Fatalf("no guarantee may be audited as established, got %d", n)
			}
		})
	}
	t.Run("a failed hard rule never establishes a guarantee", func(t *testing.T) {
		w := newWorld(t, nb)
		m := evidenceMetrics(2e-12, 5e-13)
		m["delta.retain.accuracy"], m["delta.retain.accuracy.ci_low"], m["delta.retain.accuracy.ci_high"] = -0.2, -0.25, -0.15
		complete(t, w, m)
		if r, _, s := guarantees(t, w); r != "approximate" || s != policy.StInfeasible {
			t.Fatalf("want approximate and infeasible, got %s/%s", r, s)
		}
		// The failed attempt keeps its evidence but its candidates are rejected, never left dangling.
		if n := w.count(t, `SELECT count(*) FROM model_versions WHERE id=$1 AND status='rejected'`, w.candMV); n != 1 {
			t.Fatal("the candidate model version must be rejected")
		}
		if n := w.count(t, `SELECT count(*) FROM dataset_versions WHERE id=$1 AND status='rejected'`, w.candDS); n != 1 {
			t.Fatal("the candidate dataset version must be rejected")
		}
		if n := w.count(t, `SELECT count(*) FROM repair_requests WHERE id=$1 AND infeasible_code='hard_rule_failed'`, w.repairID); n != 1 {
			t.Fatal("the attempt must end as hard_rule_failed")
		}
	})
	t.Run("required exact is never satisfied by evidence", func(t *testing.T) {
		o := nb
		o.required = "exact"
		w := newWorld(t, o)
		complete(t, w, evidenceMetrics(2e-12, 5e-13))
		if r, _, _ := guarantees(t, w); r != "approximate" {
			t.Fatalf("required_guarantee=exact must not be upgraded by evidence, got %s", r)
		}
	})
	t.Run("a strategy outside the platform table is never upgraded", func(t *testing.T) {
		o := nb
		o.strategy, o.version, o.path = "gradient_reversal", "1.0.0", "gradient_reversal"
		w := newWorld(t, o)
		complete(t, w, evidenceMetrics(0, 0))
		if r, _, _ := guarantees(t, w); r != "approximate" {
			t.Fatalf("gradient_reversal must stay approximate even at zero gap, got %s", r)
		}
	})
	t.Run("the 1.0.0 manifest that does not declare exactness is never upgraded", func(t *testing.T) {
		o := nb
		o.version, o.manifest = "1.0.0", false
		w := newWorld(t, o)
		complete(t, w, evidenceMetrics(0, 0))
		if r, _, _ := guarantees(t, w); r != "approximate" {
			t.Fatalf("an undeclared manifest must not be upgraded, got %s", r)
		}
	})
}

// The store transition is one-way and candidate-only: it cannot downgrade, repeat, or touch a promoted version.
func TestEstablishCandidateGuarantee_IsOneWayAndCandidateOnly(t *testing.T) {
	w := newWorld(t, seedOpts{status: policy.StEvaluating, guarantee: "approximate", strategy: "nb_decrement", version: "1.1.0", manifest: true, path: "nb_decrement", required: "any"})
	ctx := context.Background()
	if err := store.EstablishCandidateGuarantee(ctx, w.db.Pool(), w.candMV); err != nil {
		t.Fatal(err)
	}
	if err := store.EstablishCandidateGuarantee(ctx, w.db.Pool(), w.candMV); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a repeat must conflict, got %v", err)
	}
	if err := store.EstablishCandidateGuarantee(ctx, w.db.Pool(), w.baseMV); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a non-candidate version must never be changed, got %v", err)
	}
}

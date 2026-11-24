package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"lethe/control-plane/internal/queue"
)

// Job is the user-facing projection: no job_spec, no lease_owner, no URIs (SEC-API-06).
type Job struct {
	ID          uuid.UUID
	Type        string
	Status      string
	BackendType string
	Attempt     int
	ErrorCode   *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// NewJob carries everything the scheduler may insert; the spec is built from DB rows only.
type NewJob struct {
	ID, CreatedBy         uuid.UUID
	DedupKey, Type        string
	BackendType, Hardware string
	MaxRuntimeMs          int
	Spec                  []byte
	SpecVersion           string
}

// ClaimedJob is the worker-facing payload.
type ClaimedJob struct {
	ID                 uuid.UUID
	Attempt            int
	Type, Hardware     string
	Spec               []byte
	SpecVersion        string
	MaxRuntimeMs       int
	CheckpointKey      *string
	CheckpointChecksum *string
}

// Fence is the lease identity every job-scoped worker call must match (SEC-WRK-04).
type Fence struct {
	Worker  uuid.UUID
	Attempt int
}

// InsertJobDedup inserts a queued job; existing=true returns the id of the job already holding the dedup key.
func InsertJobDedup(ctx context.Context, q Q, j NewJob) (id uuid.UUID, existing bool, err error) {
	err = q.QueryRow(ctx, `INSERT INTO jobs (id, dedup_key, type, status, backend_type, required_hardware, max_runtime_ms, job_spec, job_spec_schema_version, created_by)
		VALUES ($1,$2,$3,'queued',$4,$5,$6,$7::jsonb,$8,$9) ON CONFLICT (dedup_key) DO NOTHING RETURNING id`,
		j.ID, j.DedupKey, j.Type, j.BackendType, j.Hardware, j.MaxRuntimeMs, string(j.Spec), j.SpecVersion, j.CreatedBy).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	if mapNoRows(err) != ErrNotFound {
		return uuid.Nil, false, err
	}
	err = q.QueryRow(ctx, `SELECT id FROM jobs WHERE dedup_key=$1`, j.DedupKey).Scan(&id)
	return id, true, err
}

// LockAdmission serialises admission decisions per backend (transaction-scoped; pooler-safe).
func LockAdmission(ctx context.Context, q Q, backend string) error {
	_, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "admission:"+backend)
	return err
}

// CountActive counts queued+running jobs of a backend.
func CountActive(ctx context.Context, q Q, backend string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE backend_type=$1 AND status IN ('queued','running')`, backend).Scan(&n)
	return n, err
}

// GetJob returns the user-facing projection.
func GetJob(ctx context.Context, q Q, id uuid.UUID) (Job, error) {
	var j Job
	err := q.QueryRow(ctx, `SELECT id, type, status, backend_type, attempt, error_code, created_at, updated_at FROM jobs WHERE id=$1`, id).
		Scan(&j.ID, &j.Type, &j.Status, &j.BackendType, &j.Attempt, &j.ErrorCode, &j.CreatedAt, &j.UpdatedAt)
	return j, mapNoRows(err)
}

// ListJobs pages jobs newest first.
func ListJobs(ctx context.Context, q Q, after *Cursor, limit int) ([]Job, error) {
	rows, err := q.Query(ctx, `SELECT id, type, status, backend_type, attempt, error_code, created_at, updated_at FROM jobs
		WHERE ($1::timestamptz IS NULL OR (created_at, id) < ($1::timestamptz, $2::uuid))
		ORDER BY created_at DESC, id DESC LIMIT $3`, after.T(), after.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.ID, &j.Type, &j.Status, &j.BackendType, &j.Attempt, &j.ErrorCode, &j.CreatedAt, &j.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Patch carries the optional columns a transition may set. Nil leaves a column unchanged.
type Patch struct {
	Worker    *uuid.UUID // set on queued→running
	Result    []byte
	ErrorCode *string
	ErrorMsg  *string
}

// Transition is the single status-changing UPDATE (SEC-DB-05). It checks the state machine in Go,
// then applies a conditional UPDATE; with a fence it also matches lease owner and attempt in the
// same predicate. Zero rows → ErrStale. Raw `SET status` elsewhere is forbidden by a static gate.
func Transition(ctx context.Context, q Q, id uuid.UUID, from, to queue.Status, fence *Fence, p Patch) error {
	if !queue.CanTransition(from, to) {
		return ErrConflict
	}
	var fw *uuid.UUID
	var fa *int
	if fence != nil {
		fw, fa = &fence.Worker, &fence.Attempt
	}
	var res *string
	if p.Result != nil {
		s := string(p.Result)
		res = &s
	}
	tag, err := q.Exec(ctx, `UPDATE jobs SET status=$2::text, updated_at=now(),
		lease_owner = CASE WHEN $2::text='running' THEN $6::uuid WHEN $2::text='queued' THEN NULL::uuid ELSE lease_owner END,
		retry_count = CASE WHEN $2::text='queued' AND $3::text='stale' THEN retry_count+1 ELSE retry_count END,
		attempt = CASE WHEN $2::text='running' THEN attempt+1 ELSE attempt END,
		started_at = CASE WHEN $2::text='running' THEN now() ELSE started_at END, -- per attempt: max runtime restarts on retry
		last_receipt_at = CASE WHEN $2::text='running' THEN now() ELSE last_receipt_at END,
		result = COALESCE($7::jsonb, result), error_code = COALESCE($8::text, error_code), error_message = COALESCE($9::text, error_message)
		WHERE id=$1 AND status=$3::text AND ($4::uuid IS NULL OR (lease_owner=$4::uuid AND attempt=$5::int))`,
		id, string(to), string(from), fw, fa, p.Worker, res, p.ErrorCode, p.ErrorMsg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrStale
	}
	return nil
}

// ClaimNext locks the oldest eligible queued job (SKIP LOCKED) and moves it to running with a new attempt.
func ClaimNext(ctx context.Context, q Q, worker uuid.UUID, backend string, cuda bool) (*ClaimedJob, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM jobs WHERE status='queued' AND backend_type=$1 AND (required_hardware='cpu' OR $2::boolean)
		ORDER BY created_at, id FOR UPDATE SKIP LOCKED LIMIT 1`, backend, cuda).Scan(&id)
	if err != nil {
		if e := mapNoRows(err); e == ErrNotFound {
			return nil, nil
		}
		return nil, err
	}
	if err := Transition(ctx, q, id, queue.Queued, queue.Running, nil, Patch{Worker: &worker}); err != nil {
		return nil, err
	}
	var c ClaimedJob
	var spec string
	err = q.QueryRow(ctx, `SELECT id, attempt, type, required_hardware, job_spec::text, job_spec_schema_version, max_runtime_ms, checkpoint_uri, checkpoint_checksum
		FROM jobs WHERE id=$1`, id).Scan(&c.ID, &c.Attempt, &c.Type, &c.Hardware, &spec, &c.SpecVersion, &c.MaxRuntimeMs, &c.CheckpointKey, &c.CheckpointChecksum)
	c.Spec = []byte(spec)
	return &c, err
}

// LockFencedJob selects and row-locks a job only if the full fence matches (one predicate).
func LockFencedJob(ctx context.Context, q Q, id uuid.UUID, f Fence) (jobType string, spec []byte, err error) {
	var s string
	err = q.QueryRow(ctx, `SELECT type, job_spec::text FROM jobs WHERE id=$1 AND status='running' AND lease_owner=$2 AND attempt=$3 FOR UPDATE`,
		id, f.Worker, f.Attempt).Scan(&jobType, &s)
	if e := mapNoRows(err); e == ErrNotFound {
		return "", nil, ErrStale
	}
	return jobType, []byte(s), err
}

// Heartbeat refreshes control-plane receipt time under the full fence.
func Heartbeat(ctx context.Context, q Q, id uuid.UUID, f Fence) error {
	tag, err := q.Exec(ctx, `UPDATE jobs SET last_receipt_at=now(), updated_at=now()
		WHERE id=$1 AND status='running' AND lease_owner=$2 AND attempt=$3`, id, f.Worker, f.Attempt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrStale
	}
	return nil
}

// StaleReason classifies why a fence did not match, for internal audit only (never returned).
func StaleReason(ctx context.Context, q Q, id uuid.UUID, f Fence) string {
	var status string
	var owner *uuid.UUID
	var attempt int
	if err := q.QueryRow(ctx, `SELECT status, lease_owner, attempt FROM jobs WHERE id=$1`, id).Scan(&status, &owner, &attempt); err != nil {
		return "unknown_job"
	}
	switch {
	case status != "running":
		return "not_running:" + status
	case owner == nil || *owner != f.Worker:
		return "other_worker"
	case attempt != f.Attempt:
		return "wrong_attempt"
	}
	return "unknown"
}

// InsertArtifact registers an artifact; a duplicate uri is a conflict (SEC-ART-12).
func InsertArtifact(ctx context.Context, q Q, job uuid.UUID, kind, key, checksum string, size int64) error {
	_, err := q.Exec(ctx, `INSERT INTO artifacts (id, job_id, kind, uri, checksum, size_bytes) VALUES ($1,$2,$3,$4,$5,$6)`,
		uuid.New(), job, kind, key, checksum, size)
	if IsUnique(err) {
		return ErrConflict
	}
	return err
}

// InsertMetric stores one finite metric value.
func InsertMetric(ctx context.Context, q Q, job uuid.UUID, name string, v float64) error {
	_, err := q.Exec(ctx, `INSERT INTO metrics (id, job_id, name, value) VALUES ($1,$2,$3,$4)`, uuid.New(), job, name, v)
	return err
}

// ListMetrics returns a job's metrics.
func ListMetrics(ctx context.Context, q Q, job uuid.UUID) (map[string]float64, error) {
	rows, err := q.Query(ctx, `SELECT name, value FROM metrics WHERE job_id=$1`, job)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var n string
		var v float64
		if err := rows.Scan(&n, &v); err != nil {
			return nil, err
		}
		out[n] = v
	}
	return out, rows.Err()
}

// InsertExperiment links an experiment to its job.
func InsertExperiment(ctx context.Context, q Q, id, project, model, dsv, job, by uuid.UUID) error {
	_, err := q.Exec(ctx, `INSERT INTO experiments (id, project_id, model_id, dataset_version_id, job_id, created_by) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, project, model, dsv, job, by)
	return err
}

// ExperimentByJob finds the experiment for an existing (deduplicated) job.
func ExperimentByJob(ctx context.Context, q Q, job uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM experiments WHERE job_id=$1`, job).Scan(&id)
	return id, mapNoRows(err)
}

// Idempotency (SEC-API-08): the stored body hash is compared on replay.
type Idem struct {
	BodyHash []byte
	Resource uuid.UUID
}

// IdemGet looks up (user,key).
func IdemGet(ctx context.Context, q Q, user uuid.UUID, key string) (*Idem, error) {
	var i Idem
	err := q.QueryRow(ctx, `SELECT body_hash, resource_id FROM idempotency_keys WHERE user_id=$1 AND key=$2`, user, key).Scan(&i.BodyHash, &i.Resource)
	if e := mapNoRows(err); e == ErrNotFound {
		return nil, nil
	}
	return &i, err
}

// IdemPut records (user,key); a race on the same key surfaces as ErrConflict.
func IdemPut(ctx context.Context, q Q, user uuid.UUID, key string, hash []byte, rtype string, rid uuid.UUID) error {
	_, err := q.Exec(ctx, `INSERT INTO idempotency_keys (user_id, key, body_hash, resource_type, resource_id) VALUES ($1,$2,$3,$4,$5)`,
		user, key, hash, rtype, rid)
	if IsUnique(err) {
		return ErrConflict
	}
	return err
}

// JSONObject validates that b is a JSON object (used before jsonb inserts).
func JSONObject(b []byte) bool {
	var m map[string]json.RawMessage
	return json.Unmarshal(b, &m) == nil
}

// LockJobStatus row-locks a job and returns its status (used by user cancel).
func LockJobStatus(ctx context.Context, q Q, id uuid.UUID) (queue.Status, error) {
	var s string
	err := q.QueryRow(ctx, `SELECT status FROM jobs WHERE id=$1 FOR UPDATE`, id).Scan(&s)
	return queue.Status(s), mapNoRows(err)
}

// ExperimentJob resolves an experiment's job id.
func ExperimentJob(ctx context.Context, q Q, experiment uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT job_id FROM experiments WHERE id=$1`, experiment).Scan(&id)
	return id, mapNoRows(err)
}

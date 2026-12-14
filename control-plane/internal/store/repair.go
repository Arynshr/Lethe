package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"lethe/control-plane/internal/policy"
)

// Repair is the full repair_requests row. `Reason` is operator/admin-visible only; the API layer redacts it.
type Repair struct {
	ID                                                             uuid.UUID
	Type, Status, RequiredGuarantee                                string
	ProjectID, TargetModelID, BaseModelVersionID, RequestedBy      uuid.UUID
	BaseDatasetVersionID, RollbackTo, StrategyID, IDListArtifactID *uuid.UUID
	CandidateDatasetID, CandidateModelID, ApprovedBy               *uuid.UUID
	Guarantee, PathTaken, InfeasibleCode, Reason                   *string
	Unknown, AlreadyForgotten, Forgotten, Submitted                *int
	ApprovedAt                                                     *time.Time
	CreatedAt                                                      time.Time
	Justification, PrecheckOutcome, AttemptKey                     *string
	BackdoorProbe, StrategyParams                                  json.RawMessage
	RetryOf                                                        *uuid.UUID
	AttemptNo                                                      int

	DriftEventID *uuid.UUID // set only for system-created drift repairs (insert-only; not part of repairCols)
}

const repairCols = `id, type, status, required_guarantee, project_id, target_model_id, base_model_version_id, requested_by,
	base_dataset_version_id, rollback_to_version_id, strategy_id, id_list_artifact_id,
	candidate_dataset_version_id, candidate_model_version_id, approved_by,
	guarantee, path_taken, infeasible_code, reason, unknown_count, already_forgotten_count, forgotten_count, submitted_count, approved_at, created_at,
	justification_category, backdoor_probe, strategy_params, retry_of_repair_id, attempt_no, attempt_key, precheck_outcome`

func scanRepair(row interface{ Scan(...any) error }) (Repair, error) {
	var r Repair
	err := row.Scan(&r.ID, &r.Type, &r.Status, &r.RequiredGuarantee, &r.ProjectID, &r.TargetModelID, &r.BaseModelVersionID, &r.RequestedBy,
		&r.BaseDatasetVersionID, &r.RollbackTo, &r.StrategyID, &r.IDListArtifactID,
		&r.CandidateDatasetID, &r.CandidateModelID, &r.ApprovedBy,
		&r.Guarantee, &r.PathTaken, &r.InfeasibleCode, &r.Reason, &r.Unknown, &r.AlreadyForgotten, &r.Forgotten, &r.Submitted, &r.ApprovedAt, &r.CreatedAt,
		&r.Justification, &r.BackdoorProbe, &r.StrategyParams, &r.RetryOf, &r.AttemptNo, &r.AttemptKey, &r.PrecheckOutcome)
	return r, mapNoRows(err)
}

// InsertRepair creates a repair. The partial unique index allows one live repair per model → ErrConflict.
func InsertRepair(ctx context.Context, q Q, r Repair) error {
	_, err := q.Exec(ctx, `INSERT INTO repair_requests (id, type, status, required_guarantee, project_id, target_model_id, base_model_version_id,
		requested_by, base_dataset_version_id, rollback_to_version_id, strategy_id, id_list_artifact_id, reason, submitted_count, drift_event_id,
		justification_category, backdoor_probe, strategy_params, retry_of_repair_id, attempt_no, attempt_key)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17::jsonb,$18::jsonb,$19,$20,$21)`,
		r.ID, r.Type, r.Status, r.RequiredGuarantee, r.ProjectID, r.TargetModelID, r.BaseModelVersionID, r.RequestedBy,
		r.BaseDatasetVersionID, r.RollbackTo, r.StrategyID, r.IDListArtifactID, r.Reason, r.Submitted, r.DriftEventID,
		r.Justification, nullableJSON(r.BackdoorProbe), nullableJSON(r.StrategyParams), r.RetryOf, attemptNo(r.AttemptNo), r.AttemptKey)
	if IsUnique(err) {
		return ErrConflict
	}
	return err
}

func nullableJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

func attemptNo(value int) int {
	if value == 0 {
		return 1
	}
	return value
}

// GetRepair loads a repair.
func GetRepair(ctx context.Context, q Q, id uuid.UUID) (Repair, error) {
	return scanRepair(q.QueryRow(ctx, `SELECT `+repairCols+` FROM repair_requests WHERE id=$1`, id))
}

// LockRepair row-locks a repair for a lifecycle step (lock order: repair → model → dataset).
func LockRepair(ctx context.Context, q Q, id uuid.UUID) (Repair, error) {
	return scanRepair(q.QueryRow(ctx, `SELECT `+repairCols+` FROM repair_requests WHERE id=$1 FOR UPDATE`, id))
}

// AttemptChainState locks the chain root and returns the next bounded semantic attempt number.
func AttemptChainState(ctx context.Context, q Q, source uuid.UUID) (Repair, uuid.UUID, int, error) {
	r, err := LockRepair(ctx, q, source)
	if err != nil {
		return Repair{}, uuid.Nil, 0, err
	}
	root := r.ID
	if r.RetryOf != nil {
		root = *r.RetryOf
	}
	if root != r.ID {
		if _, err := LockRepair(ctx, q, root); err != nil {
			return Repair{}, uuid.Nil, 0, err
		}
	}
	var maxAttempt int
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(attempt_no),0) FROM repair_requests
		WHERE id=$1 OR retry_of_repair_id=$1`, root).Scan(&maxAttempt); err != nil {
		return Repair{}, uuid.Nil, 0, err
	}
	return r, root, maxAttempt + 1, nil
}

func AttemptKeyExists(ctx context.Context, q Q, key string) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM repair_requests WHERE attempt_key=$1)`, key).Scan(&exists)
	return exists, err
}

// ListRepairs pages newest first.
func ListRepairs(ctx context.Context, q Q, after *Cursor, limit int, status string) ([]Repair, error) {
	rows, err := q.Query(ctx, `SELECT `+repairCols+` FROM repair_requests
		WHERE ($1::timestamptz IS NULL OR (created_at, id) < ($1::timestamptz, $2::uuid))
		AND ($3::text = '' OR status = $3)
		ORDER BY created_at DESC, id DESC LIMIT $4`, after.T(), after.ID(), status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Repair
	for rows.Next() {
		r, err := scanRepair(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RepairPatch carries the optional columns a transition may set; nil leaves a column unchanged.
type RepairPatch struct {
	Guarantee, PathTaken, InfeasibleCode, PrecheckOutcome    *string
	Unknown, AlreadyForgotten, Forgotten                     *int
	StrategyID, CandidateDataset, CandidateModel, ApprovedBy *uuid.UUID
}

// TransitionRepair is the single status-changing UPDATE for repair_requests (SEC-DB-05). It checks the lifecycle
// table, then applies a conditional UPDATE on the expected current status; a loser of a race gets ErrConflict.
// A DB CHECK (no_self_approval) backs the handler-level separation of duties.
func TransitionRepair(ctx context.Context, q Q, id uuid.UUID, from, to string, p RepairPatch) error {
	if !policy.CanRepair(from, to) {
		return ErrConflict
	}
	tag, err := q.Exec(ctx, `UPDATE repair_requests SET status=$3::text,
		guarantee=COALESCE($4::text, guarantee), path_taken=COALESCE($5::text, path_taken), infeasible_code=COALESCE($6::text, infeasible_code),
		unknown_count=COALESCE($7::int, unknown_count), already_forgotten_count=COALESCE($8::int, already_forgotten_count),
		forgotten_count=COALESCE($9::int, forgotten_count), strategy_id=COALESCE($10::uuid, strategy_id),
		candidate_dataset_version_id=COALESCE($11::uuid, candidate_dataset_version_id),
		candidate_model_version_id=COALESCE($12::uuid, candidate_model_version_id),
		approved_by=COALESCE($13::uuid, approved_by),
		approved_at=CASE WHEN $13::uuid IS NOT NULL THEN now() ELSE approved_at END,
		precheck_outcome=COALESCE($14::text, precheck_outcome)
		WHERE id=$1 AND status=$2::text`,
		id, from, to, p.Guarantee, p.PathTaken, p.InfeasibleCode, p.Unknown, p.AlreadyForgotten, p.Forgotten,
		p.StrategyID, p.CandidateDataset, p.CandidateModel, p.ApprovedBy, p.PrecheckOutcome)
	if err != nil {
		if IsCheck(err) {
			return ErrConflict
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// RepairOfJob finds the repair a job belongs to and row-locks it; ErrNotFound when the job has none.
func RepairOfJob(ctx context.Context, q Q, job uuid.UUID) (Repair, error) {
	return scanRepair(q.QueryRow(ctx, `SELECT `+repairCols+` FROM repair_requests
		WHERE id=(SELECT repair_request_id FROM jobs WHERE id=$1) FOR UPDATE`, job))
}

// EndRepairForJob moves a repair to `to` (failed/infeasible) when its job ended without a usable result. Repairs that are
// not in a job-driven state (or have no repair) are left alone, so callers may invoke it for every ended job.
func EndRepairForJob(ctx context.Context, q Q, job uuid.UUID, to string, code *string) (*Repair, error) {
	r, err := RepairOfJob(ctx, q, job)
	if err == ErrNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	switch r.Status {
	case policy.StStrategySelected, policy.StRunning, policy.StEvaluating:
	default:
		return nil, nil
	}
	if err := TransitionRepair(ctx, q, r.ID, r.Status, to, RepairPatch{InfeasibleCode: code}); err != nil {
		return nil, err
	}
	r.Status = to
	return &r, nil
}

// SetJobRepair links a freshly queued job to its repair (not a status change).
func SetJobRepair(ctx context.Context, q Q, job, repair uuid.UUID) error {
	_, err := q.Exec(ctx, `UPDATE jobs SET repair_request_id=$2 WHERE id=$1 AND status='queued'`, job, repair)
	return err
}

// RepairIDByJob returns the existing repair for a deduplicated job.
func RepairIDByJob(ctx context.Context, q Q, job uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT repair_request_id FROM jobs WHERE id=$1 AND repair_request_id IS NOT NULL`, job).Scan(&id)
	return id, mapNoRows(err)
}

// ActiveJobsOfRepair lists a repair's queued or running jobs (for cancel).
func ActiveJobsOfRepair(ctx context.Context, q Q, repair uuid.UUID) ([]uuid.UUID, error) {
	rows, err := q.Query(ctx, `SELECT id FROM jobs WHERE repair_request_id=$1 AND status IN ('queued','running') ORDER BY id`, repair)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// JobBackend returns a job's backend label (chained evaluation runs on the same backend).
func JobBackend(ctx context.Context, q Q, job uuid.UUID) (string, error) {
	var b string
	err := q.QueryRow(ctx, `SELECT backend_type FROM jobs WHERE id=$1`, job).Scan(&b)
	return b, mapNoRows(err)
}

// JobCreatedBy returns the immutable requester used for chained platform jobs.
func JobCreatedBy(ctx context.Context, q Q, job uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT created_by FROM jobs WHERE id=$1`, job).Scan(&id)
	return id, mapNoRows(err)
}

// InitialPromotionReady requires a validated dataset and a succeeded frozen baseline evaluation.
func InitialPromotionReady(ctx context.Context, q Q, version uuid.UUID) (bool, error) {
	var ready bool
	err := q.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM model_versions mv
		JOIN dataset_versions dv ON dv.id=mv.trained_on_dataset_version_id
		JOIN jobs j ON j.type='evaluate' AND j.status='succeeded'
		WHERE mv.id=$1 AND dv.validation_status='valid'
		  AND j.job_spec->>'evaluation_kind'='baseline'
		  AND j.job_spec->>'model_version_id'=$1::text
	)`, version).Scan(&ready)
	return ready, err
}

// JobStrategy returns the strategy a job runs.
func JobStrategy(ctx context.Context, q Q, job uuid.UUID) (StrategyInfo, error) {
	var id *uuid.UUID
	if err := q.QueryRow(ctx, `SELECT strategy_id FROM jobs WHERE id=$1`, job).Scan(&id); err != nil {
		return StrategyInfo{}, mapNoRows(err)
	}
	if id == nil {
		return StrategyInfo{}, ErrNotFound
	}
	return GetStrategy(ctx, q, *id)
}

// SetJobSpec replaces the spec of a running job (used once, by /plan, to add server-allocated slots).
func SetJobSpec(ctx context.Context, q Q, job uuid.UUID, spec []byte) error {
	tag, err := q.Exec(ctx, `UPDATE jobs SET job_spec=$2::jsonb WHERE id=$1 AND status='running'`, job, string(spec))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrStale
	}
	return nil
}

// InsertArtifactWithID registers an artifact under a caller-chosen id (the repair references the id_list artifact).
func InsertArtifactWithID(ctx context.Context, q Q, id, job uuid.UUID, kind, key, checksum string, size int64) error {
	_, err := q.Exec(ctx, `INSERT INTO artifacts (id, job_id, kind, uri, checksum, size_bytes) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, job, kind, key, checksum, size)
	if IsUnique(err) {
		return ErrConflict
	}
	return err
}

// ArtifactRefByID resolves an artifact's internal key and checksum (worker payloads only).
func ArtifactRefByID(ctx context.Context, q Q, id uuid.UUID) (key, checksum string, err error) {
	err = q.QueryRow(ctx, `SELECT uri, checksum FROM artifacts WHERE id=$1`, id).Scan(&key, &checksum)
	return key, checksum, mapNoRows(err)
}

// RepairMetrics returns the evaluation metrics recorded by the repair's evaluate job.
func RepairMetrics(ctx context.Context, q Q, repair uuid.UUID) (map[string]float64, error) {
	rows, err := q.Query(ctx, `SELECT m.name, m.value FROM metrics m JOIN jobs j ON j.id=m.job_id
		WHERE j.repair_request_id=$1 AND j.type='evaluate'`, repair)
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

func RepairMetricsByKind(ctx context.Context, q Q, repair uuid.UUID, kind string) (map[string]float64, error) {
	rows, err := q.Query(ctx, `SELECT m.name, m.value FROM metrics m JOIN jobs j ON j.id=m.job_id
		WHERE j.repair_request_id=$1 AND j.type='evaluate' AND j.job_spec->>'evaluation_kind'=$2`, repair, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var name string
		var value float64
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, rows.Err()
}

func RepairChain(ctx context.Context, q Q, id uuid.UUID) ([]Repair, error) {
	r, err := GetRepair(ctx, q, id)
	if err != nil {
		return nil, err
	}
	root := r.ID
	if r.RetryOf != nil {
		root = *r.RetryOf
	}
	rows, err := q.Query(ctx, `SELECT `+repairCols+` FROM repair_requests
		WHERE id=$1 OR retry_of_repair_id=$1 ORDER BY attempt_no, created_at, id`, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Repair
	for rows.Next() {
		item, err := scanRepair(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func StrategyIdentity(ctx context.Context, q Q, id uuid.UUID) (string, string, error) {
	var name, version string
	err := q.QueryRow(ctx, `SELECT name, version FROM unlearning_strategies WHERE id=$1`, id).Scan(&name, &version)
	return name, version, mapNoRows(err)
}

func RepairEvaluationProfile(ctx context.Context, q Q, repair uuid.UUID) (json.RawMessage, int, error) {
	var raw string
	var seed int
	err := q.QueryRow(ctx, `SELECT COALESCE(job_spec->'profile','{}'::jsonb)::text, COALESCE((job_spec->>'seed')::int,0)
		FROM jobs WHERE repair_request_id=$1 AND type='evaluate' AND job_spec->>'evaluation_kind' IN ('candidate','influence_precheck')
		ORDER BY CASE job_spec->>'evaluation_kind' WHEN 'candidate' THEN 0 ELSE 1 END LIMIT 1`, repair).Scan(&raw, &seed)
	return json.RawMessage(raw), seed, mapNoRows(err)
}

// --- lineage ---

// ModelBase is the locked current state of a model, joined with its current version.
type ModelBase struct {
	CurrentVersionID, TrainedOnDatasetVersionID *uuid.UUID
	AppliedForgetSeq                            *int
}

// LockModelBase row-locks the model (scoped to the project in SQL, SEC-AUTHZ-05) and returns its current version facts.
func LockModelBase(ctx context.Context, q Q, model, project uuid.UUID) (ModelBase, error) {
	var b ModelBase
	err := q.QueryRow(ctx, `SELECT m.current_version_id, mv.trained_on_dataset_version_id, mv.applied_forget_seq
		FROM models m LEFT JOIN model_versions mv ON mv.id=m.current_version_id
		WHERE m.id=$1 AND m.project_id=$2 FOR UPDATE OF m`, model, project).
		Scan(&b.CurrentVersionID, &b.TrainedOnDatasetVersionID, &b.AppliedForgetSeq)
	return b, mapNoRows(err)
}

// ModelCurrentVersion reads a model's current version without locking (pre-checks only; the approval transaction
// re-reads it under lock).
func ModelCurrentVersion(ctx context.Context, q Q, model uuid.UUID) (*uuid.UUID, error) {
	var cur *uuid.UUID
	err := q.QueryRow(ctx, `SELECT current_version_id FROM models WHERE id=$1`, model).Scan(&cur)
	return cur, mapNoRows(err)
}

// DatasetHeadID reads a dataset's head version without locking (pre-checks only).
func DatasetHeadID(ctx context.Context, q Q, dataset uuid.UUID) (*uuid.UUID, error) {
	var head *uuid.UUID
	err := q.QueryRow(ctx, `SELECT head_version_id FROM datasets WHERE id=$1`, dataset).Scan(&head)
	return head, mapNoRows(err)
}

// LockModelCurrent row-locks a model by id and returns its current version id (approval).
func LockModelCurrent(ctx context.Context, q Q, model uuid.UUID) (*uuid.UUID, error) {
	var cur *uuid.UUID
	err := q.QueryRow(ctx, `SELECT current_version_id FROM models WHERE id=$1 FOR UPDATE`, model).Scan(&cur)
	return cur, mapNoRows(err)
}

// DatasetVersionFull carries internal keys; it never reaches a response DTO.
type DatasetVersionFull struct {
	ID, DatasetID               uuid.UUID
	Status                      string
	Key, Checksum               string
	SizeBytes                   int64
	ForgetSeq                   int
	ExclusionKey, ExclusionHash *string
}

// GetDatasetVersionFull loads a dataset version including internal keys.
func GetDatasetVersionFull(ctx context.Context, q Q, id uuid.UUID) (DatasetVersionFull, error) {
	var v DatasetVersionFull
	err := q.QueryRow(ctx, `SELECT id, dataset_id, status, uri, checksum, size_bytes, forget_seq, exclusion_uri, exclusion_checksum
		FROM dataset_versions WHERE id=$1`, id).
		Scan(&v.ID, &v.DatasetID, &v.Status, &v.Key, &v.Checksum, &v.SizeBytes, &v.ForgetSeq, &v.ExclusionKey, &v.ExclusionHash)
	return v, mapNoRows(err)
}

// LockDatasetHead row-locks a dataset and returns its head version id.
func LockDatasetHead(ctx context.Context, q Q, dataset uuid.UUID) (*uuid.UUID, error) {
	var head *uuid.UUID
	err := q.QueryRow(ctx, `SELECT head_version_id FROM datasets WHERE id=$1 FOR UPDATE`, dataset).Scan(&head)
	return head, mapNoRows(err)
}

// HeadForgetSeq returns the forget_seq of a dataset's head version (nil when there is none).
func HeadForgetSeq(ctx context.Context, q Q, dataset uuid.UUID) (*int, error) {
	var seq *int
	err := q.QueryRow(ctx, `SELECT v.forget_seq FROM datasets d JOIN dataset_versions v ON v.id=d.head_version_id WHERE d.id=$1`, dataset).Scan(&seq)
	return seq, mapNoRows(err)
}

// ModelVersionFull carries the internal key; it never reaches a response DTO.
type ModelVersionFull struct {
	ID, ModelID      uuid.UUID
	Status           string
	AppliedForgetSeq int
	Key, Checksum    *string
	TrainedOn        *uuid.UUID
}

// GetModelVersionFull loads a model version including internal keys.
func GetModelVersionFull(ctx context.Context, q Q, id uuid.UUID) (ModelVersionFull, error) {
	var v ModelVersionFull
	err := q.QueryRow(ctx, `SELECT id, model_id, status, applied_forget_seq, uri, checksum, trained_on_dataset_version_id FROM model_versions WHERE id=$1`, id).
		Scan(&v.ID, &v.ModelID, &v.Status, &v.AppliedForgetSeq, &v.Key, &v.Checksum, &v.TrainedOn)
	return v, mapNoRows(err)
}

// InsertCandidateDatasetVersion appends a derived candidate (same data object under its own key, cumulative exclusion list).
func InsertCandidateDatasetVersion(ctx context.Context, q Q, id, dataset uuid.UUID, parent DatasetVersionFull, key string, exclKey, exclChecksum string) error {
	// Serialize sibling version numbers under the dataset row lock.
	if err := q.QueryRow(ctx, `SELECT 1 FROM datasets WHERE id=$1 FOR UPDATE`, dataset).Scan(new(int)); err != nil {
		return mapNoRows(err)
	}
	var no int
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(version_no),0)+1 FROM dataset_versions WHERE dataset_id=$1`, dataset).Scan(&no); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `INSERT INTO dataset_versions (id, dataset_id, version_no, parent_version_id, status, uri, checksum, size_bytes, forget_seq, exclusion_uri, exclusion_checksum)
		VALUES ($1,$2,$3,$4,'candidate',$5,$6,$7,$8,$9,$10)`, id, dataset, no, parent.ID, key, parent.Checksum, parent.SizeBytes, parent.ForgetSeq+1, exclKey, exclChecksum)
	if IsUnique(err) {
		return ErrConflict
	}
	return err
}

// InsertCandidateModelVersion appends a candidate model version; it becomes current only through approval (SEC-DATA-07).
func InsertCandidateModelVersion(ctx context.Context, q Q, id, model, parent, trainedOn uuid.UUID, seq int, guarantee, path, key, checksum string) error {
	// OnValidate already locks model before dataset; retain that order for sibling attempts.
	if err := q.QueryRow(ctx, `SELECT 1 FROM models WHERE id=$1 FOR UPDATE`, model).Scan(new(int)); err != nil {
		return mapNoRows(err)
	}
	var no int
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(version_no),0)+1 FROM model_versions WHERE model_id=$1`, model).Scan(&no); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `INSERT INTO model_versions (id, model_id, version_no, parent_model_version_id, trained_on_dataset_version_id, applied_forget_seq, status, guarantee, path_taken, uri, checksum)
		VALUES ($1,$2,$3,$4,$5,$6,'candidate',$7,$8,$9,$10)`, id, model, no, parent, trainedOn, seq, guarantee, path, key, checksum)
	if IsUnique(err) {
		return ErrConflict
	}
	return err
}

// EstablishCandidateGuarantee records a measured guarantee on a candidate model version (ADR-0014). It is one-way
// (approximate -> exact), candidate-only and conditional, so it can never downgrade, touch a promoted version or run
// twice; any other state is a conflict and aborts the surrounding transaction.
func EstablishCandidateGuarantee(ctx context.Context, q Q, id uuid.UUID) error {
	tag, err := q.Exec(ctx, `UPDATE model_versions SET guarantee='exact' WHERE id=$1 AND status='candidate' AND guarantee='approximate'`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

// SetModelVersionStatus is a conditional version-status change (never `current`; see PromoteModelVersion).
func SetModelVersionStatus(ctx context.Context, q Q, id uuid.UUID, from, to string) error {
	tag, err := q.Exec(ctx, `UPDATE model_versions SET status=$3::text WHERE id=$1 AND status=$2::text AND $3::text <> 'current'`, id, from, to)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// PromoteModelVersion makes `version` current (from `from`), superseding the old current, in the caller's transaction.
// The model row must already be locked. The partial unique index guarantees a single current version.
func PromoteModelVersion(ctx context.Context, q Q, model, version uuid.UUID, from string) error {
	if _, err := q.Exec(ctx, `UPDATE model_versions SET status='superseded' WHERE model_id=$1 AND status='current'`, model); err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `UPDATE model_versions SET status='current' WHERE id=$1 AND model_id=$2 AND status=$3::text`, version, model, from)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	_, err = q.Exec(ctx, `UPDATE models SET current_version_id=$2 WHERE id=$1`, model, version)
	return err
}

// PromoteDatasetCandidate makes a candidate dataset version the head and supersedes the old head. The dataset row must be locked.
func PromoteDatasetCandidate(ctx context.Context, q Q, dataset, candidate uuid.UUID) error {
	if _, err := q.Exec(ctx, `UPDATE dataset_versions SET status='superseded' WHERE dataset_id=$1 AND status='head'`, dataset); err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `UPDATE dataset_versions SET status='head' WHERE id=$1 AND dataset_id=$2 AND status='candidate'`, candidate, dataset)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	_, err = q.Exec(ctx, `UPDATE datasets SET head_version_id=$2 WHERE id=$1`, dataset, candidate)
	return err
}

// DiscardCandidates rejects a repair's candidate versions without changing an accepted sibling (SEC-DATA-07).
func DiscardCandidates(ctx context.Context, q Q, r Repair) error {
	if r.CandidateModelID != nil {
		if _, err := q.Exec(ctx, `UPDATE model_versions SET status='rejected' WHERE id=$1 AND status IN ('candidate','pending_approval')`, *r.CandidateModelID); err != nil {
			return err
		}
	}
	if r.CandidateDatasetID != nil {
		if _, err := q.Exec(ctx, `UPDATE dataset_versions SET status='rejected' WHERE id=$1 AND status='candidate'`, *r.CandidateDatasetID); err != nil {
			return err
		}
	}
	return nil
}

// ModelVersionCreator returns the user who submitted the train job that produced a model version (promoter ≠ creator).
func ModelVersionCreator(ctx context.Context, q Q, version uuid.UUID) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT j.created_by FROM model_versions mv JOIN artifacts a ON a.uri=mv.uri JOIN jobs j ON j.id=a.job_id
		WHERE mv.id=$1`, version).Scan(&id)
	return id, mapNoRows(err)
}

// EnabledStrategies lists enabled strategies with their manifest-declared exactness.
func EnabledStrategies(ctx context.Context, q Q) ([]StrategyInfo, error) {
	rows, err := q.Query(ctx, `SELECT id, name, version, enabled, COALESCE(manifest->>'min_hardware','cpu'), (manifest->'job_spec_schema')::text,
		COALESCE((manifest->>'exact_unlearning')::boolean,false), COALESCE(manifest->'compatible_templates','[]'::jsonb)::text,
		COALESCE(manifest->'compatible_training_modes','[]'::jsonb)::text, COALESCE((manifest->>'max_parameter_count')::int,0)
		FROM unlearning_strategies WHERE enabled ORDER BY name, version LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StrategyInfo
	for rows.Next() {
		var s StrategyInfo
		var schema, templates, modes string
		if err := rows.Scan(&s.ID, &s.Name, &s.Version, &s.Enabled, &s.MinHardware, &schema, &s.Exact, &templates, &modes, &s.MaxParameters); err != nil {
			return nil, err
		}
		s.Schema = []byte(schema)
		if json.Unmarshal([]byte(templates), &s.Templates) != nil || json.Unmarshal([]byte(modes), &s.Modes) != nil {
			return nil, ErrConflict
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

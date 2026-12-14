// Package audit writes append-only audit rows in the caller's transaction (SEC-LOG-05) with
// per-action metadata key allowlists (SEC-LOG-07) and aggregation of security events (SEC-LOG-09).
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"lethe/control-plane/internal/store"
)

// Action names. Wording must never imply physical erasure (SEC-DATA-08); a lint test enforces it.
const (
	LoginSuccess       = "login_success"
	LoginFailure       = "login_failure"
	UserCreate         = "user_create"
	WorkerCreate       = "worker_create"
	WorkerRevoke       = "worker_revoke"
	WorkerRotate       = "worker_rotate"
	DatasetUpload      = "dataset_upload"
	TrainSubmit        = "train_submit"
	JobComplete        = "job_complete"
	JobFail            = "job_fail"
	JobCancel          = "job_cancel"
	StaleAttempt       = "stale_attempt_rejected"
	RevokedTokenUse    = "revoked_token_use"
	InvalidResult      = "invalid_result"
	BootstrapAdmin     = "bootstrap_admin"
	RateLimitTrip      = "rate_limit_trip"
	AdmissionRejection = "admission_rejected"
	StrategyRegister   = "strategy_register"
	StrategyEnable     = "strategy_enable"
	StrategyDisable    = "strategy_disable"
	ManifestConflict   = "manifest_conflict"
	JobStale           = "job_stale"
	JobRetryQueued     = "job_retry_queued"
	MaxRuntimeKill     = "max_runtime_exceeded"

	// Phase 2: repair lifecycle. Wording never implies physical erasure (SEC-DATA-08): `forget_applied`.
	RepairCreate                 = "repair_create"
	RepairCancel                 = "repair_cancel"
	RepairApprove                = "repair_approve"
	RepairReject                 = "repair_reject"
	RepairInfeasible             = "repair_infeasible"
	RepairFailed                 = "repair_failed"
	RepairEvaluated              = "repair_evaluated"
	PlanDenied                   = "plan_denied"
	ForgetApplied                = "forget_applied"
	RollbackApplied              = "rollback_applied"
	ModelPromote                 = "model_promote"
	PolicyIndeterminate          = "policy_indeterminate"
	DatasetValidationCompleted   = "dataset_validation_completed"
	BaselineEvaluationCompleted  = "baseline_evaluation_completed"
	InfluencePrecheckCompleted   = "influence_precheck_completed"
	RepairAttemptCreated         = "repair_attempt_created"
	CandidateEvaluationCompleted = "candidate_evaluation_completed"
	GuaranteeEstablished         = "guarantee_established" // measured exactness (ADR-0014); basis is an enum

	// Phase 3: drift. Enums and booleans only.
	DriftSubmit   = "drift_submit"
	DriftDetected = "drift_detected"
)

// allowed maps each action to the only metadata keys it may carry. Never add free-form keys,
// sample IDs, reasons, emails or tokens.
var allowed = map[string][]string{
	LoginSuccess: {}, LoginFailure: {"count", "window_s"}, UserCreate: {"role"}, WorkerCreate: {"backend_type"},
	WorkerRevoke: {}, WorkerRotate: {}, DatasetUpload: {"size_bytes", "version_no"}, TrainSubmit: {"backend_type"},
	JobComplete: {"attempt", "artifacts"}, JobFail: {"attempt", "code"}, JobCancel: {"from"},
	StaleAttempt: {"reason", "attempt"}, RevokedTokenUse: {"count", "window_s"}, InvalidResult: {"attempt", "reason"},
	BootstrapAdmin: {}, RateLimitTrip: {"route", "count", "window_s"}, AdmissionRejection: {"backend_type"},
	StrategyRegister: {}, StrategyEnable: {}, StrategyDisable: {}, ManifestConflict: {},
	JobStale: {"attempt", "code"}, JobRetryQueued: {"attempt"}, MaxRuntimeKill: {"attempt"},
	// Counts and enums only: never sample IDs, reasons or emails (SEC-LOG-07, SEC-DATA-10).
	RepairCreate: {"type", "required_guarantee", "id_count", "backend_type"}, RepairCancel: {"from"}, RepairApprove: {"type"},
	RepairReject: {}, RepairInfeasible: {"code"}, RepairFailed: {"code"}, RepairEvaluated: {},
	PlanDenied: {"code", "attempt"}, ForgetApplied: {"guarantee", "path_taken", "forgotten", "unknown", "already_forgotten", "evidence_sha256"},
	RollbackApplied: {}, ModelPromote: {}, PolicyIndeterminate: {"reason"},
	DriftSubmit: {"backend_type"}, DriftDetected: {"triggered", "repair", "recommendation", "basis", "degraded"},
	DatasetValidationCompleted:  {"status", "row_count", "error_count"},
	BaselineEvaluationCompleted: {}, InfluencePrecheckCompleted: {"outcome"},
	RepairAttemptCreated: {"attempt_no"}, CandidateEvaluationCompleted: {}, GuaranteeEstablished: {"basis", "guarantee"},
}

// Actions lists every action name (for the wording lint).
func Actions() []string {
	out := make([]string, 0, len(allowed))
	for k := range allowed {
		out = append(out, k)
	}
	return out
}

// Entry is one audit row.
type Entry struct {
	Action       string
	Actor        *uuid.UUID
	ResourceType string
	ResourceID   *uuid.UUID
	Meta         map[string]any
}

// ErrBadAudit signals a programming error (unknown action or key); the state change aborts.
var ErrBadAudit = errors.New("audit entry rejected")

// Write inserts the row using the caller's transaction so audit failure aborts the change.
func Write(ctx context.Context, q store.Q, e Entry) error {
	keys, ok := allowed[e.Action]
	if !ok {
		return ErrBadAudit
	}
	meta := map[string]any{}
	for k, v := range e.Meta {
		found := false
		for _, a := range keys {
			if a == k {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: key not allowed for action", ErrBadAudit)
		}
		meta[k] = v
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return ErrBadAudit
	}
	_, err = q.Exec(ctx, `INSERT INTO audit_logs (id, actor_id, action, resource_type, resource_id, metadata) VALUES ($1,$2,$3,$4,$5,$6::jsonb)`,
		uuid.New(), e.Actor, e.Action, e.ResourceType, e.ResourceID, string(b))
	return err
}

// Row is a response-safe audit row.
type Row struct {
	ID           uuid.UUID
	Actor        *uuid.UUID
	Action       string
	ResourceType string
	ResourceID   *uuid.UUID
	Metadata     json.RawMessage
	CreatedAt    time.Time
}

// List pages audit rows newest first.
func List(ctx context.Context, q store.Q, after *store.Cursor, limit int) ([]Row, error) {
	rows, err := q.Query(ctx, `SELECT id, actor_id, action, resource_type, resource_id, COALESCE(metadata,'{}'::jsonb)::text, created_at FROM audit_logs
		WHERE ($1::timestamptz IS NULL OR (created_at, id) < ($1::timestamptz, $2::uuid))
		ORDER BY created_at DESC, id DESC LIMIT $3`, after.T(), after.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		var m string
		if err := rows.Scan(&r.ID, &r.Actor, &r.Action, &r.ResourceType, &r.ResourceID, &m, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Metadata = json.RawMessage(m)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Aggregator admits at most one security-event audit row per (action, source) per window so floods
// of invalid tokens or failed logins cannot bloat the table (SEC-LOG-09). Counts since the last
// admitted row are returned to the caller for inclusion in that row.
type Aggregator struct {
	mu     sync.Mutex
	window time.Duration
	now    func() time.Time
	last   map[string]time.Time
	count  map[string]int
	max    int
}

// NewAggregator builds an Aggregator with a bounded key set.
func NewAggregator(window time.Duration, now func() time.Time) *Aggregator {
	return &Aggregator{window: window, now: now, last: map[string]time.Time{}, count: map[string]int{}, max: 10000}
}

// Admit reports whether to write a row now and how many events it represents.
func (a *Aggregator) Admit(action, source string) (bool, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := action + "|" + source
	a.count[k]++
	t := a.now()
	if l, ok := a.last[k]; ok && t.Sub(l) < a.window {
		return false, 0
	}
	if len(a.last) >= a.max {
		for kk, l := range a.last {
			if t.Sub(l) >= a.window {
				delete(a.last, kk)
				delete(a.count, kk)
			}
		}
		if len(a.last) >= a.max {
			return false, 0
		}
	}
	a.last[k] = t
	n := a.count[k]
	a.count[k] = 0
	return true, n
}

// WindowSeconds returns the window length for audit metadata.
func (a *Aggregator) WindowSeconds() int { return int(a.window.Seconds()) }

package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SystemUserID is the non-authenticating system user that requests drift repairs (SEC-AUTH-10; see EnsureSystemUser).
func SystemUserID() uuid.UUID { return uuid.NameSpaceOID }

// DriftEventRow is one detector run plus the server-derived routing decision (ADR-0015). Accuracy and interval fields
// are aggregate numbers only (SEC-DATA-10); they are nil when the batch was unlabelled.
type DriftEventRow struct {
	ID, ModelID             uuid.UUID
	Detector                string
	Score, Threshold        float64
	Triggered               bool
	Recommendation, Basis   string
	Regression              bool
	BatchN                  *int
	CurrentAcc, RollbackAcc *float64
	DeltaCILow, DeltaCIHigh *float64
	BaselineAcc             *float64
	BaselineDegraded        *bool
}

// InsertDriftEvent records one detector run. The threshold stored is the server-owned alpha the verdict used.
func InsertDriftEvent(ctx context.Context, q Q, r DriftEventRow) error {
	_, err := q.Exec(ctx, `INSERT INTO drift_events (id, model_id, detector, score, threshold, triggered, recommendation, evidence_basis,
		regression, batch_n, current_accuracy, rollback_accuracy, delta_ci_low, delta_ci_high, baseline_accuracy, baseline_degraded)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		r.ID, r.ModelID, r.Detector, r.Score, r.Threshold, r.Triggered, r.Recommendation, r.Basis, r.Regression, r.BatchN,
		r.CurrentAcc, r.RollbackAcc, r.DeltaCILow, r.DeltaCIHigh, r.BaselineAcc, r.BaselineDegraded)
	return err
}

// DriftEventView is the allowlisted read projection: no batch contents, no storage keys, no job payloads.
type DriftEventView struct {
	ID, ModelID             uuid.UUID
	Detector                string
	Score, Threshold        float64
	Triggered               bool
	Recommendation, Basis   *string
	Regression              *bool
	BatchN                  *int
	CurrentAcc, RollbackAcc *float64
	DeltaCILow, DeltaCIHigh *float64
	BaselineAcc             *float64
	BaselineDegraded        *bool
	DetectedAt              time.Time
	RepairID                *uuid.UUID
}

// ListDriftEvents returns the newest events of a model the caller can see, scoped to the project in SQL (SEC-AUTHZ-05).
func ListDriftEvents(ctx context.Context, q Q, project, model uuid.UUID, cur *Cursor, limit int) ([]DriftEventView, error) {
	after := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	afterID := uuid.Max
	if cur != nil {
		after, afterID = cur.Ts, cur.Id
	}
	rows, err := q.Query(ctx, `SELECT e.id, e.model_id, e.detector, e.score, e.threshold, e.triggered, e.recommendation, e.evidence_basis,
		e.regression, e.batch_n, e.current_accuracy, e.rollback_accuracy, e.delta_ci_low, e.delta_ci_high, e.baseline_accuracy, e.baseline_degraded, e.detected_at,
		(SELECT r.id FROM repair_requests r WHERE r.drift_event_id=e.id LIMIT 1)
		FROM drift_events e JOIN models m ON m.id=e.model_id
		WHERE e.model_id=$1 AND m.project_id=$2 AND (e.detected_at, e.id) < ($3, $4)
		ORDER BY e.detected_at DESC, e.id DESC LIMIT $5`, model, project, after, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DriftEventView{}
	for rows.Next() {
		var v DriftEventView
		if err := rows.Scan(&v.ID, &v.ModelID, &v.Detector, &v.Score, &v.Threshold, &v.Triggered, &v.Recommendation, &v.Basis,
			&v.Regression, &v.BatchN, &v.CurrentAcc, &v.RollbackAcc, &v.DeltaCILow, &v.DeltaCIHigh, &v.BaselineAcc, &v.BaselineDegraded, &v.DetectedAt, &v.RepairID); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// OpenDriftRepair reports whether a live drift repair already exists for the model (one open repair per model).
func OpenDriftRepair(ctx context.Context, q Q, model uuid.UUID) (bool, error) {
	var open bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM repair_requests WHERE type='drift' AND target_model_id=$1
		AND status IN ('pending','strategy_selected','running','evaluating','pending_approval'))`, model).Scan(&open)
	return open, err
}

// SafeRollbackTarget returns the newest superseded version of the model whose applied forget sequence equals the
// dataset head's (SEC-DATA-06), or ErrNotFound when no version qualifies (the caller then creates no repair).
func SafeRollbackTarget(ctx context.Context, q Q, model uuid.UUID, headSeq int) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `SELECT id FROM model_versions WHERE model_id=$1 AND status='superseded' AND applied_forget_seq=$2
		ORDER BY version_no DESC LIMIT 1`, model, headSeq).Scan(&id)
	return id, mapNoRows(err)
}

// MetricCount is one aggregate sample for the loopback metrics listener: enum labels and a count only.
type MetricCount struct {
	Family, L1, L2 string
	N              int64
}

// MetricCounts computes gauges at scrape time (no in-process counters, no global state, no IDs).
func MetricCounts(ctx context.Context, q Q) ([]MetricCount, error) {
	var out []MetricCount
	for _, s := range []struct{ family, sql string }{
		{"lethe_jobs", `SELECT type, status, count(*) FROM jobs GROUP BY 1, 2`},
		{"lethe_repairs", `SELECT type, status, count(*) FROM repair_requests GROUP BY 1, 2`},
		{"lethe_drift_events", `SELECT CASE WHEN triggered THEN 'true' ELSE 'false' END, '', count(*) FROM drift_events GROUP BY 1`},
	} {
		rows, err := q.Query(ctx, s.sql)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			m := MetricCount{Family: s.family}
			if err := rows.Scan(&m.L1, &m.L2, &m.N); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// BaselineTestAccuracy returns the frozen baseline accuracy on the test split of a model version, from its newest
// succeeded baseline evaluation. ok is false when none exists (never an error: no baseline simply means no signal).
func BaselineTestAccuracy(ctx context.Context, q Q, version uuid.UUID) (acc float64, ok bool, err error) {
	err = q.QueryRow(ctx, `SELECT m.value FROM jobs j JOIN metrics m ON m.job_id=j.id
		WHERE j.type='evaluate' AND j.status='succeeded' AND j.job_spec->>'model_version_id'=$1::text
		  AND j.job_spec->>'evaluation_kind'='baseline' AND m.name='base.test.accuracy'
		ORDER BY j.created_at DESC, j.id DESC LIMIT 1`, version).Scan(&acc)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return acc, err == nil, err
}

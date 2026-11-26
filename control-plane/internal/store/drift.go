package store

import (
	"context"

	"github.com/google/uuid"
)

// SystemUserID is the non-authenticating system user that requests drift repairs (SEC-AUTH-10; see EnsureSystemUser).
func SystemUserID() uuid.UUID { return uuid.NameSpaceOID }

// InsertDriftEvent records one detector run. The threshold stored is the server-owned alpha the verdict used.
func InsertDriftEvent(ctx context.Context, q Q, id, model uuid.UUID, detector string, score, threshold float64, triggered bool) error {
	_, err := q.Exec(ctx, `INSERT INTO drift_events (id, model_id, detector, score, threshold, triggered) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, model, detector, score, threshold, triggered)
	return err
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

package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Evaluation is an allowlisted evaluation-history projection. Job specs and storage keys never leave the store.
type Evaluation struct {
	JobID        uuid.UUID
	Kind, Status string
	Metrics      map[string]float64
	CreatedAt    time.Time
}

// OriginatingTrainSpec resolves immutable training provenance without exposing the artifact key to an API caller.
func OriginatingTrainSpec(ctx context.Context, q Q, version uuid.UUID) (json.RawMessage, error) {
	var raw string
	err := q.QueryRow(ctx, `SELECT j.job_spec::text FROM model_versions mv
		JOIN artifacts a ON a.uri=mv.uri JOIN jobs j ON j.id=a.job_id AND j.type='train'
		WHERE mv.id=$1`, version).Scan(&raw)
	return json.RawMessage(raw), mapNoRows(err)
}

// ModelVersionEvaluations returns frozen platform evaluations for one model version.
func ModelVersionEvaluations(ctx context.Context, q Q, version uuid.UUID) ([]Evaluation, error) {
	if _, err := GetModelVersion(ctx, q, version); err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT id, COALESCE(job_spec->>'evaluation_kind','candidate'), status, created_at
		FROM jobs WHERE type='evaluate' AND job_spec->>'model_version_id'=$1::text ORDER BY created_at, id LIMIT 200`, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Evaluation
	for rows.Next() {
		var item Evaluation
		if err := rows.Scan(&item.JobID, &item.Kind, &item.Status, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.Metrics, err = ListMetrics(ctx, q, item.JobID)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

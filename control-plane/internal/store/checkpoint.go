package store

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

// CheckpointRef is a worker-reported checkpoint (key + sha256), validated by workerapi.
type CheckpointRef struct{ Key, Checksum string }

// SetCheckpoint records the latest checkpoint and refreshes receipt time under the fence (SEC-WRK-04).
func SetCheckpoint(ctx context.Context, q Q, id uuid.UUID, f Fence, key, checksum string) error {
	tag, err := q.Exec(ctx, `UPDATE jobs SET last_receipt_at=now(), updated_at=now(), checkpoint_uri=$4, checkpoint_checksum=$5
		WHERE id=$1 AND status='running' AND lease_owner=$2 AND attempt=$3`, id, f.Worker, f.Attempt, key, checksum)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrStale
	}
	return nil
}

// JobHasCheckpoint reports only existence; the key never leaves the control plane.
func JobHasCheckpoint(ctx context.Context, q Q, id uuid.UUID) (bool, error) {
	var has bool
	if err := q.QueryRow(ctx, `SELECT checkpoint_uri IS NOT NULL FROM jobs WHERE id=$1`, id).Scan(&has); err != nil {
		return false, mapNoRows(err)
	}
	return has, nil
}

// StrategyInfo is what job creation needs from a registered strategy.
type StrategyInfo struct {
	ID               uuid.UUID
	Name, Version    string
	MinHardware      string
	Enabled, Exact   bool
	Schema           []byte // job_spec_schema from the immutable manifest
	Templates, Modes []string
	MaxParameters    int
}

// GetStrategy loads a strategy by id.
func GetStrategy(ctx context.Context, q Q, id uuid.UUID) (StrategyInfo, error) {
	var s StrategyInfo
	var schema, templates, modes string
	err := q.QueryRow(ctx, `SELECT id, name, version, enabled, manifest->>'min_hardware', (manifest->'job_spec_schema')::text,
		COALESCE((manifest->>'exact_unlearning')::boolean,false), COALESCE(manifest->'compatible_templates','[]'::jsonb)::text,
		COALESCE(manifest->'compatible_training_modes','[]'::jsonb)::text, COALESCE((manifest->>'max_parameter_count')::int,0)
		FROM unlearning_strategies WHERE id=$1`, id).Scan(&s.ID, &s.Name, &s.Version, &s.Enabled, &s.MinHardware, &schema, &s.Exact,
		&templates, &modes, &s.MaxParameters)
	if err != nil {
		return StrategyInfo{}, mapNoRows(err)
	}
	s.Schema = []byte(schema)
	if json.Unmarshal([]byte(templates), &s.Templates) != nil || json.Unmarshal([]byte(modes), &s.Modes) != nil {
		return StrategyInfo{}, ErrConflict
	}
	return s, nil
}

// SetJobStrategy links a freshly queued job to its strategy (not a status change).
func SetJobStrategy(ctx context.Context, q Q, jobID, strategyID uuid.UUID) error {
	_, err := q.Exec(ctx, `UPDATE jobs SET strategy_id=$2 WHERE id=$1 AND status='queued'`, jobID, strategyID)
	return err
}

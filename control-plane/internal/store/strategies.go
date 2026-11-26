package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Strategy is the response-safe projection (no manifest body).
type Strategy struct {
	ID                    uuid.UUID
	Name, Version, APIVer string
	Enabled, Exact        bool
	MinHardware           string
	CreatedAt             time.Time
	Manifest              json.RawMessage
}

// RegisterStrategy inserts a disabled strategy. Same (name,version) with an identical manifest is an
// idempotent no-op (existing=true); a different manifest is ErrConflict (SEC-WRK-13).
func RegisterStrategy(ctx context.Context, q Q, id uuid.UUID, name, version, apiVersion string, manifest []byte, worker uuid.UUID) (existing bool, err error) {
	tag, err := q.Exec(ctx, `INSERT INTO unlearning_strategies (id, name, version, api_version, manifest, registered_by)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6) ON CONFLICT (name, version) DO NOTHING`, id, name, version, apiVersion, string(manifest), worker)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		return false, nil
	}
	var same bool
	if err := q.QueryRow(ctx, `SELECT manifest = $3::jsonb FROM unlearning_strategies WHERE name=$1 AND version=$2`, name, version, string(manifest)).Scan(&same); err != nil {
		return false, err
	}
	if !same {
		return false, ErrConflict
	}
	return true, nil
}

// ListStrategies pages the first 200 strategies by name/version.
func ListStrategies(ctx context.Context, q Q) ([]Strategy, error) {
	rows, err := q.Query(ctx, `SELECT id, name, version, api_version, enabled, (manifest->>'exact_unlearning')::boolean,
		manifest->>'min_hardware', created_at, manifest::text FROM unlearning_strategies ORDER BY name, version LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Strategy
	for rows.Next() {
		var s Strategy
		var manifest string
		if err := rows.Scan(&s.ID, &s.Name, &s.Version, &s.APIVer, &s.Enabled, &s.Exact, &s.MinHardware, &s.CreatedAt, &manifest); err != nil {
			return nil, err
		}
		s.Manifest = json.RawMessage(manifest)
		out = append(out, s)
	}
	return out, rows.Err()
}

// SetStrategyEnabled flips the only mutable column; zero rows → ErrNotFound.
func SetStrategyEnabled(ctx context.Context, q Q, id uuid.UUID, enabled bool) error {
	tag, err := q.Exec(ctx, `UPDATE unlearning_strategies SET enabled=$2 WHERE id=$1`, id, enabled)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

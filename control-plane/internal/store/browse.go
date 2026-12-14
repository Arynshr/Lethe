package store

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type BrowseModel struct {
	ID, ProjectID                               uuid.UUID
	Name                                        string
	CurrentVersionID                            *uuid.UUID
	TemplateName, TemplateVersion, TrainingMode *string
	CreatedAt                                   time.Time
}

type BrowseDataset struct {
	ID, ProjectID uuid.UUID
	Name          string
	HeadVersionID *uuid.UUID
	CreatedAt     time.Time
}

type BrowseDatasetVersion struct {
	ID, DatasetID            uuid.UUID
	VersionNo                int
	Status, ValidationStatus string
	CreatedAt                time.Time
}

func ListProjectModels(ctx context.Context, q Q, project uuid.UUID, after *Cursor, limit int) ([]BrowseModel, error) {
	rows, err := q.Query(ctx, `SELECT id, project_id, name, current_version_id, template_name, template_version, training_mode, created_at
  FROM models WHERE project_id=$1 AND ($2::timestamptz IS NULL OR (created_at,id)<($2::timestamptz,$3::uuid))
  ORDER BY created_at DESC,id DESC LIMIT $4`, project, after.T(), after.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrowseModel{}
	for rows.Next() {
		var m BrowseModel
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.Name, &m.CurrentVersionID, &m.TemplateName, &m.TemplateVersion, &m.TrainingMode, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func ListProjectDatasets(ctx context.Context, q Q, project uuid.UUID, after *Cursor, limit int) ([]BrowseDataset, error) {
	rows, err := q.Query(ctx, `SELECT id, project_id, name, head_version_id, created_at
  FROM datasets WHERE project_id=$1 AND ($2::timestamptz IS NULL OR (created_at,id)<($2::timestamptz,$3::uuid))
  ORDER BY created_at DESC,id DESC LIMIT $4`, project, after.T(), after.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrowseDataset{}
	for rows.Next() {
		var d BrowseDataset
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.Name, &d.HeadVersionID, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func ListDatasetVersions(ctx context.Context, q Q, dataset uuid.UUID, after *Cursor, limit int) ([]BrowseDatasetVersion, error) {
	rows, err := q.Query(ctx, `SELECT id, dataset_id, version_no, status, validation_status, created_at
  FROM dataset_versions WHERE dataset_id=$1 AND ($2::timestamptz IS NULL OR (created_at,id)<($2::timestamptz,$3::uuid))
  ORDER BY created_at DESC,id DESC LIMIT $4`, dataset, after.T(), after.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BrowseDatasetVersion{}
	for rows.Next() {
		var v BrowseDatasetVersion
		if err := rows.Scan(&v.ID, &v.DatasetID, &v.VersionNo, &v.Status, &v.ValidationStatus, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type ActivityDay struct {
	Day      string `json:"day"`
	Forget   int    `json:"forget"`
	Rollback int    `json:"rollback"`
	Drift    int    `json:"drift"`
}
type Overview struct {
	AsOf             string        `json:"as_of"`
	AwaitingApproval int           `json:"awaiting_approval"`
	InProgress       int           `json:"in_progress"`
	RecentFailed     int           `json:"recent_failed"`
	Activity         []ActivityDay `json:"activity"`
}

func ReadOverview(ctx context.Context, q Q, now time.Time) (Overview, error) {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -29)
	result := Overview{AsOf: now.Format(time.RFC3339), Activity: make([]ActivityDay, 0, 30)}
	err := q.QueryRow(ctx, `SELECT
  count(*) FILTER (WHERE status='pending_approval'),
  count(*) FILTER (WHERE status IN ('pending','strategy_selected','running','evaluating')),
  count(*) FILTER (WHERE status IN ('failed','infeasible') AND created_at >= $1)
  FROM repair_requests`, start).Scan(&result.AwaitingApproval, &result.InProgress, &result.RecentFailed)
	if err != nil {
		return Overview{}, err
	}
	rows, err := q.Query(ctx, `SELECT to_char((days.day_start AT TIME ZONE 'UTC'),'YYYY-MM-DD'),
  count(r.id) FILTER (WHERE r.type='forget'),count(r.id) FILTER (WHERE r.type='rollback'),count(r.id) FILTER (WHERE r.type='drift')
  FROM (SELECT $1::timestamptz + n * interval '1 day' AS day_start FROM generate_series(0,29) n) days
  LEFT JOIN repair_requests r ON r.created_at >= days.day_start AND r.created_at < days.day_start + interval '1 day' AND r.created_at <= $2
  GROUP BY days.day_start ORDER BY days.day_start`, start, now)
	if err != nil {
		return Overview{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var day ActivityDay
		if err := rows.Scan(&day.Day, &day.Forget, &day.Rollback, &day.Drift); err != nil {
			return Overview{}, err
		}
		result.Activity = append(result.Activity, day)
	}
	return result, rows.Err()
}

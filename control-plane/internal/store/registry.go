package store

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Project, Dataset, DatasetVersion, Model, ModelVersion are response-safe projections: no URIs.
type (
	Project struct {
		ID, OwnerID uuid.UUID
		Name        string
		CreatedAt   time.Time
	}
	Dataset struct {
		ID, ProjectID uuid.UUID
		Name          string
		HeadVersionID *uuid.UUID
	}
	DatasetVersion struct {
		ID, DatasetID     uuid.UUID
		VersionNo         int
		Parent            *uuid.UUID
		Status            string
		Checksum          string
		SizeBytes         int64
		ForgetSeq         int
		CreatedAt         time.Time
		ValidationStatus  string
		ValidationSummary []byte
	}
	Model struct {
		ID, ProjectID                               uuid.UUID
		Name                                        string
		CurrentID                                   *uuid.UUID
		TemplateName, TemplateVersion, TrainingMode *string
	}
	ModelVersion struct {
		ID, ModelID uuid.UUID
		VersionNo   int
		Status      string
		Guarantee   *string
		PathTaken   *string
		Checksum    *string
		CreatedAt   time.Time
	}
	// DatasetInput is what the job-spec builder needs; the key never leaves the control plane.
	DatasetInput struct {
		VersionID        uuid.UUID
		Key              string
		Checksum         string
		SizeBytes        int64
		Status           string
		ValidationStatus string
	}
)

// InsertProject creates a project.
func InsertProject(ctx context.Context, q Q, id uuid.UUID, name string, owner uuid.UUID) error {
	_, err := q.Exec(ctx, `INSERT INTO projects (id, name, owner_id) VALUES ($1,$2,$3)`, id, name, owner)
	return err
}

// ListProjects pages by (created_at, id) descending.
func ListProjects(ctx context.Context, q Q, after *Cursor, limit int) ([]Project, error) {
	rows, err := q.Query(ctx, `SELECT id, name, owner_id, created_at FROM projects
		WHERE ($1::timestamptz IS NULL OR (created_at, id) < ($1::timestamptz, $2::uuid))
		ORDER BY created_at DESC, id DESC LIMIT $3`, after.T(), after.ID(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.OwnerID, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProjectExists scopes parent lookups.
func ProjectExists(ctx context.Context, q Q, id uuid.UUID) error {
	var x int
	return mapNoRows(q.QueryRow(ctx, `SELECT 1 FROM projects WHERE id=$1`, id).Scan(&x))
}

// InsertDataset creates a dataset under a project.
func InsertDataset(ctx context.Context, q Q, id, project uuid.UUID, name string) error {
	_, err := q.Exec(ctx, `INSERT INTO datasets (id, project_id, name) VALUES ($1,$2,$3)`, id, project, name)
	if IsCheck(err) {
		return ErrNotFound
	}
	return err
}

// GetDataset loads a dataset.
func GetDataset(ctx context.Context, q Q, id uuid.UUID) (Dataset, error) {
	var d Dataset
	err := q.QueryRow(ctx, `SELECT id, project_id, name, head_version_id FROM datasets WHERE id=$1`, id).
		Scan(&d.ID, &d.ProjectID, &d.Name, &d.HeadVersionID)
	return d, mapNoRows(err)
}

// AppendDatasetVersion implements the optimistic-concurrency helper (lethe_implementation Task 2.5):
// the caller supplies the expected HEAD; a mismatch is ErrConflict and nothing changes.
func AppendDatasetVersion(ctx context.Context, q Q, datasetID, versionID uuid.UUID, expectedHead *uuid.UUID, key, checksum string, size int64) (DatasetVersion, error) {
	var head *uuid.UUID
	if err := mapNoRows(q.QueryRow(ctx, `SELECT head_version_id FROM datasets WHERE id=$1 FOR UPDATE`, datasetID).Scan(&head)); err != nil {
		return DatasetVersion{}, err
	}
	if (head == nil) != (expectedHead == nil) || (head != nil && *head != *expectedHead) {
		return DatasetVersion{}, ErrConflict
	}
	var no int
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(version_no),0)+1 FROM dataset_versions WHERE dataset_id=$1`, datasetID).Scan(&no); err != nil {
		return DatasetVersion{}, err
	}
	var seq int
	if head != nil {
		if err := q.QueryRow(ctx, `SELECT forget_seq FROM dataset_versions WHERE id=$1`, *head).Scan(&seq); err != nil {
			return DatasetVersion{}, err
		}
		if seq > 0 {
			// The control plane never reads rows, so it cannot prove an upload omits tombstoned IDs; refuse (SEC-DATA-04).
			return DatasetVersion{}, ErrTombstones
		}
	}
	dv := DatasetVersion{ID: versionID, DatasetID: datasetID, VersionNo: no, Parent: head, Status: "candidate", Checksum: checksum, SizeBytes: size, ForgetSeq: seq, ValidationStatus: "pending"}
	err := q.QueryRow(ctx, `INSERT INTO dataset_versions (id, dataset_id, version_no, parent_version_id, status, uri, checksum, size_bytes, forget_seq)
		VALUES ($1,$2,$3,$4,'candidate',$5,$6,$7,$8) RETURNING created_at`,
		versionID, datasetID, no, head, key, checksum, size, seq).Scan(&dv.CreatedAt)
	if err != nil {
		if IsUnique(err) {
			return DatasetVersion{}, ErrConflict
		}
		return DatasetVersion{}, err
	}
	return dv, nil
}

// GetDatasetVersion returns metadata only (no uri).
func GetDatasetVersion(ctx context.Context, q Q, id uuid.UUID) (DatasetVersion, error) {
	var v DatasetVersion
	err := q.QueryRow(ctx, `SELECT id, dataset_id, version_no, parent_version_id, status, checksum, size_bytes, forget_seq, created_at,
		validation_status, COALESCE(validation_summary, 'null'::jsonb)
		FROM dataset_versions WHERE id=$1`, id).
		Scan(&v.ID, &v.DatasetID, &v.VersionNo, &v.Parent, &v.Status, &v.Checksum, &v.SizeBytes, &v.ForgetSeq, &v.CreatedAt,
			&v.ValidationStatus, &v.ValidationSummary)
	return v, mapNoRows(err)
}

// CompleteDatasetValidation stores aggregate-only validation evidence and promotes a valid candidate when its
// expected parent is still the dataset head. A moved head leaves it as a valid candidate for explicit review.
func CompleteDatasetValidation(ctx context.Context, q Q, id uuid.UUID, valid bool, summary []byte) error {
	var dataset uuid.UUID
	var parent *uuid.UUID
	var status string
	if err := mapNoRows(q.QueryRow(ctx, `SELECT dataset_id, parent_version_id, status FROM dataset_versions WHERE id=$1 FOR UPDATE`, id).
		Scan(&dataset, &parent, &status)); err != nil {
		return err
	}
	if status != "candidate" {
		return ErrConflict
	}
	validation := "invalid"
	if valid {
		validation = "valid"
	}
	if _, err := q.Exec(ctx, `UPDATE dataset_versions SET validation_status=$2, validation_summary=$3::jsonb WHERE id=$1`, id, validation, string(summary)); err != nil {
		return err
	}
	if !valid {
		return nil
	}
	var head *uuid.UUID
	if err := q.QueryRow(ctx, `SELECT head_version_id FROM datasets WHERE id=$1 FOR UPDATE`, dataset).Scan(&head); err != nil {
		return err
	}
	if (head == nil) != (parent == nil) || head != nil && *head != *parent {
		return nil
	}
	if head != nil {
		if _, err := q.Exec(ctx, `UPDATE dataset_versions SET status='superseded' WHERE id=$1 AND status='head'`, *head); err != nil {
			return err
		}
	}
	if _, err := q.Exec(ctx, `UPDATE dataset_versions SET status='head' WHERE id=$1 AND status='candidate'`, id); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `UPDATE datasets SET head_version_id=$2 WHERE id=$1`, dataset, id)
	return err
}

// DatasetInputScoped resolves a dataset version for job-spec building, scoped to the project in SQL
// (SEC-AUTHZ-05/06).
func DatasetInputScoped(ctx context.Context, q Q, versionID, project uuid.UUID) (DatasetInput, error) {
	var d DatasetInput
	err := q.QueryRow(ctx, `SELECT v.id, v.uri, v.checksum, v.size_bytes, v.status, v.validation_status FROM dataset_versions v
		JOIN datasets d ON d.id=v.dataset_id WHERE v.id=$1 AND d.project_id=$2`, versionID, project).
		Scan(&d.VersionID, &d.Key, &d.Checksum, &d.SizeBytes, &d.Status, &d.ValidationStatus)
	return d, mapNoRows(err)
}

// InsertModel creates a model under a project.
func InsertModel(ctx context.Context, q Q, id, project uuid.UUID, name string) error {
	return InsertTemplatedModel(ctx, q, id, project, name, nil, nil, nil)

}

// InsertTemplatedModel fixes the installed template and training mode for the model's entire lineage.
func InsertTemplatedModel(ctx context.Context, q Q, id, project uuid.UUID, name string, template, version, mode *string) error {
	_, err := q.Exec(ctx, `INSERT INTO models (id, project_id, name, template_name, template_version, training_mode)
		VALUES ($1,$2,$3,$4,$5,$6)`, id, project, name, template, version, mode)
	if IsCheck(err) {
		return ErrNotFound
	}
	return err
}

// GetModel loads a model.
func GetModel(ctx context.Context, q Q, id uuid.UUID) (Model, error) {
	var m Model
	err := q.QueryRow(ctx, `SELECT id, project_id, name, current_version_id, template_name, template_version, training_mode FROM models WHERE id=$1`, id).
		Scan(&m.ID, &m.ProjectID, &m.Name, &m.CurrentID, &m.TemplateName, &m.TemplateVersion, &m.TrainingMode)
	return m, mapNoRows(err)
}

// ModelInProject scopes a model to a project in SQL.
func ModelInProject(ctx context.Context, q Q, id, project uuid.UUID) error {
	var x int
	return mapNoRows(q.QueryRow(ctx, `SELECT 1 FROM models WHERE id=$1 AND project_id=$2`, id, project).Scan(&x))
}

// ModelHasTemplate distinguishes pre-upgrade lineages from evidence-first lineages during rolling upgrades.
func ModelHasTemplate(ctx context.Context, q Q, id uuid.UUID) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT template_name IS NOT NULL FROM models WHERE id=$1`, id).Scan(&ok)
	return ok, mapNoRows(err)
}

// GetModelVersion returns metadata only (no uri, SEC-API-06).
func GetModelVersion(ctx context.Context, q Q, id uuid.UUID) (ModelVersion, error) {
	var v ModelVersion
	err := q.QueryRow(ctx, `SELECT id, model_id, version_no, status, guarantee, path_taken, checksum, created_at
		FROM model_versions WHERE id=$1`, id).
		Scan(&v.ID, &v.ModelID, &v.VersionNo, &v.Status, &v.Guarantee, &v.PathTaken, &v.Checksum, &v.CreatedAt)
	return v, mapNoRows(err)
}

// InsertReadyModelVersion appends a `ready` version (never current; promotion is separate).
func InsertReadyModelVersion(ctx context.Context, q Q, id, modelID, datasetVersion uuid.UUID, key, checksum, path string) error {
	if _, err := q.Exec(ctx, `SELECT 1 FROM models WHERE id=$1 FOR UPDATE`, modelID); err != nil {
		return err
	}
	var parent *uuid.UUID
	var no int
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(version_no),0)+1, (SELECT id FROM model_versions WHERE model_id=$1 ORDER BY version_no DESC LIMIT 1)
		FROM model_versions WHERE model_id=$1`, modelID).Scan(&no, &parent); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `INSERT INTO model_versions (id, model_id, version_no, parent_model_version_id, trained_on_dataset_version_id, status, path_taken, uri, checksum)
		VALUES ($1,$2,$3,$4,$5,'ready',$6,$7,$8)`, id, modelID, no, parent, datasetVersion, path, key, checksum)
	if IsUnique(err) {
		return ErrConflict
	}
	return err
}

// ListModelVersions returns a model's versions newest first (metadata only).
func ListModelVersions(ctx context.Context, q Q, model uuid.UUID) ([]ModelVersion, error) {
	rows, err := q.Query(ctx, `SELECT id, model_id, version_no, status, guarantee, path_taken, checksum, created_at
		FROM model_versions WHERE model_id=$1 ORDER BY version_no DESC LIMIT 200`, model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelVersion
	for rows.Next() {
		var v ModelVersion
		if err := rows.Scan(&v.ID, &v.ModelID, &v.VersionNo, &v.Status, &v.Guarantee, &v.PathTaken, &v.Checksum, &v.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

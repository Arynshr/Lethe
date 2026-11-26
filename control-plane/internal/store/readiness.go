package store

import (
	"context"
	"errors"
)

// ErrSchemaUnavailable means the app role can connect but the required migration contract is absent.
var ErrSchemaUnavailable = errors.New("database schema unavailable")

// CheckSchema validates representative tables and newest required columns using the application role.
// WHERE false reads no rows while PostgreSQL still resolves every table and column.
func CheckSchema(ctx context.Context, q Q) error {
	_, err := q.Exec(ctx, `SELECT m.template_name, m.template_version, m.training_mode,
		dv.validation_status, dv.validation_summary,
		rr.justification_category, rr.retry_of_repair_id, rr.attempt_no, rr.precheck_outcome,
		us.manifest
		FROM models m, dataset_versions dv, repair_requests rr, unlearning_strategies us
		WHERE false`)
	if err != nil {
		return ErrSchemaUnavailable
	}
	return nil
}

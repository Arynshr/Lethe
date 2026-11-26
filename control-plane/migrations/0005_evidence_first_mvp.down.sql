DROP INDEX IF EXISTS repair_requests_chain_attempt_uq;

ALTER TABLE repair_requests DROP CONSTRAINT type_fields;
ALTER TABLE repair_requests ADD CONSTRAINT type_fields CHECK (
  (type = 'forget'   AND id_list_artifact_id IS NOT NULL) OR
  (type = 'rollback' AND rollback_to_version_id IS NOT NULL) OR
  (type = 'drift'    AND drift_event_id IS NOT NULL)
);
ALTER TABLE repair_requests
  DROP COLUMN precheck_outcome,
  DROP COLUMN attempt_key,
  DROP COLUMN attempt_no,
  DROP COLUMN retry_of_repair_id,
  DROP COLUMN strategy_params,
  DROP COLUMN backdoor_probe,
  DROP COLUMN justification_category;

ALTER TABLE dataset_versions
  DROP COLUMN validation_summary,
  DROP COLUMN validation_status;

ALTER TABLE models
  DROP CONSTRAINT models_template_complete,
  DROP COLUMN training_mode,
  DROP COLUMN template_version,
  DROP COLUMN template_name;

-- Evidence-first CPU MVP (spec_upgrade.md §7.2; ADR-0006/0007).
-- Numbered 0005 because 0004_repair_submitted_count already exists.

ALTER TABLE models
  ADD COLUMN template_name TEXT,
  ADD COLUMN template_version TEXT,
  ADD COLUMN training_mode TEXT CHECK (training_mode IN ('standard','sisa')),
  ADD CONSTRAINT models_template_complete CHECK (
    (template_name IS NULL AND template_version IS NULL AND training_mode IS NULL) OR
    (template_name IS NOT NULL AND template_version IS NOT NULL AND training_mode IS NOT NULL)
  );

ALTER TABLE dataset_versions
  ADD COLUMN validation_status TEXT NOT NULL DEFAULT 'pending'
    CHECK (validation_status IN ('pending','valid','invalid')),
  ADD COLUMN validation_summary JSONB
    CHECK (validation_summary IS NULL OR pg_column_size(validation_summary) <= 4096);

ALTER TABLE repair_requests
  ADD COLUMN justification_category TEXT CHECK (justification_category IN
    ('data_subject_request','poisoned_data','backdoor','licence_revoked')),
  ADD COLUMN backdoor_probe JSONB CHECK (backdoor_probe IS NULL OR pg_column_size(backdoor_probe) <= 1024),
  ADD COLUMN strategy_params JSONB CHECK (strategy_params IS NULL OR pg_column_size(strategy_params) <= 4096),
  ADD COLUMN retry_of_repair_id UUID REFERENCES repair_requests(id),
  ADD COLUMN attempt_no INT NOT NULL DEFAULT 1 CHECK (attempt_no BETWEEN 1 AND 3),
  ADD COLUMN attempt_key TEXT UNIQUE,
  ADD COLUMN precheck_outcome TEXT CHECK (precheck_outcome IN
    ('influence_detected','no_detectable_influence','inconclusive'));

ALTER TABLE repair_requests DROP CONSTRAINT type_fields;
-- NOT VALID preserves pre-upgrade rows while enforcing the contract for every new/updated row.
ALTER TABLE repair_requests ADD CONSTRAINT type_fields CHECK (
  (type = 'forget' AND id_list_artifact_id IS NOT NULL AND justification_category IS NOT NULL AND
    ((justification_category = 'backdoor' AND backdoor_probe IS NOT NULL) OR
     (justification_category <> 'backdoor' AND backdoor_probe IS NULL))) OR
  (type = 'rollback' AND rollback_to_version_id IS NOT NULL AND justification_category IS NULL AND backdoor_probe IS NULL) OR
  (type = 'drift' AND drift_event_id IS NOT NULL AND justification_category IS NULL AND backdoor_probe IS NULL)
) NOT VALID;

CREATE UNIQUE INDEX repair_requests_chain_attempt_uq
  ON repair_requests ((COALESCE(retry_of_repair_id, id)), attempt_no);

GRANT UPDATE (validation_status, validation_summary) ON dataset_versions TO lethe_app;
GRANT UPDATE (strategy_params, precheck_outcome) ON repair_requests TO lethe_app;

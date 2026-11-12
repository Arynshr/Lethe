ALTER TABLE datasets DROP CONSTRAINT datasets_head_fk;
ALTER TABLE models DROP CONSTRAINT models_current_fk;
DROP TABLE idempotency_keys, audit_logs, metrics, artifacts, experiments, jobs, worker_tokens, workers,
	model_versions, models, dataset_versions, datasets, projects, users;

-- Phase 0 schema (docs/lethe_implementation.md §2). Applied by lethe_migrator.
CREATE TABLE users (
	id UUID PRIMARY KEY,
	email TEXT NOT NULL,
	password_hash TEXT,
	role TEXT NOT NULL CHECK (role IN ('viewer','operator','admin')),
	enabled BOOLEAN NOT NULL DEFAULT true,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_lower_uq ON users (lower(email));

CREATE TABLE projects (
	id UUID PRIMARY KEY, name TEXT NOT NULL,
	owner_id UUID NOT NULL REFERENCES users(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE datasets (
	id UUID PRIMARY KEY,
	project_id UUID NOT NULL REFERENCES projects(id),
	name TEXT NOT NULL,
	head_version_id UUID,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE dataset_versions (
	id UUID PRIMARY KEY,
	dataset_id UUID NOT NULL REFERENCES datasets(id),
	version_no INT NOT NULL,
	parent_version_id UUID REFERENCES dataset_versions(id),
	status TEXT NOT NULL CHECK (status IN ('candidate','head','superseded','rejected')),
	uri TEXT NOT NULL UNIQUE,
	checksum TEXT NOT NULL, size_bytes BIGINT NOT NULL,
	forget_seq INT NOT NULL DEFAULT 0,
	exclusion_uri TEXT UNIQUE, exclusion_checksum TEXT,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	UNIQUE (dataset_id, version_no)
);
CREATE UNIQUE INDEX dataset_versions_one_child_uq
	ON dataset_versions (parent_version_id) WHERE parent_version_id IS NOT NULL AND status <> 'rejected';
ALTER TABLE datasets ADD CONSTRAINT datasets_head_fk FOREIGN KEY (head_version_id) REFERENCES dataset_versions(id);

CREATE TABLE models (
	id UUID PRIMARY KEY,
	project_id UUID NOT NULL REFERENCES projects(id),
	name TEXT NOT NULL,
	current_version_id UUID,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE model_versions (
	id UUID PRIMARY KEY,
	model_id UUID NOT NULL REFERENCES models(id),
	version_no INT NOT NULL,
	parent_model_version_id UUID REFERENCES model_versions(id),
	trained_on_dataset_version_id UUID REFERENCES dataset_versions(id),
	applied_forget_seq INT NOT NULL DEFAULT 0,
	status TEXT NOT NULL CHECK (status IN ('ready','candidate','pending_approval','current','superseded','rejected')),
	guarantee TEXT CHECK (guarantee IN ('exact','approximate')),
	path_taken TEXT,
	uri TEXT UNIQUE, checksum TEXT,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	UNIQUE (model_id, version_no)
);
CREATE UNIQUE INDEX model_versions_one_current_uq ON model_versions (model_id) WHERE status = 'current';
ALTER TABLE models ADD CONSTRAINT models_current_fk FOREIGN KEY (current_version_id) REFERENCES model_versions(id);

CREATE TABLE workers (
	id UUID PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	backend_type TEXT NOT NULL CHECK (backend_type IN ('local','remote')),
	cuda_available BOOLEAN NOT NULL DEFAULT false,
	gpu_count INT NOT NULL DEFAULT 0, total_vram_mb INT,
	last_seen_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE worker_tokens (
	id UUID PRIMARY KEY,
	worker_id UUID NOT NULL REFERENCES workers(id),
	token_hash BYTEA NOT NULL UNIQUE,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(), revoked_at TIMESTAMPTZ
);

CREATE TABLE jobs (
	id UUID PRIMARY KEY,
	dedup_key TEXT NOT NULL UNIQUE,
	type TEXT NOT NULL CHECK (type IN ('train','unlearn','evaluate','drift_check')),
	status TEXT NOT NULL CHECK (status IN ('queued','running','stale','failed','succeeded','cancelled')),
	backend_type TEXT NOT NULL CHECK (backend_type IN ('local','remote')),
	required_hardware TEXT NOT NULL DEFAULT 'cpu' CHECK (required_hardware IN ('cpu','gpu')),
	lease_owner UUID REFERENCES workers(id),
	attempt INT NOT NULL DEFAULT 0,
	started_at TIMESTAMPTZ,
	last_receipt_at TIMESTAMPTZ,
	max_runtime_ms INT NOT NULL,
	job_spec JSONB NOT NULL CHECK (pg_column_size(job_spec) <= 65536),
	job_spec_schema_version TEXT NOT NULL,
	retry_count INT NOT NULL DEFAULT 0, max_retries INT NOT NULL DEFAULT 3,
	checkpoint_uri TEXT, checkpoint_checksum TEXT,
	result JSONB CHECK (result IS NULL OR pg_column_size(result) <= 262144),
	error_code TEXT, error_message TEXT CHECK (length(error_message) <= 1024),
	created_by UUID NOT NULL REFERENCES users(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX jobs_claim_idx ON jobs (backend_type, created_at) WHERE status = 'queued';

CREATE TABLE experiments (
	id UUID PRIMARY KEY,
	project_id UUID NOT NULL REFERENCES projects(id),
	model_id UUID NOT NULL REFERENCES models(id),
	dataset_version_id UUID NOT NULL REFERENCES dataset_versions(id),
	job_id UUID NOT NULL UNIQUE REFERENCES jobs(id),
	created_by UUID NOT NULL REFERENCES users(id),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE artifacts (
	id UUID PRIMARY KEY,
	job_id UUID NOT NULL REFERENCES jobs(id),
	kind TEXT NOT NULL,
	uri TEXT NOT NULL UNIQUE,
	checksum TEXT NOT NULL, size_bytes BIGINT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	expires_at TIMESTAMPTZ
);
CREATE TABLE metrics (
	id UUID PRIMARY KEY,
	job_id UUID NOT NULL REFERENCES jobs(id),
	name TEXT NOT NULL,
	value DOUBLE PRECISION NOT NULL CHECK (value BETWEEN -1e30 AND 1e30),
	recorded_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE audit_logs (
	id UUID PRIMARY KEY,
	actor_id UUID REFERENCES users(id),
	action TEXT NOT NULL,
	resource_type TEXT NOT NULL, resource_id UUID,
	metadata JSONB CHECK (metadata IS NULL OR pg_column_size(metadata) <= 4096),
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE idempotency_keys (
	user_id UUID NOT NULL REFERENCES users(id),
	key TEXT NOT NULL CHECK (key ~ '^[A-Za-z0-9_-]{1,128}$'),
	body_hash BYTEA NOT NULL, resource_type TEXT NOT NULL, resource_id UUID NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (user_id, key)
);

-- Grants (SEC-DB-01/02). No DELETE anywhere: version chains and audit are append-only.
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM PUBLIC;
GRANT SELECT, INSERT, UPDATE ON users, projects, datasets, models, workers, worker_tokens,
	jobs, dataset_versions, model_versions TO lethe_app;
GRANT SELECT, INSERT ON experiments, artifacts, metrics, idempotency_keys, audit_logs TO lethe_app;
REVOKE UPDATE, DELETE, TRUNCATE ON audit_logs FROM lethe_app;

-- Phase 2: unified repair lifecycle (lethe_implementation.md §2, 0003). Applied by lethe_migrator.
CREATE TABLE drift_events (
  id UUID PRIMARY KEY,
  model_id UUID NOT NULL REFERENCES models(id),
  detector TEXT NOT NULL,
  score DOUBLE PRECISION NOT NULL, threshold DOUBLE PRECISION NOT NULL, triggered BOOLEAN NOT NULL,
  detected_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE repair_requests (
  id UUID PRIMARY KEY,
  type TEXT NOT NULL CHECK (type IN ('forget','rollback','drift')),
  project_id UUID NOT NULL REFERENCES projects(id),
  target_model_id UUID NOT NULL REFERENCES models(id),
  base_model_version_id UUID NOT NULL REFERENCES model_versions(id),
  base_dataset_version_id UUID REFERENCES dataset_versions(id),
  id_list_artifact_id UUID REFERENCES artifacts(id),
  rollback_to_version_id UUID REFERENCES model_versions(id),
  drift_event_id UUID REFERENCES drift_events(id),
  strategy_id UUID REFERENCES unlearning_strategies(id),
  required_guarantee TEXT NOT NULL DEFAULT 'any' CHECK (required_guarantee IN ('exact','any')),
  reason TEXT CHECK (length(reason) <= 1024),
  status TEXT NOT NULL CHECK (status IN ('pending','strategy_selected','running','evaluating',
        'pending_approval','completed','rejected','cancelled','infeasible','failed')),
  infeasible_code TEXT,
  unknown_count INT CHECK (unknown_count >= 0), already_forgotten_count INT CHECK (already_forgotten_count >= 0),
  forgotten_count INT CHECK (forgotten_count >= 0),
  guarantee TEXT CHECK (guarantee IN ('exact','approximate')), path_taken TEXT,
  candidate_dataset_version_id UUID REFERENCES dataset_versions(id),
  candidate_model_version_id UUID REFERENCES model_versions(id),
  requested_by UUID NOT NULL REFERENCES users(id),
  approved_by UUID REFERENCES users(id), approved_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT no_self_approval CHECK (approved_by IS NULL OR approved_by <> requested_by),
  CONSTRAINT type_fields CHECK (
    (type = 'forget'   AND id_list_artifact_id IS NOT NULL) OR
    (type = 'rollback' AND rollback_to_version_id IS NOT NULL) OR
    (type = 'drift'    AND drift_event_id IS NOT NULL))
);
-- One live repair per model: candidates fork the version chains, so a second concurrent repair would race (409).
CREATE UNIQUE INDEX repair_requests_one_active_per_model_uq ON repair_requests (target_model_id)
  WHERE status IN ('pending','strategy_selected','running','evaluating','pending_approval');
CREATE INDEX repair_requests_created_idx ON repair_requests (created_at, id);
ALTER TABLE jobs ADD COLUMN repair_request_id UUID REFERENCES repair_requests(id);
CREATE INDEX jobs_repair_idx ON jobs (repair_request_id) WHERE repair_request_id IS NOT NULL;

-- Grants (SEC-DB-01): no DELETE; repair rows are updated only in the columns the lifecycle owns.
GRANT SELECT, INSERT ON drift_events, repair_requests TO lethe_app;
GRANT UPDATE (status, infeasible_code, unknown_count, already_forgotten_count, forgotten_count, guarantee,
  path_taken, strategy_id, candidate_dataset_version_id, candidate_model_version_id, approved_by, approved_at)
  ON repair_requests TO lethe_app;

-- ADR-0015 drift and regression routing. Additive and non-destructive: every new column is nullable, so rows written
-- before this migration stay valid (recommendation NULL = recorded before routing existed).
ALTER TABLE drift_events
  ADD COLUMN recommendation TEXT CHECK (recommendation IN ('none','rollback','review')),
  ADD COLUMN evidence_basis TEXT CHECK (evidence_basis IN ('covariate_only','labelled')),
  ADD COLUMN regression BOOLEAN,
  ADD COLUMN batch_n INT CHECK (batch_n IS NULL OR (batch_n >= 0 AND batch_n <= 1000000)),
  ADD COLUMN current_accuracy DOUBLE PRECISION CHECK (current_accuracy IS NULL OR current_accuracy BETWEEN 0 AND 1),
  ADD COLUMN rollback_accuracy DOUBLE PRECISION CHECK (rollback_accuracy IS NULL OR rollback_accuracy BETWEEN 0 AND 1),
  ADD COLUMN delta_ci_low DOUBLE PRECISION CHECK (delta_ci_low IS NULL OR delta_ci_low BETWEEN -1 AND 1),
  ADD COLUMN delta_ci_high DOUBLE PRECISION CHECK (delta_ci_high IS NULL OR delta_ci_high BETWEEN -1 AND 1),
  ADD CONSTRAINT drift_events_routing_consistent CHECK ((recommendation IS NULL) = (evidence_basis IS NULL) AND (recommendation IS NULL) = (regression IS NULL)),
  ADD CONSTRAINT drift_events_ci_ordered CHECK (delta_ci_low IS NULL OR delta_ci_high IS NULL OR delta_ci_low <= delta_ci_high);
CREATE INDEX drift_events_model_time_idx ON drift_events (model_id, detected_at DESC);
-- lethe_app already holds SELECT, INSERT on drift_events (0003); no grant change.

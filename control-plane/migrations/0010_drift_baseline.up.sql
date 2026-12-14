-- ADR-0017: record the frozen baseline accuracy a labelled drift batch was compared with, and the server-derived verdict.
-- Additive and nullable: NULL means no baseline existed (or the batch was unlabelled).
ALTER TABLE drift_events
  ADD COLUMN baseline_accuracy DOUBLE PRECISION CHECK (baseline_accuracy IS NULL OR baseline_accuracy BETWEEN 0 AND 1),
  ADD COLUMN baseline_degraded BOOLEAN,
  ADD CONSTRAINT drift_events_baseline_consistent CHECK (baseline_degraded IS NULL OR baseline_accuracy IS NOT NULL);

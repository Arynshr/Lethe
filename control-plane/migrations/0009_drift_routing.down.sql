DROP INDEX drift_events_model_time_idx;
ALTER TABLE drift_events
  DROP CONSTRAINT drift_events_ci_ordered,
  DROP CONSTRAINT drift_events_routing_consistent,
  DROP COLUMN delta_ci_high, DROP COLUMN delta_ci_low, DROP COLUMN rollback_accuracy, DROP COLUMN current_accuracy,
  DROP COLUMN batch_n, DROP COLUMN regression, DROP COLUMN evidence_basis, DROP COLUMN recommendation;

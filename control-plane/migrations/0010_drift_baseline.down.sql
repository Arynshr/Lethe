ALTER TABLE drift_events
  DROP CONSTRAINT drift_events_baseline_consistent,
  DROP COLUMN baseline_degraded, DROP COLUMN baseline_accuracy;

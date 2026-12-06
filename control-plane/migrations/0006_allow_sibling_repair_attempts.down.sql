-- Restoring the original uniqueness rule is valid after linked sibling attempts
-- are no longer active. PostgreSQL rejects rollback if active siblings remain.
DROP INDEX repair_requests_one_active_root_per_model_uq;
CREATE UNIQUE INDEX repair_requests_one_active_per_model_uq ON repair_requests (target_model_id)
  WHERE status IN ('pending','strategy_selected','running','evaluating','pending_approval');

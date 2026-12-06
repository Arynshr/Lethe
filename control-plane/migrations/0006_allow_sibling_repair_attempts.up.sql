-- Keep one active root repair per model while allowing bounded linked attempts
-- to coexist for comparison and later base_moved protection.
DROP INDEX repair_requests_one_active_per_model_uq;
CREATE UNIQUE INDEX repair_requests_one_active_root_per_model_uq ON repair_requests (target_model_id)
  WHERE status IN ('pending','strategy_selected','running','evaluating','pending_approval')
    AND retry_of_repair_id IS NULL;

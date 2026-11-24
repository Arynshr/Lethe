DROP INDEX IF EXISTS jobs_repair_idx;
ALTER TABLE jobs DROP COLUMN IF EXISTS repair_request_id;
DROP TABLE IF EXISTS repair_requests;
DROP TABLE IF EXISTS drift_events;

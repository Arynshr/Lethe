DROP TRIGGER IF EXISTS repair_snapshot_write_once ON repair_requests;
DROP FUNCTION IF EXISTS repair_snapshot_write_once();
ALTER TABLE repair_requests
  DROP CONSTRAINT IF EXISTS evidence_snapshot_only_approved_forget,
  DROP CONSTRAINT IF EXISTS evidence_snapshot_digest,
  DROP CONSTRAINT IF EXISTS evidence_snapshot_pair,
  DROP CONSTRAINT IF EXISTS evidence_snapshot_size,
  DROP COLUMN IF EXISTS evidence_snapshot_sha256,
  DROP COLUMN IF EXISTS evidence_snapshot;

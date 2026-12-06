-- ADR-0011: immutable evidence snapshot written in the approval transaction (additive, non-destructive).
-- The exact canonical JSON text is stored (not JSONB) so the SHA-256 can be re-verified byte for byte.
ALTER TABLE repair_requests
  ADD COLUMN evidence_snapshot TEXT,
  ADD COLUMN evidence_snapshot_sha256 BYTEA,
  ADD CONSTRAINT evidence_snapshot_size CHECK (evidence_snapshot IS NULL OR octet_length(evidence_snapshot) <= 65536),
  ADD CONSTRAINT evidence_snapshot_pair CHECK ((evidence_snapshot IS NULL) = (evidence_snapshot_sha256 IS NULL)),
  ADD CONSTRAINT evidence_snapshot_digest CHECK (evidence_snapshot_sha256 IS NULL OR octet_length(evidence_snapshot_sha256) = 32),
  ADD CONSTRAINT evidence_snapshot_only_approved_forget CHECK (evidence_snapshot IS NULL OR (status = 'completed' AND type = 'forget'));

CREATE FUNCTION repair_snapshot_write_once() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF OLD.evidence_snapshot IS NOT NULL AND (
       NEW.evidence_snapshot IS DISTINCT FROM OLD.evidence_snapshot
    OR NEW.evidence_snapshot_sha256 IS DISTINCT FROM OLD.evidence_snapshot_sha256) THEN
    RAISE EXCEPTION 'evidence snapshot is write-once' USING ERRCODE = '23514';
  END IF;
  RETURN NEW;
END $$;

CREATE TRIGGER repair_snapshot_write_once BEFORE UPDATE ON repair_requests
  FOR EACH ROW EXECUTE FUNCTION repair_snapshot_write_once();

GRANT UPDATE (evidence_snapshot, evidence_snapshot_sha256) ON repair_requests TO lethe_app;

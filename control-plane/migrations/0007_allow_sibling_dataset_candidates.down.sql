-- Rollback requires sibling candidates to be rejected first.
DROP INDEX dataset_versions_one_accepted_child_uq;
CREATE UNIQUE INDEX dataset_versions_one_child_uq
  ON dataset_versions (parent_version_id)
  WHERE parent_version_id IS NOT NULL AND status <> 'rejected';

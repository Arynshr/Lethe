-- Linked repair attempts may evaluate separate candidates from the same head.
-- Keep at most one accepted child while allowing multiple pending candidates.
DROP INDEX dataset_versions_one_child_uq;
CREATE UNIQUE INDEX dataset_versions_one_accepted_child_uq
  ON dataset_versions (parent_version_id)
  WHERE parent_version_id IS NOT NULL AND status IN ('head', 'superseded');

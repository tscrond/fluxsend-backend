BEGIN;

-- An older server cannot resolve a pin and must not expose it as current.
DELETE FROM shares WHERE is_version_pinned;

DROP INDEX IF EXISTS shares_public_pinned_unique;
DROP INDEX IF EXISTS shares_public_current_unique;
DROP INDEX IF EXISTS shares_targeted_pinned_unique;
DROP INDEX IF EXISTS shares_targeted_current_unique;

CREATE UNIQUE INDEX idx_public_shares
  ON shares (shared_by, file_id)
  WHERE shared_for IS NULL;

ALTER TABLE shares ADD CONSTRAINT unique_file_share
  UNIQUE (shared_by, shared_for, file_id);

ALTER TABLE shares
  DROP CONSTRAINT shares_unpinned_target_check,
  DROP COLUMN pinned_version_id,
  DROP COLUMN is_version_pinned;

COMMIT;

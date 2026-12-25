BEGIN;

ALTER TABLE shares
  ADD COLUMN is_version_pinned BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN pinned_version_id UUID REFERENCES file_versions(id) ON DELETE SET NULL;

-- The marker stays true when deletion nulls the FK, so a dead pin cannot
-- silently turn into a current-version share.
ALTER TABLE shares
  ADD CONSTRAINT shares_unpinned_target_check
  CHECK (is_version_pinned OR pinned_version_id IS NULL);

ALTER TABLE shares DROP CONSTRAINT IF EXISTS unique_file_share;
DROP INDEX IF EXISTS idx_public_shares;

CREATE UNIQUE INDEX shares_targeted_current_unique
  ON shares (shared_by, shared_for, file_id)
  WHERE shared_for IS NOT NULL AND NOT is_version_pinned;

CREATE UNIQUE INDEX shares_targeted_pinned_unique
  ON shares (shared_by, shared_for, file_id, pinned_version_id)
  WHERE shared_for IS NOT NULL AND is_version_pinned AND pinned_version_id IS NOT NULL;

CREATE UNIQUE INDEX shares_public_current_unique
  ON shares (shared_by, file_id)
  WHERE shared_for IS NULL AND NOT is_version_pinned;

CREATE UNIQUE INDEX shares_public_pinned_unique
  ON shares (shared_by, file_id, pinned_version_id)
  WHERE shared_for IS NULL AND is_version_pinned AND pinned_version_id IS NOT NULL;

COMMIT;

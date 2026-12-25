BEGIN;

DROP INDEX IF EXISTS file_version_operations_target_upload_idx;
DROP INDEX IF EXISTS file_version_operations_cleanup_idx;

ALTER TABLE file_version_operations
  DROP CONSTRAINT file_version_operations_target;

-- The previous contract only allowed workspace_id with a logical workspace file.
UPDATE file_version_operations
SET workspace_id = NULL
WHERE target_upload_id IS NOT NULL;

ALTER TABLE file_version_operations
  ADD CONSTRAINT file_version_operations_target CHECK (
    (personal_file_id IS NOT NULL)::INTEGER
    + (workspace_file_id IS NOT NULL)::INTEGER
    + (target_upload_id IS NOT NULL)::INTEGER = 1
    AND (workspace_id IS NULL OR workspace_file_id IS NOT NULL)
  );

ALTER TABLE workspace_files
  DROP COLUMN IF EXISTS retention_updated_at,
  DROP COLUMN IF EXISTS retention_updated_by,
  DROP COLUMN IF EXISTS version_retention_seconds;

ALTER TABLE files
  DROP COLUMN IF EXISTS retention_updated_at,
  DROP COLUMN IF EXISTS retention_updated_by,
  DROP COLUMN IF EXISTS version_retention_seconds;

COMMIT;

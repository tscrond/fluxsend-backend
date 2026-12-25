BEGIN;

ALTER TABLE workspaces
  DROP COLUMN IF EXISTS retention_updated_at,
  DROP COLUMN IF EXISTS retention_updated_by,
  DROP COLUMN IF EXISTS version_retention_seconds,
  DROP COLUMN IF EXISTS max_file_versions;

COMMIT;

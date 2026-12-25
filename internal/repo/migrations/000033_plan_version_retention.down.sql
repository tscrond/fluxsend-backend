BEGIN;

ALTER TABLE plans
  DROP COLUMN IF EXISTS version_retention_seconds,
  DROP COLUMN IF EXISTS max_file_versions;

COMMIT;

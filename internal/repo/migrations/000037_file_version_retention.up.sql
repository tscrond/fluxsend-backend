BEGIN;

ALTER TABLE files
  ADD COLUMN version_retention_seconds BIGINT,
  ADD COLUMN retention_updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
  ADD COLUMN retention_updated_at TIMESTAMPTZ,
  ADD CONSTRAINT files_version_retention_seconds_valid
    CHECK (version_retention_seconds IS NULL OR version_retention_seconds BETWEEN 3600 AND 31536000);

ALTER TABLE workspace_files
  ADD COLUMN version_retention_seconds BIGINT,
  ADD COLUMN retention_updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
  ADD COLUMN retention_updated_at TIMESTAMPTZ,
  ADD CONSTRAINT workspace_files_version_retention_seconds_valid
    CHECK (version_retention_seconds IS NULL OR version_retention_seconds BETWEEN 3600 AND 31536000);

-- Failed workspace uploads belong to a workspace even before a logical file exists.
ALTER TABLE file_version_operations
  DROP CONSTRAINT file_version_operations_target,
  ADD CONSTRAINT file_version_operations_target CHECK (
    (personal_file_id IS NOT NULL)::INTEGER
    + (workspace_file_id IS NOT NULL)::INTEGER
    + (target_upload_id IS NOT NULL)::INTEGER = 1
    AND (workspace_id IS NULL OR workspace_file_id IS NOT NULL OR target_upload_id IS NOT NULL)
  );

CREATE INDEX file_version_operations_cleanup_idx
  ON file_version_operations (created_at, id);

CREATE INDEX file_version_operations_target_upload_idx
  ON file_version_operations (target_upload_id)
  WHERE target_upload_id IS NOT NULL;

COMMIT;

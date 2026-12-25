BEGIN;

ALTER TABLE workspaces
  ADD COLUMN max_file_versions BIGINT,
  ADD COLUMN version_retention_seconds BIGINT,
  ADD COLUMN retention_updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
  ADD COLUMN retention_updated_at TIMESTAMPTZ,
  ADD CONSTRAINT workspaces_max_file_versions_valid
    CHECK (max_file_versions IS NULL OR max_file_versions BETWEEN 1 AND 10000),
  ADD CONSTRAINT workspaces_version_retention_seconds_valid
    CHECK (version_retention_seconds IS NULL OR version_retention_seconds BETWEEN 3600 AND 31536000);

COMMIT;

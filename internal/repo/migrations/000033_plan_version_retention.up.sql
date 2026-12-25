BEGIN;

ALTER TABLE plans
  ADD COLUMN max_file_versions BIGINT DEFAULT 50,
  ADD COLUMN version_retention_seconds BIGINT NOT NULL DEFAULT 604800,
  ADD CONSTRAINT plans_max_file_versions_valid
    CHECK (max_file_versions IS NULL OR max_file_versions BETWEEN 1 AND 10000),
  ADD CONSTRAINT plans_version_retention_seconds_valid
    CHECK (version_retention_seconds BETWEEN 3600 AND 31536000);

COMMIT;

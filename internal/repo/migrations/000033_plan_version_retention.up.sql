BEGIN;

ALTER TABLE plans
  ADD COLUMN max_file_versions BIGINT DEFAULT 50,
  ADD COLUMN version_retention_days BIGINT DEFAULT 365,
  ADD CONSTRAINT plans_max_file_versions_valid
    CHECK (max_file_versions IS NULL OR max_file_versions BETWEEN 1 AND 10000),
  ADD CONSTRAINT plans_version_retention_days_valid
    CHECK (version_retention_days IS NULL OR version_retention_days BETWEEN 1 AND 36500);

-- Existing plans with NULL values were not explicitly configured as unlimited.
UPDATE plans
SET max_file_versions = COALESCE(max_file_versions, 50),
    version_retention_days = COALESCE(version_retention_days, 365);

COMMIT;

BEGIN;

ALTER TABLE file_uploads
ADD COLUMN IF NOT EXISTS result_version_id UUID REFERENCES file_versions(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS file_uploads_result_version_idx
ON file_uploads (result_version_id)
WHERE result_version_id IS NOT NULL;

COMMIT;

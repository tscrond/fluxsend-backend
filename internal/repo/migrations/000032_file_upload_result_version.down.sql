BEGIN;

DROP INDEX IF EXISTS file_uploads_result_version_idx;

ALTER TABLE file_uploads
DROP COLUMN IF EXISTS result_version_id;

COMMIT;

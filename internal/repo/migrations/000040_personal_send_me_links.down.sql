BEGIN;

DROP INDEX IF EXISTS send_me_link_uploads_personal_file_idx;
ALTER TABLE send_me_link_uploads DROP COLUMN IF EXISTS personal_file_id;

DELETE FROM send_me_links WHERE workspace_id IS NULL;

ALTER TABLE send_me_links ALTER COLUMN workspace_id SET NOT NULL;

COMMIT;

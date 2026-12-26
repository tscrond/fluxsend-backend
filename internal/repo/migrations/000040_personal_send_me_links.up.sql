BEGIN;

ALTER TABLE send_me_links ALTER COLUMN workspace_id DROP NOT NULL;

ALTER TABLE send_me_link_uploads
  ADD COLUMN personal_file_id INTEGER REFERENCES files(id) ON DELETE SET NULL;

CREATE INDEX send_me_link_uploads_personal_file_idx
  ON send_me_link_uploads (personal_file_id)
  WHERE personal_file_id IS NOT NULL;

COMMIT;

BEGIN;

CREATE TABLE send_me_links (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  created_by UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  destination_folder TEXT NOT NULL DEFAULT '/',
  sharing_token TEXT NOT NULL UNIQUE CHECK (btrim(sharing_token) <> ''),
  expires_at TIMESTAMPTZ,
  revoked_at TIMESTAMPTZ,
  revoked_by UUID REFERENCES users(id) ON DELETE SET NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT send_me_links_destination_folder_canonical CHECK (
    destination_folder = '/'
    OR (
      destination_folder LIKE '/%'
      AND destination_folder !~ '/$'
      AND destination_folder !~ '//'
      AND destination_folder !~ '(^|/)\.{1,2}(/|$)'
      AND char_length(destination_folder) <= 1024
    )
  ),
  CONSTRAINT send_me_links_revocation_check
    CHECK ((revoked_at IS NULL) = (revoked_by IS NULL)),
  CONSTRAINT send_me_links_expiry_check
    CHECK (expires_at IS NULL OR expires_at > created_at)
);

CREATE INDEX send_me_links_workspace_created_idx
  ON send_me_links (workspace_id, created_at DESC, id DESC);

CREATE TABLE send_me_link_uploads (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  link_id UUID NOT NULL REFERENCES send_me_links(id) ON DELETE CASCADE,
  workspace_file_id UUID REFERENCES workspace_files(id) ON DELETE SET NULL,
  file_upload_id UUID REFERENCES file_uploads(id) ON DELETE SET NULL,
  file_version_id UUID REFERENCES file_versions(id) ON DELETE SET NULL,
  file_name TEXT NOT NULL CHECK (btrim(file_name) <> ''),
  size BIGINT NOT NULL DEFAULT 0 CHECK (size >= 0),
  uploaded_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX send_me_link_uploads_link_uploaded_idx
  ON send_me_link_uploads (link_id, uploaded_at DESC, id DESC);

CREATE TABLE send_me_upload_sessions (
  upload_id UUID PRIMARY KEY REFERENCES file_uploads(id) ON DELETE CASCADE,
  link_id UUID NOT NULL REFERENCES send_me_links(id) ON DELETE CASCADE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX send_me_upload_sessions_link_idx
  ON send_me_upload_sessions (link_id);

COMMIT;

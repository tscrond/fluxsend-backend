BEGIN;

CREATE TABLE IF NOT EXISTS file_versions (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  personal_file_id INTEGER REFERENCES files(id) ON DELETE CASCADE,
  workspace_file_id UUID REFERENCES workspace_files(id) ON DELETE CASCADE,
  version_number INTEGER NOT NULL CHECK (version_number > 0),
  storage_key TEXT NOT NULL CHECK (btrim(storage_key) <> ''),
  size BIGINT NOT NULL DEFAULT 0 CHECK (size >= 0),
  mime_type TEXT,
  checksum TEXT,
  created_by UUID REFERENCES users(id) ON DELETE SET NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  source_version_id UUID REFERENCES file_versions(id) ON DELETE SET NULL,
  comment TEXT,
  is_current BOOLEAN NOT NULL DEFAULT false,
  CONSTRAINT file_versions_one_parent CHECK (
    (personal_file_id IS NOT NULL)::INTEGER + (workspace_file_id IS NOT NULL)::INTEGER = 1
  )
);

CREATE UNIQUE INDEX IF NOT EXISTS file_versions_personal_number_unique
  ON file_versions (personal_file_id, version_number)
  WHERE personal_file_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS file_versions_workspace_number_unique
  ON file_versions (workspace_file_id, version_number)
  WHERE workspace_file_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS file_versions_personal_current_unique
  ON file_versions (personal_file_id)
  WHERE personal_file_id IS NOT NULL AND is_current;

CREATE UNIQUE INDEX IF NOT EXISTS file_versions_workspace_current_unique
  ON file_versions (workspace_file_id)
  WHERE workspace_file_id IS NOT NULL AND is_current;

CREATE INDEX IF NOT EXISTS file_versions_personal_history_idx
  ON file_versions (personal_file_id, version_number DESC)
  WHERE personal_file_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS file_versions_workspace_history_idx
  ON file_versions (workspace_file_id, version_number DESC)
  WHERE workspace_file_id IS NOT NULL;

INSERT INTO file_versions (
  personal_file_id,
  version_number,
  storage_key,
  size,
  mime_type,
  checksum,
  created_by,
  created_at,
  is_current
)
SELECT
  f.id,
  1,
  f.storage_mapping::TEXT,
  GREATEST(COALESCE(f.size, 0), 0),
  f.file_type,
  f.md5_checksum,
  f.owner_id,
  f.created_at,
  true
FROM files f
ON CONFLICT DO NOTHING;

INSERT INTO file_versions (
  workspace_file_id,
  version_number,
  storage_key,
  size,
  mime_type,
  checksum,
  created_by,
  created_at,
  is_current
)
SELECT
  wf.id,
  1,
  wf.workspace_id::TEXT || '/' || wf.id::TEXT,
  GREATEST(COALESCE(wf.size, 0), 0),
  wf.file_type,
  wf.md5_checksum,
  wf.uploaded_by,
  wf.created_at,
  true
FROM workspace_files wf
WHERE wf.file_type IS DISTINCT FROM 'inode/directory'
ON CONFLICT DO NOTHING;

COMMIT;

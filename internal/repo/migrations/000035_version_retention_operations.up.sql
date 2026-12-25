BEGIN;

CREATE TABLE file_version_retention_releases (
  version_id UUID PRIMARY KEY,
  version_number INTEGER NOT NULL CHECK (version_number > 0),
  scope TEXT NOT NULL CHECK (scope IN ('personal', 'workspace')),
  personal_file_id INTEGER,
  workspace_file_id UUID,
  workspace_id UUID,
  bucket TEXT NOT NULL CHECK (btrim(bucket) <> ''),
  storage_key TEXT NOT NULL CHECK (btrim(storage_key) <> ''),
  size BIGINT NOT NULL CHECK (size >= 0),
  state TEXT NOT NULL DEFAULT 'releasing' CHECK (state IN ('releasing', 'retry')),
  claim_token UUID NOT NULL,
  lease_expires_at TIMESTAMPTZ NOT NULL,
  retry_after TIMESTAMPTZ,
  attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts > 0),
  last_error_code TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT file_version_retention_release_target CHECK (
    (
      scope = 'personal'
      AND personal_file_id IS NOT NULL
      AND workspace_file_id IS NULL
      AND workspace_id IS NULL
    )
    OR (
      scope = 'workspace'
      AND personal_file_id IS NULL
      AND workspace_file_id IS NOT NULL
      AND workspace_id IS NOT NULL
    )
  )
);

CREATE INDEX file_version_retention_releases_due_idx
  ON file_version_retention_releases (state, retry_after, lease_expires_at, version_id);

CREATE TABLE file_version_operations (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  personal_file_id INTEGER REFERENCES files(id) ON DELETE CASCADE,
  workspace_file_id UUID REFERENCES workspace_files(id) ON DELETE CASCADE,
  workspace_id UUID REFERENCES workspaces(id) ON DELETE CASCADE,
  target_upload_id UUID,
  actor_kind TEXT NOT NULL CHECK (actor_kind IN ('session', 'api_key', 'worker')),
  actor_id TEXT NOT NULL CHECK (btrim(actor_id) <> '' AND char_length(actor_id) <= 160),
  actor_display TEXT NOT NULL DEFAULT '' CHECK (char_length(actor_display) <= 200),
  action TEXT NOT NULL CHECK (action IN ('upload_complete', 'restore', 'delete', 'comment_update', 'retention')),
  source_version_id UUID,
  result_version_id UUID,
  source_version_number INTEGER CHECK (source_version_number IS NULL OR source_version_number > 0),
  result_version_number INTEGER CHECK (result_version_number IS NULL OR result_version_number > 0),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  outcome TEXT NOT NULL CHECK (outcome IN ('succeeded', 'failed', 'denied', 'conflict', 'invalid')),
  reason TEXT NOT NULL DEFAULT '' CHECK (char_length(reason) <= 160),
  source TEXT NOT NULL DEFAULT '' CHECK (char_length(source) <= 80),
  correlation_id TEXT NOT NULL CHECK (char_length(correlation_id) BETWEEN 1 AND 160),
  attempt_key TEXT NOT NULL UNIQUE CHECK (char_length(attempt_key) BETWEEN 1 AND 256),
  detail JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (
    jsonb_typeof(detail) = 'object'
    AND octet_length(detail::text) <= 2048
  ),
  CONSTRAINT file_version_operations_target CHECK (
    (personal_file_id IS NOT NULL)::INTEGER
    + (workspace_file_id IS NOT NULL)::INTEGER
    + (target_upload_id IS NOT NULL)::INTEGER = 1
    AND (workspace_id IS NULL OR workspace_file_id IS NOT NULL)
  )
);

CREATE INDEX file_version_operations_personal_history_idx
  ON file_version_operations (personal_file_id, created_at DESC, id DESC)
  WHERE personal_file_id IS NOT NULL;

CREATE INDEX file_version_operations_workspace_history_idx
  ON file_version_operations (workspace_file_id, created_at DESC, id DESC)
  WHERE workspace_file_id IS NOT NULL;

CREATE INDEX file_version_operations_workspace_created_idx
  ON file_version_operations (workspace_id, created_at DESC, id DESC)
  WHERE workspace_id IS NOT NULL;

COMMIT;

BEGIN;

ALTER TABLE workspace_members
  ADD COLUMN share_permission_override BOOLEAN;

ALTER TABLE workspace_members
  ADD CONSTRAINT workspace_members_owner_share_permission_check
  CHECK (role <> 'owner' OR share_permission_override IS NULL);

CREATE TABLE workspace_shares (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  workspace_file_id UUID NOT NULL REFERENCES workspace_files(id) ON DELETE CASCADE,
  created_by UUID REFERENCES users(id) ON DELETE SET NULL,
  recipient_user_id UUID REFERENCES users(id) ON DELETE CASCADE,
  sharing_token TEXT NOT NULL UNIQUE CHECK (btrim(sharing_token) <> ''),
  expires_at TIMESTAMPTZ NOT NULL,
  password_hash TEXT,
  failed_attempts INTEGER NOT NULL DEFAULT 0 CHECK (failed_attempts >= 0),
  received_seen_at TIMESTAMPTZ,
  revoked_at TIMESTAMPTZ,
  revoked_by UUID REFERENCES users(id) ON DELETE SET NULL,
  is_version_pinned BOOLEAN NOT NULL DEFAULT false,
  pinned_version_id UUID REFERENCES file_versions(id) ON DELETE SET NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT workspace_shares_unpinned_version_check
    CHECK (pinned_version_id IS NULL OR is_version_pinned),
  CONSTRAINT workspace_shares_revocation_check
    CHECK ((revoked_at IS NULL) = (revoked_by IS NULL))
);

CREATE INDEX workspace_shares_workspace_active_idx
  ON workspace_shares (workspace_id, created_at DESC)
  WHERE revoked_at IS NULL;

CREATE INDEX workspace_shares_owner_quota_idx
  ON workspace_shares (created_at DESC, workspace_id);

CREATE INDEX workspace_shares_recipient_idx
  ON workspace_shares (recipient_user_id, created_at DESC)
  WHERE recipient_user_id IS NOT NULL;

ALTER TABLE api_key_scopes
  DROP CONSTRAINT IF EXISTS api_key_scopes_scope_check;

ALTER TABLE api_key_scopes
  ADD CONSTRAINT api_key_scopes_scope_check CHECK (
    scope IN (
      'private_files:read',
      'private_files:write',
      'private_files:delete',
      'private_files:share',
      'workspaces:read',
      'workspaces:write',
      'workspaces:delete',
      'workspaces:members:read',
      'workspaces:members:manage',
      'workspaces:invites:manage',
      'workspaces:files:read',
      'workspaces:files:write',
      'workspaces:files:delete',
      'workspaces:shares:read',
      'workspaces:shares:write',
      'workspaces:shares:delete'
    )
  );

ALTER TABLE file_version_operations
  DROP CONSTRAINT IF EXISTS file_version_operations_action_check;

ALTER TABLE file_version_operations
  ADD CONSTRAINT file_version_operations_action_check CHECK (
    action IN (
      'upload_complete',
      'restore',
      'delete',
      'comment_update',
      'retention',
      'share_create',
      'share_revoke'
    )
  );

COMMIT;

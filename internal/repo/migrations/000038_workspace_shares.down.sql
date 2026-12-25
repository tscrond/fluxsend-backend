BEGIN;

DELETE FROM file_version_operations
WHERE action IN ('share_create', 'share_revoke');

ALTER TABLE file_version_operations
  DROP CONSTRAINT IF EXISTS file_version_operations_action_check;

ALTER TABLE file_version_operations
  ADD CONSTRAINT file_version_operations_action_check CHECK (
    action IN ('upload_complete', 'restore', 'delete', 'comment_update', 'retention')
  );

DELETE FROM api_key_scopes
WHERE scope IN ('workspaces:shares:read', 'workspaces:shares:write', 'workspaces:shares:delete');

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
      'workspaces:files:delete'
    )
  );

DROP TABLE workspace_shares;

ALTER TABLE workspace_members
  DROP CONSTRAINT workspace_members_owner_share_permission_check,
  DROP COLUMN share_permission_override;

COMMIT;

-- name: CreateWorkspace :one
INSERT INTO workspaces
(slug, name, owner_id)
VALUES ($1, $2, $3)
RETURNING *;

-- name: CreateWorkspaceMember :one
INSERT INTO workspace_members
(workspace_id, user_id, role)
VALUES ($1, $2, $3)
RETURNING workspace_id, user_id, role, joined_at;

-- name: GetWorkspaceBySlug :one
SELECT * FROM workspaces
WHERE slug = $1;

-- name: GetWorkspaceById :one
SELECT id, slug, name, owner_id, created_at FROM workspaces
WHERE id = $1;

-- name: DeleteWorkspace :one
DELETE FROM workspaces
WHERE id = $1
RETURNING *;

-- name: RenameWorkspace :one
UPDATE workspaces
SET name = $2
WHERE id = $1
RETURNING *;

-- name: RenameWorkspaceWithSlug :one
UPDATE workspaces
SET name = $2, slug = $3
WHERE id = $1
RETURNING *;

-- name: GetUserWorkspaces :many
SELECT workspaces.id, workspaces.slug, workspaces.name, workspaces.owner_id, workspaces.created_at, workspace_members.role
FROM workspaces
JOIN workspace_members ON workspaces.id = workspace_members.workspace_id
WHERE workspace_members.user_id = $1;

-- name: ListWorkspaceIDsByOwner :many
SELECT id FROM workspaces WHERE owner_id = $1;

-- name: GetWorkspaceMembers :many
SELECT u.user_email, u.id, wm.role, wm.joined_at, wm.share_permission_override
FROM workspace_members wm
JOIN users u ON u.id = wm.user_id
WHERE wm.workspace_id = $1;

-- name: GetWorkspaceMember :one
SELECT * FROM workspace_members
WHERE workspace_id = $1 AND user_id = $2;

-- name: DeleteWorkspaceMember :exec
DELETE FROM workspace_members
WHERE workspace_id = $1 AND user_id = $2;

-- name: GetWorkspaceInvites :many
SELECT * FROM workspace_invites
WHERE workspace_id = $1;

-- name: CreateWorkspaceInvite :one
INSERT INTO workspace_invites
(workspace_id, email, token, role)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: DeleteWorkspaceInvite :exec
DELETE FROM workspace_invites
WHERE id = $1;

-- name: DeleteWorkspaceInviteByToken :exec
DELETE FROM workspace_invites
WHERE token = $1;

-- name: GetWorkspaceInviteByToken :one
SELECT * FROM workspace_invites
WHERE token = $1;

-- name: GetUserInvitesByEmail :many
SELECT wi.id, wi.workspace_id, wi.email, wi.token, wi.role, wi.expires_at,
       w.name AS workspace_name, w.slug AS workspace_slug
FROM workspace_invites wi
JOIN workspaces w ON w.id = wi.workspace_id
WHERE wi.email = $1 AND wi.expires_at > now();

-- name: GetUserWorkspaceRole :one
SELECT role FROM workspace_members
WHERE workspace_id = $1 AND user_id = $2;

-- name: LockWorkspace :one
SELECT id FROM workspaces
WHERE id = $1
FOR UPDATE;

-- name: CountWorkspaceOwners :one
SELECT COUNT(*) FROM workspace_members
WHERE workspace_id = $1 AND role = 'owner';

-- name: UpdateWorkspaceMemberRole :exec
UPDATE workspace_members
SET role = $1
WHERE workspace_id = $2 AND user_id = $3;

-- name: ClearWorkspaceMemberSharePermissionForOwnerPromotion :exec
UPDATE workspace_members
SET share_permission_override = NULL
WHERE workspace_id = $1
  AND user_id = $2
  AND role <> 'owner';

-- name: GetWorkspaceSharePermission :one
SELECT
  CASE
    WHEN wm.role = 'owner' THEN true
    ELSE COALESCE(wm.share_permission_override, wm.role IN ('admin', 'editor'))
  END::BOOLEAN AS can_share
FROM workspace_members wm
JOIN workspaces w ON w.id = wm.workspace_id
WHERE wm.workspace_id = $1 AND wm.user_id = $2;

-- name: UpdateWorkspaceMemberSharePermission :execrows
UPDATE workspace_members wm
SET share_permission_override = sqlc.arg(share_permission_override)
FROM workspaces w
WHERE wm.workspace_id = $1
  AND wm.user_id = $2
  AND w.id = wm.workspace_id
  AND wm.role <> 'owner'
  AND EXISTS (
    SELECT 1
    FROM workspace_members caller
    WHERE caller.workspace_id = wm.workspace_id
      AND caller.user_id = sqlc.arg(caller_id)
      AND caller.role IN ('owner', 'admin')
  );

-- name: CheckWorkspacesPerUserQuota :one
SELECT (
    (
        SELECT COUNT(*)
        FROM workspaces
        WHERE owner_id = $1
    ) + 1
) > p.max_user_workspaces AS workspaces_exceeded
FROM users u
JOIN plans p ON u.plan_id = p.id
WHERE u.id = $1;

-- name: CheckWorkspaceResourceQuota :one
WITH plan AS (
    SELECT
        p.max_files_workspace,
        p.max_total_storage_bytes_workspace,
        p.max_users_workspace,
	        p.max_workspace_folders,
	        p.max_workspace_api_keys
    FROM workspaces w
    JOIN users u ON u.id = w.owner_id
    JOIN plans p ON u.plan_id = p.id
    WHERE w.id = $1
),
usage AS (
    SELECT
        COUNT(*) FILTER (WHERE file_type != 'inode/directory') AS file_count,
        COUNT(*) FILTER (WHERE file_type = 'inode/directory')  AS folder_count
    FROM workspace_files
    WHERE workspace_id = $1
),
storage_usage AS (
    SELECT
        COALESCE(SUM(fv.size), 0)::BIGINT AS total_bytes,
        COALESCE(SUM(fv.size) FILTER (WHERE fv.is_current), 0)::BIGINT AS current_bytes
    FROM file_versions fv
    JOIN workspace_files wf ON wf.id = fv.workspace_file_id
    WHERE wf.workspace_id = $1
),
members AS (
    SELECT COUNT(*) AS member_count
    FROM workspace_members
    WHERE workspace_id = $1
),
api_keys AS (
    SELECT COUNT(*) AS api_key_count
    FROM api_key_workspaces akw
    JOIN api_keys ak ON ak.id = akw.api_key_id
    WHERE akw.workspace_id = $1
		AND ak.revoked_at IS NULL
)
SELECT
    (u.file_count   + sqlc.arg(incoming_files)::BIGINT   > pl.max_files_workspace)              AS files_exceeded,
    (su.total_bytes + sqlc.arg(incoming_bytes)::BIGINT   > pl.max_total_storage_bytes_workspace) AS storage_exceeded,
    (u.folder_count + sqlc.arg(incoming_folders)::BIGINT > pl.max_workspace_folders)            AS folders_exceeded,
    (m.member_count + sqlc.arg(incoming_members)::BIGINT > pl.max_users_workspace)              AS users_exceeded,
    (a.api_key_count >= pl.max_workspace_api_keys)                        AS api_keys_exceeded,
    su.total_bytes,
    su.current_bytes,
    (su.total_bytes - su.current_bytes)::BIGINT AS history_bytes,
    pl.max_total_storage_bytes_workspace
FROM usage u, storage_usage su, plan pl, members m, api_keys a;

-- name: GetWorkspaceQuotaDetails :one
WITH plan AS (
    SELECT
        p.max_files_workspace,
        p.max_total_storage_bytes_workspace,
        p.max_users_workspace,
	        p.max_workspace_folders,
	        p.max_workspace_api_keys
    FROM workspaces w
    JOIN users u ON u.id = w.owner_id
    JOIN plans p ON u.plan_id = p.id
    WHERE w.id = $1
),
usage AS (
    SELECT
        COUNT(*) FILTER (WHERE file_type != 'inode/directory') AS file_count,
        COUNT(*) FILTER (WHERE file_type = 'inode/directory')  AS folder_count
    FROM workspace_files
    WHERE workspace_id = $1
),
storage_usage AS (
    SELECT
        COALESCE(SUM(fv.size), 0)::BIGINT                              AS total_bytes,
        COALESCE(SUM(fv.size) FILTER (WHERE fv.is_current), 0)::BIGINT AS current_bytes
    FROM file_versions fv
    JOIN workspace_files wf ON wf.id = fv.workspace_file_id
    WHERE wf.workspace_id = $1
),
members AS (
    SELECT COUNT(*) AS member_count
    FROM workspace_members
    WHERE workspace_id = $1
),
api_keys AS (
    SELECT COUNT(*) AS api_key_count
    FROM api_key_workspaces akw
    JOIN api_keys ak ON ak.id = akw.api_key_id
    WHERE akw.workspace_id = $1
		AND ak.revoked_at IS NULL
)
SELECT
    u.file_count,
    su.total_bytes,
    su.current_bytes,
    (su.total_bytes - su.current_bytes)::BIGINT AS history_bytes,
    u.folder_count,
    m.member_count,
	a.api_key_count,
    pl.max_files_workspace,
    pl.max_total_storage_bytes_workspace,
    pl.max_users_workspace,
	pl.max_workspace_folders,
	pl.max_workspace_api_keys
FROM usage u, storage_usage su, plan pl, members m, api_keys a;

-- name: CheckWorkspaceAPIKeyQuota :one
SELECT (
    SELECT COUNT(*)
    FROM api_key_workspaces akw
    JOIN api_keys ak ON ak.id = akw.api_key_id
    WHERE akw.workspace_id = $1
		AND ak.revoked_at IS NULL
) >= p.max_workspace_api_keys AS api_keys_exceeded
FROM workspaces w
JOIN users u ON u.id = w.owner_id
JOIN plans p ON u.plan_id = p.id
WHERE w.id = $1;

-- name: GetWorkspaceRetentionPolicy :one
SELECT
    w.owner_id,
    w.max_file_versions,
    w.version_retention_seconds,
    w.retention_updated_by,
    w.retention_updated_at,
    p.max_file_versions AS plan_max_file_versions,
    p.version_retention_seconds AS plan_version_retention_seconds
FROM workspaces w
JOIN users u ON u.id = w.owner_id
LEFT JOIN plans p ON p.id = u.plan_id
WHERE w.id = $1;

-- name: UpdateWorkspaceRetention :exec
UPDATE workspaces
SET max_file_versions = sqlc.narg(max_file_versions),
    version_retention_seconds = sqlc.narg(version_retention_seconds),
    retention_updated_by = $2,
    retention_updated_at = now()
WHERE id = $1;

-- name: LockWorkspaceForShareMutation :one
SELECT w.owner_id
FROM workspaces w
WHERE w.id = $1
FOR UPDATE;

-- name: LockWorkspaceOwner :one
SELECT id
FROM users
WHERE id = $1
FOR UPDATE;

-- name: GetWorkspaceShareFile :one
SELECT id, workspace_id, uploaded_by, file_name, file_type, size, md5_checksum, path, created_at
FROM workspace_files
WHERE id = $1
  AND workspace_id = $2
  AND file_type IS DISTINCT FROM 'inode/directory';

-- name: GetWorkspaceShareVersion :one
SELECT *
FROM file_versions
WHERE id = $1
  AND workspace_file_id = $2;

-- name: InsertWorkspaceShare :one
INSERT INTO workspace_shares (
  workspace_id,
  workspace_file_id,
  created_by,
  recipient_user_id,
  sharing_token,
  expires_at,
  password_hash,
  is_version_pinned,
  pinned_version_id
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: ListWorkspaceShares :many
SELECT
  ws.id,
  ws.workspace_id,
  ws.workspace_file_id,
  ws.created_by,
  ws.recipient_user_id,
  ws.sharing_token,
  ws.expires_at,
  (ws.password_hash IS NOT NULL)::BOOLEAN AS password_protected,
  ws.failed_attempts,
  ws.received_seen_at,
  ws.revoked_at,
  ws.revoked_by,
  ws.is_version_pinned,
  ws.pinned_version_id,
  ws.created_at,
  wf.file_name,
  wf.path,
  COALESCE(creator.user_email, '')::TEXT AS creator_email,
  COALESCE(recipient.user_email, '')::TEXT AS recipient_email,
  pinned_version.version_number AS pinned_version_number
FROM workspace_shares ws
JOIN workspace_files wf
  ON wf.id = ws.workspace_file_id
  AND wf.workspace_id = ws.workspace_id
LEFT JOIN users creator ON creator.id = ws.created_by
LEFT JOIN users recipient ON recipient.id = ws.recipient_user_id
LEFT JOIN file_versions pinned_version
  ON pinned_version.id = ws.pinned_version_id
  AND pinned_version.workspace_file_id = ws.workspace_file_id
WHERE ws.workspace_id = $1
  AND ws.revoked_at IS NULL
  AND EXISTS (
    SELECT 1
    FROM workspace_members wm
    WHERE wm.workspace_id = ws.workspace_id
      AND wm.user_id = sqlc.arg(actor_id)
      AND (
        wm.role = 'owner'
        OR COALESCE(wm.share_permission_override, wm.role IN ('admin', 'editor'))
      )
  )
ORDER BY ws.created_at DESC, ws.id DESC;

-- name: RevokeWorkspaceShare :one
UPDATE workspace_shares ws
SET revoked_at = NOW(),
    revoked_by = sqlc.arg(actor_id)
FROM workspace_members wm
WHERE ws.id = sqlc.arg(share_id)
  AND ws.workspace_id = sqlc.arg(workspace_id)
  AND ws.revoked_at IS NULL
  AND wm.workspace_id = ws.workspace_id
  AND wm.user_id = sqlc.arg(actor_id)
  AND (
    wm.role = 'owner'
    OR COALESCE(wm.share_permission_override, wm.role IN ('admin', 'editor'))
  )
RETURNING ws.id, ws.workspace_id, ws.workspace_file_id, ws.created_by, ws.recipient_user_id,
          ws.sharing_token, ws.expires_at, ws.password_hash, ws.failed_attempts,
          ws.received_seen_at, ws.revoked_at, ws.revoked_by, ws.is_version_pinned,
          ws.pinned_version_id, ws.created_at;

-- name: GetPublicWorkspaceShareTarget :one
SELECT
  ws.id,
  ws.workspace_id,
  ws.workspace_file_id,
  ws.sharing_token,
  ws.expires_at,
  ws.password_hash,
  ws.failed_attempts,
  ws.is_version_pinned,
  wf.file_name,
  COALESCE(fv.mime_type, wf.file_type, '')::TEXT AS file_type,
  fv.id AS version_id,
  fv.storage_key,
  fv.version_number,
  fv.size,
  fv.checksum
FROM workspace_shares ws
JOIN workspace_files wf
  ON wf.id = ws.workspace_file_id
  AND wf.workspace_id = ws.workspace_id
JOIN file_versions fv
  ON fv.workspace_file_id = ws.workspace_file_id
  AND (
    (ws.is_version_pinned AND ws.pinned_version_id IS NOT NULL AND fv.id = ws.pinned_version_id)
    OR (NOT ws.is_version_pinned AND fv.is_current)
  )
WHERE ws.sharing_token = $1
  AND ws.recipient_user_id IS NULL
  AND ws.revoked_at IS NULL;

-- name: GetTargetedWorkspaceShareTarget :one
SELECT
  ws.id,
  ws.workspace_id,
  ws.workspace_file_id,
  ws.sharing_token,
  ws.expires_at,
  ws.password_hash,
  ws.failed_attempts,
  ws.received_seen_at,
  ws.is_version_pinned,
  wf.file_name,
  COALESCE(fv.mime_type, wf.file_type, '')::TEXT AS file_type,
  fv.id AS version_id,
  fv.storage_key,
  fv.version_number,
  fv.size,
  fv.checksum
FROM workspace_shares ws
JOIN workspace_files wf
  ON wf.id = ws.workspace_file_id
  AND wf.workspace_id = ws.workspace_id
JOIN file_versions fv
  ON fv.workspace_file_id = ws.workspace_file_id
  AND (
    (ws.is_version_pinned AND ws.pinned_version_id IS NOT NULL AND fv.id = ws.pinned_version_id)
    OR (NOT ws.is_version_pinned AND fv.is_current)
  )
WHERE ws.sharing_token = $1
  AND ws.recipient_user_id = $2
  AND ws.revoked_at IS NULL;

-- name: GetWorkspaceShareExpirationAndRecipient :one
SELECT expires_at, recipient_user_id
FROM workspace_shares
WHERE sharing_token = $1
  AND revoked_at IS NULL;

-- name: IncrementWorkspaceShareFailedAttempts :one
UPDATE workspace_shares
SET failed_attempts = failed_attempts + 1
WHERE sharing_token = $1
  AND revoked_at IS NULL
RETURNING failed_attempts;

-- name: MarkWorkspaceShareReceived :exec
UPDATE workspace_shares
SET received_seen_at = COALESCE(received_seen_at, NOW())
WHERE sharing_token = $1
  AND recipient_user_id = $2
  AND revoked_at IS NULL;

-- name: CreateSendMeLink :one
INSERT INTO send_me_links (
  workspace_id,
  created_by,
  destination_folder,
  sharing_token,
  expires_at
)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: GetSendMeLinkByToken :one
SELECT
  l.id,
  l.workspace_id,
  l.created_by,
  l.destination_folder,
  l.sharing_token,
  l.expires_at,
  l.revoked_at,
  l.revoked_by,
  l.created_at,
  COALESCE(w.name, '')::TEXT AS workspace_name,
  COALESCE(wp.max_file_size_bytes, cp.max_file_size_bytes, 0)::BIGINT AS max_file_size_bytes
FROM send_me_links l
LEFT JOIN workspaces w ON w.id = l.workspace_id
LEFT JOIN users owner ON owner.id = w.owner_id
LEFT JOIN plans wp ON wp.id = owner.plan_id
LEFT JOIN users creator ON creator.id = l.created_by
LEFT JOIN plans cp ON cp.id = creator.plan_id
WHERE l.sharing_token = $1;

-- name: GetSendMeLinkByID :one
SELECT
  l.id,
  l.workspace_id,
  l.created_by,
  l.destination_folder,
  l.sharing_token,
  l.expires_at,
  l.revoked_at,
  l.revoked_by,
  l.created_at,
  COALESCE(creator.user_email, '')::TEXT AS creator_email,
  (
    SELECT COUNT(*)::BIGINT
    FROM send_me_link_uploads u
    WHERE u.link_id = l.id
  ) AS upload_count,
  (
    SELECT COALESCE(MAX(u.uploaded_at), '1970-01-01T00:00:00Z'::TIMESTAMPTZ)::TIMESTAMPTZ
    FROM send_me_link_uploads u
    WHERE u.link_id = l.id
  ) AS last_uploaded_at
FROM send_me_links l
LEFT JOIN users creator ON creator.id = l.created_by
WHERE l.id = $1
  AND l.workspace_id = $2;

-- name: ListSendMeLinks :many
SELECT
  l.id,
  l.workspace_id,
  l.created_by,
  l.destination_folder,
  l.sharing_token,
  l.expires_at,
  l.revoked_at,
  l.revoked_by,
  l.created_at,
  COALESCE(creator.user_email, '')::TEXT AS creator_email,
  COUNT(u.id)::BIGINT AS upload_count,
  COALESCE(MAX(u.uploaded_at), '1970-01-01T00:00:00Z'::TIMESTAMPTZ)::TIMESTAMPTZ AS last_uploaded_at
FROM send_me_links l
LEFT JOIN users creator ON creator.id = l.created_by
LEFT JOIN send_me_link_uploads u ON u.link_id = l.id
WHERE l.workspace_id = $1
  AND EXISTS (
    SELECT 1
    FROM workspace_members wm
    WHERE wm.workspace_id = l.workspace_id
      AND wm.user_id = sqlc.arg(actor_id)
      AND (
        wm.role = 'owner'
        OR COALESCE(wm.share_permission_override, wm.role IN ('admin', 'editor'))
      )
  )
GROUP BY l.id, creator.user_email
ORDER BY l.created_at DESC, l.id DESC;

-- name: RevokeSendMeLink :one
UPDATE send_me_links l
SET revoked_at = NOW(),
    revoked_by = sqlc.arg(actor_id)
FROM workspace_members wm
WHERE l.id = sqlc.arg(link_id)
  AND l.workspace_id = sqlc.arg(workspace_id)
  AND l.revoked_at IS NULL
  AND wm.workspace_id = l.workspace_id
  AND wm.user_id = sqlc.arg(actor_id)
  AND (
    wm.role = 'owner'
    OR COALESCE(wm.share_permission_override, wm.role IN ('admin', 'editor'))
  )
RETURNING l.id, l.workspace_id, l.created_by, l.destination_folder, l.sharing_token,
          l.expires_at, l.revoked_at, l.revoked_by, l.created_at;

-- name: GetPersonalSendMeLinkByID :one
SELECT
  l.id,
  l.workspace_id,
  l.created_by,
  l.destination_folder,
  l.sharing_token,
  l.expires_at,
  l.revoked_at,
  l.revoked_by,
  l.created_at,
  COALESCE(creator.user_email, '')::TEXT AS creator_email,
  (
    SELECT COUNT(*)::BIGINT
    FROM send_me_link_uploads u
    WHERE u.link_id = l.id
  ) AS upload_count,
  (
    SELECT COALESCE(MAX(u.uploaded_at), '1970-01-01T00:00:00Z'::TIMESTAMPTZ)::TIMESTAMPTZ
    FROM send_me_link_uploads u
    WHERE u.link_id = l.id
  ) AS last_uploaded_at
FROM send_me_links l
LEFT JOIN users creator ON creator.id = l.created_by
WHERE l.id = $1
  AND l.workspace_id IS NULL
  AND l.created_by = $2;

-- name: ListPersonalSendMeLinks :many
SELECT
  l.id,
  l.workspace_id,
  l.created_by,
  l.destination_folder,
  l.sharing_token,
  l.expires_at,
  l.revoked_at,
  l.revoked_by,
  l.created_at,
  COALESCE(creator.user_email, '')::TEXT AS creator_email,
  COUNT(u.id)::BIGINT AS upload_count,
  COALESCE(MAX(u.uploaded_at), '1970-01-01T00:00:00Z'::TIMESTAMPTZ)::TIMESTAMPTZ AS last_uploaded_at
FROM send_me_links l
LEFT JOIN users creator ON creator.id = l.created_by
LEFT JOIN send_me_link_uploads u ON u.link_id = l.id
WHERE l.workspace_id IS NULL
  AND l.created_by = $1
GROUP BY l.id, creator.user_email
ORDER BY l.created_at DESC, l.id DESC;

-- name: RevokePersonalSendMeLink :one
UPDATE send_me_links l
SET revoked_at = NOW(),
    revoked_by = sqlc.arg(actor_id)
WHERE l.id = sqlc.arg(link_id)
  AND l.workspace_id IS NULL
  AND l.created_by = sqlc.arg(actor_id)
  AND l.revoked_at IS NULL
RETURNING l.id, l.workspace_id, l.created_by, l.destination_folder, l.sharing_token,
          l.expires_at, l.revoked_at, l.revoked_by, l.created_at;

-- name: ListSendMeLinkUploads :many
SELECT
  id,
  link_id,
  workspace_file_id,
  personal_file_id,
  file_upload_id,
  file_version_id,
  file_name,
  size,
  uploaded_at
FROM send_me_link_uploads
WHERE link_id = $1
ORDER BY uploaded_at DESC, id DESC;

-- name: InsertSendMeLinkUpload :one
INSERT INTO send_me_link_uploads (
  link_id,
  workspace_file_id,
  personal_file_id,
  file_upload_id,
  file_version_id,
  file_name,
  size
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: CreateSendMeUploadSession :one
INSERT INTO send_me_upload_sessions (
  upload_id,
  link_id
)
VALUES ($1, $2)
RETURNING *;

-- name: GetSendMeUploadSession :one
SELECT upload_id, link_id, created_at
FROM send_me_upload_sessions
WHERE upload_id = $1;

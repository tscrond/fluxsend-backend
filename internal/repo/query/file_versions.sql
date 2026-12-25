-- name: InsertFileVersion :one
INSERT INTO file_versions (
  id,
  personal_file_id,
  workspace_file_id,
  version_number,
  storage_key,
  size,
  mime_type,
  checksum,
  created_by,
  source_version_id,
  comment,
  is_current
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING *;

-- name: ClearCurrentPersonalFileVersion :exec
UPDATE file_versions
SET is_current = false
WHERE personal_file_id = $1
  AND is_current;

-- name: ClearCurrentWorkspaceFileVersion :exec
UPDATE file_versions
SET is_current = false
WHERE workspace_file_id = $1
  AND is_current;

-- name: GetCurrentPersonalFileVersion :one
SELECT * FROM file_versions
WHERE personal_file_id = $1
  AND is_current;

-- name: GetCurrentWorkspaceFileVersion :one
SELECT * FROM file_versions
WHERE workspace_file_id = $1
  AND is_current;

-- name: GetLatestPersonalFileVersionNumber :one
SELECT COALESCE(MAX(version_number), 0)::INTEGER
FROM file_versions
WHERE personal_file_id = $1;

-- name: GetLatestWorkspaceFileVersionNumber :one
SELECT COALESCE(MAX(version_number), 0)::INTEGER
FROM file_versions
WHERE workspace_file_id = $1;

-- name: GetPersonalFileVersion :one
SELECT * FROM file_versions
WHERE personal_file_id = $1
  AND id = $2;

-- name: GetPersonalFileVersionByID :one
SELECT * FROM file_versions
WHERE id = $1
  AND personal_file_id IS NOT NULL;

-- name: GetWorkspaceFileVersion :one
SELECT * FROM file_versions
WHERE workspace_file_id = $1
  AND id = $2;

-- name: GetWorkspaceFileVersionByID :one
SELECT * FROM file_versions
WHERE id = $1
  AND workspace_file_id IS NOT NULL;

-- name: ListPersonalFileVersions :many
SELECT
  fv.*,
  COALESCE(u.user_email, '') AS uploader_email
FROM file_versions fv
LEFT JOIN users u ON u.id = fv.created_by
WHERE fv.personal_file_id = $1
  AND (sqlc.arg(before_version_number)::INTEGER = 0 OR fv.version_number < sqlc.arg(before_version_number))
ORDER BY fv.version_number DESC
LIMIT sqlc.arg(row_limit);

-- name: GetOldestRemovablePersonalFileVersion :one
SELECT
  fv.id AS version_id,
  fv.personal_file_id,
  f.file_name,
  fv.version_number,
  fv.size,
  fv.created_at
FROM file_versions fv
JOIN files f ON f.id = fv.personal_file_id
WHERE f.owner_id = $1
  AND NOT fv.is_current
  AND (
    NOT sqlc.arg(exclude_version_id)::BOOLEAN
    OR fv.id <> sqlc.arg(excluded_version_id)
  )
ORDER BY fv.created_at, fv.version_number, fv.id
LIMIT 1;

-- name: ListWorkspaceFileVersions :many
SELECT
  fv.*,
  COALESCE(u.user_email, '') AS uploader_email
FROM file_versions fv
LEFT JOIN users u ON u.id = fv.created_by
WHERE fv.workspace_file_id = $1
  AND (sqlc.arg(before_version_number)::INTEGER = 0 OR fv.version_number < sqlc.arg(before_version_number))
ORDER BY fv.version_number DESC
LIMIT sqlc.arg(row_limit);

-- name: GetOldestRemovableWorkspaceFileVersion :one
SELECT
  fv.id AS version_id,
  fv.workspace_file_id,
  wf.file_name,
  fv.version_number,
  fv.size,
  fv.created_at
FROM file_versions fv
JOIN workspace_files wf ON wf.id = fv.workspace_file_id
WHERE wf.workspace_id = $1
  AND NOT fv.is_current
  AND (
    sqlc.arg(can_delete_any)::BOOLEAN
    OR wf.uploaded_by = sqlc.arg(caller_id)
  )
  AND (
    NOT sqlc.arg(exclude_version_id)::BOOLEAN
    OR fv.id <> sqlc.arg(excluded_version_id)
  )
ORDER BY fv.created_at, fv.version_number, fv.id
LIMIT 1;

-- name: DeletePersonalFileVersion :execrows
DELETE FROM file_versions
WHERE personal_file_id = $1
  AND id = $2
  AND NOT is_current;

-- name: DeleteWorkspaceFileVersion :execrows
DELETE FROM file_versions
WHERE workspace_file_id = $1
  AND id = $2
  AND NOT is_current;

-- name: SetPersonalFileVersionComment :one
UPDATE file_versions
SET comment = NULLIF(sqlc.arg(comment), '')
WHERE personal_file_id = $1
  AND id = $2
RETURNING *;

-- name: SetWorkspaceFileVersionComment :one
UPDATE file_versions
SET comment = NULLIF(sqlc.arg(comment), '')
WHERE workspace_file_id = $1
  AND id = $2
RETURNING *;

-- name: ListPersonalFileVersionStorageKeys :many
SELECT storage_key
FROM file_versions
WHERE personal_file_id = $1
ORDER BY version_number;

-- name: ListWorkspaceFileVersionStorageKeys :many
SELECT storage_key
FROM file_versions
WHERE workspace_file_id = $1
ORDER BY version_number;

-- name: ListAllWorkspaceFileVersionStorageKeys :many
SELECT storage_key
FROM file_versions
WHERE workspace_file_id = $1;

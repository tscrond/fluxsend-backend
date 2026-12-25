-- name: InsertFile :one
INSERT INTO files (owner_id, file_name, file_type, size, md5_checksum, private_download_token, storage_mapping)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- -- name: InsertFileReturningID :one
-- INSERT INTO files (owner_id, file_name, file_type, size, md5_checksum, private_download_token)
-- VALUES ($1, $2, $3, $4, $5, $6)
-- ON CONFLICT (owner_id, md5_checksum) DO NOTHING
-- RETURNING id;

-- name: GetFilesByOwner :many
SELECT * FROM files WHERE owner_id = $1;

-- name: GetFilesWithCurrentVersionsByOwner :many
SELECT f.*,
       COALESCE(fv.version_number, 0)::INTEGER AS current_version_number
FROM files f
LEFT JOIN file_versions fv
  ON fv.personal_file_id = f.id
 AND fv.is_current
WHERE f.owner_id = $1;

-- name: GetFileByOwnerAndName :one
SELECT id, file_name, md5_checksum, storage_mapping
FROM files
WHERE owner_id = $1 AND file_name = $2;

-- name: GetFileByOwnerAndID :one
SELECT * FROM files
WHERE owner_id = $1 AND id = $2;

-- name: LockFileByOwnerAndName :one
SELECT * FROM files
WHERE owner_id = $1 AND file_name = $2
FOR UPDATE;

-- name: GetFileById :one
SELECT * FROM files WHERE id = $1;

-- name: GetFileIdFromToken :one
SELECT id FROM files WHERE private_download_token = $1;

-- name: DeleteFileByNameAndId :exec
DELETE FROM files WHERE owner_id = $1 AND file_name = $2;

-- name: GetFileFromChecksum :one
SELECT id
FROM files
WHERE owner_id = $1
	AND md5_checksum = $2
ORDER BY id
LIMIT 1;

-- name: UpdateFileNameByOwnerAndName :exec
UPDATE files
SET file_name = $1
WHERE owner_id = $2 AND file_name = $3;

-- name: UpdateFileNameByID :exec
UPDATE files
SET file_name = $1
WHERE id = $2;

-- name: UpdateFileCurrentContent :exec
UPDATE files
SET
  file_type = $2,
  size = $3,
  md5_checksum = $4,
  storage_mapping = $5
WHERE id = $1;

-- name: LockFileByIDAndOwner :one
SELECT * FROM files
WHERE id = $1 AND owner_id = $2
FOR UPDATE;

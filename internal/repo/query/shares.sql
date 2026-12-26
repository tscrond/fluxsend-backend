-- name: InsertShare :one
INSERT INTO shares (shared_by, shared_for, file_id, expires_at, sharing_token)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (shared_by, shared_for, file_id)
WHERE shared_for IS NOT NULL AND NOT is_version_pinned
DO UPDATE
SET expires_at = EXCLUDED.expires_at, password_hash = NULL
RETURNING *;

-- name: InsertShareWithPassword :one
INSERT INTO shares (shared_by, shared_for, file_id, expires_at, sharing_token, password_hash)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (shared_by, shared_for, file_id)
WHERE shared_for IS NOT NULL AND NOT is_version_pinned
DO UPDATE
SET expires_at = EXCLUDED.expires_at, password_hash = EXCLUDED.password_hash, failed_attempts = 0
RETURNING *;

-- name: InsertPinnedShare :one
INSERT INTO shares (
    shared_by, shared_for, file_id, expires_at, sharing_token,
    is_version_pinned, pinned_version_id
)
VALUES ($1, $2, $3, $4, $5, true, $6)
ON CONFLICT (shared_by, shared_for, file_id, pinned_version_id)
WHERE shared_for IS NOT NULL AND is_version_pinned AND pinned_version_id IS NOT NULL
DO UPDATE SET expires_at = EXCLUDED.expires_at, password_hash = NULL
RETURNING *;

-- name: InsertPinnedShareWithPassword :one
INSERT INTO shares (
    shared_by, shared_for, file_id, expires_at, sharing_token, password_hash,
    is_version_pinned, pinned_version_id
)
VALUES ($1, $2, $3, $4, $5, $6, true, $7)
ON CONFLICT (shared_by, shared_for, file_id, pinned_version_id)
WHERE shared_for IS NOT NULL AND is_version_pinned AND pinned_version_id IS NOT NULL
DO UPDATE SET expires_at = EXCLUDED.expires_at, password_hash = EXCLUDED.password_hash, failed_attempts = 0
RETURNING *;

-- name: GetSharedFileIdFromToken :one
SELECT file_id FROM shares WHERE sharing_token = $1;

-- name: GetFilesSharedWithUser :many
SELECT
    f.id,
    f.file_name,
    COALESCE(fv.mime_type, f.file_type) AS file_type,
    fv.size,
    COALESCE(NULLIF(fv.checksum, ''), f.md5_checksum) AS md5_checksum,
    f.private_download_token,
    f.owner_id,
    fv.storage_key::UUID AS storage_mapping,
    f.created_at,
    s.*
FROM shares s
JOIN files f ON s.file_id = f.id
JOIN file_versions fv ON fv.personal_file_id = f.id
  AND (
    (s.is_version_pinned AND fv.id = s.pinned_version_id)
    OR (NOT s.is_version_pinned AND fv.is_current)
  )
WHERE s.shared_for = $1;

-- name: GetFilesSharedByUser :many
SELECT
    f.id,
    f.file_name,
    COALESCE(fv.mime_type, f.file_type) AS file_type,
    fv.size,
    COALESCE(NULLIF(fv.checksum, ''), f.md5_checksum) AS md5_checksum,
    f.private_download_token,
    f.owner_id,
    fv.storage_key::UUID AS storage_mapping,
    f.created_at,
    s.*
FROM shares s
JOIN files f ON s.file_id = f.id
JOIN file_versions fv ON fv.personal_file_id = f.id
  AND (
    (s.is_version_pinned AND fv.id = s.pinned_version_id)
    OR (NOT s.is_version_pinned AND fv.is_current)
  )
WHERE s.shared_by = $1;

-- name: GetBucketAndObjectFromToken :one
SELECT
u.user_bucket,
fv.storage_key::UUID AS storage_mapping,
f.file_name,
s.password_hash,
s.failed_attempts,
s.shared_by
FROM shares s
JOIN files f ON s.file_id = f.id
JOIN file_versions fv ON fv.personal_file_id = f.id
  AND (
    (s.is_version_pinned AND fv.id = s.pinned_version_id)
    OR (NOT s.is_version_pinned AND fv.is_current)
  )
JOIN users u ON f.owner_id = u.id
WHERE s.sharing_token = $1;

-- name: GetFileFromPrivateToken :one
SELECT * FROM files WHERE private_download_token = $1;

-- name: GetBucketObjectAndOwnerFromPrivateToken :one
SELECT
    u.user_bucket AS bucket_name,
    u.id AS owner_id,
    fv.storage_key::UUID AS object_name,
    f.file_name AS file_name
FROM files f
JOIN file_versions fv ON fv.personal_file_id = f.id AND fv.is_current
JOIN users u ON f.owner_id = u.id
WHERE f.private_download_token = $1;

-- name: GetTokenExpirationTime :one
SELECT expires_at FROM shares WHERE sharing_token = $1;

-- name: GetExistingPublicShare :one
SELECT * FROM shares
WHERE shared_by = $1 AND shared_for IS NULL AND file_id = $2 AND expires_at > NOW()
LIMIT 1;

-- name: InsertPublicShare :one
INSERT INTO shares (shared_by, shared_for, file_id, expires_at, sharing_token)
VALUES ($1, NULL, $2, $3, $4)
ON CONFLICT (shared_by, file_id)
WHERE shared_for IS NULL AND NOT is_version_pinned
DO UPDATE SET expires_at = EXCLUDED.expires_at, sharing_token = EXCLUDED.sharing_token, password_hash = NULL
RETURNING *;

-- name: InsertPublicSharePasswordProtected :one
INSERT INTO shares (shared_by, shared_for, file_id, expires_at, sharing_token, password_hash)
VALUES ($1, NULL, $2, $3, $4, $5)
ON CONFLICT (shared_by, file_id)
WHERE shared_for IS NULL AND NOT is_version_pinned
DO UPDATE SET expires_at = EXCLUDED.expires_at, sharing_token = EXCLUDED.sharing_token, password_hash = EXCLUDED.password_hash, failed_attempts = 0
RETURNING *;

-- name: InsertPinnedPublicShare :one
INSERT INTO shares (
    shared_by, shared_for, file_id, expires_at, sharing_token,
    is_version_pinned, pinned_version_id
)
VALUES ($1, NULL, $2, $3, $4, true, $5)
ON CONFLICT (shared_by, file_id, pinned_version_id)
WHERE shared_for IS NULL AND is_version_pinned AND pinned_version_id IS NOT NULL
DO UPDATE SET expires_at = EXCLUDED.expires_at, password_hash = NULL
RETURNING *;

-- name: InsertPinnedPublicSharePasswordProtected :one
INSERT INTO shares (
    shared_by, shared_for, file_id, expires_at, sharing_token, password_hash,
    is_version_pinned, pinned_version_id
)
VALUES ($1, NULL, $2, $3, $4, $5, true, $6)
ON CONFLICT (shared_by, file_id, pinned_version_id)
WHERE shared_for IS NULL AND is_version_pinned AND pinned_version_id IS NOT NULL
DO UPDATE SET expires_at = EXCLUDED.expires_at, password_hash = EXCLUDED.password_hash, failed_attempts = 0
RETURNING *;

-- name: GetPublicShareMetadata :one
SELECT
    f.file_name,
    s.expires_at,
    s.password_hash,
    s.failed_attempts,
    COALESCE(fv.mime_type, f.file_type, '')::TEXT AS file_type
FROM shares s
JOIN files f ON s.file_id = f.id
JOIN file_versions fv ON fv.personal_file_id = f.id
  AND (
    (s.is_version_pinned AND fv.id = s.pinned_version_id)
    OR (NOT s.is_version_pinned AND fv.is_current)
  )
WHERE s.sharing_token = $1;

-- name: IncrementShareFailedAttempts :one
UPDATE shares SET failed_attempts = failed_attempts + 1
WHERE sharing_token = $1
RETURNING failed_attempts;

-- name: DeleteShareByToken :execrows
DELETE FROM shares WHERE sharing_token = $1 AND shared_by = $2;

-- name: CountUnseenShares :one
SELECT COUNT(*) FROM shares
WHERE shared_for = $1 AND received_seen_at IS NULL AND expires_at > NOW();

-- name: MarkShareSeen :one
UPDATE shares SET received_seen_at = NOW()
WHERE sharing_token = $1 AND shared_for = $2 AND received_seen_at IS NULL
RETURNING *;

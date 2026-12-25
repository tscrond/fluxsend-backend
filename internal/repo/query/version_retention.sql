-- name: GetNextPersonalRetentionOwner :one
SELECT owner_id
FROM (
  SELECT DISTINCT f.owner_id
  FROM files f
  JOIN file_versions fv ON fv.personal_file_id = f.id
) owners
ORDER BY
  CASE WHEN owner_id > sqlc.arg(after_owner_id)::UUID THEN 0 ELSE 1 END,
  owner_id
LIMIT 1;

-- name: GetNextWorkspaceRetentionScope :one
SELECT workspace_id
FROM (
  SELECT DISTINCT wf.workspace_id
  FROM workspace_files wf
  JOIN file_versions fv ON fv.workspace_file_id = wf.id
) scopes
ORDER BY
  CASE WHEN workspace_id > sqlc.arg(after_workspace_id)::UUID THEN 0 ELSE 1 END,
  workspace_id
LIMIT 1;

-- name: ListPersonalRetentionVersions :many
SELECT
  fv.id AS version_id,
  fv.personal_file_id,
  fv.version_number,
  fv.size,
  fv.created_at,
  fv.is_current,
  fv.storage_key,
  f.version_retention_seconds AS file_version_retention_seconds
FROM file_versions fv
JOIN files f ON f.id = fv.personal_file_id
LEFT JOIN file_version_retention_releases release ON release.version_id = fv.id
WHERE f.owner_id = sqlc.arg(owner_id)
  AND fv.personal_file_id IS NOT NULL
  AND release.version_id IS NULL
ORDER BY fv.personal_file_id, fv.version_number;

-- name: ListWorkspaceRetentionVersions :many
SELECT
  fv.id AS version_id,
  fv.workspace_file_id,
  fv.version_number,
  fv.size,
  fv.created_at,
  fv.is_current,
  fv.storage_key,
  wf.version_retention_seconds AS file_version_retention_seconds
FROM file_versions fv
JOIN workspace_files wf ON wf.id = fv.workspace_file_id
LEFT JOIN file_version_retention_releases release ON release.version_id = fv.id
WHERE wf.workspace_id = sqlc.arg(workspace_id)
  AND fv.workspace_file_id IS NOT NULL
  AND release.version_id IS NULL
ORDER BY fv.workspace_file_id, fv.version_number;

-- name: InsertFileVersionRetentionRelease :exec
INSERT INTO file_version_retention_releases (
  version_id,
  version_number,
  scope,
  personal_file_id,
  workspace_file_id,
  workspace_id,
  bucket,
  storage_key,
  size,
  state,
  claim_token,
  lease_expires_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'releasing', $10, $11);

-- name: ClaimDueFileVersionRetentionReleases :many
WITH due AS (
  SELECT
    release.version_id,
    release.size,
    SUM(release.size) OVER (
      ORDER BY release.created_at, release.version_id
    ) AS accumulated_bytes
  FROM file_version_retention_releases release
  WHERE (
    (release.state = 'retry' AND release.retry_after <= sqlc.arg(now)::TIMESTAMPTZ)
    OR (release.state = 'releasing' AND release.lease_expires_at <= sqlc.arg(now)::TIMESTAMPTZ)
  )
),
selected AS (
  SELECT due.version_id
  FROM due
  WHERE due.accumulated_bytes <= sqlc.arg(max_bytes)::BIGINT
  ORDER BY due.accumulated_bytes, due.version_id
  FOR UPDATE SKIP LOCKED
  LIMIT sqlc.arg(row_limit)
)
UPDATE file_version_retention_releases release
SET
  state = 'releasing',
  claim_token = sqlc.arg(claim_token),
  lease_expires_at = sqlc.arg(lease_expires_at),
  attempts = attempts + 1,
  updated_at = now()
WHERE release.version_id IN (
  SELECT selected.version_id
  FROM selected
)
RETURNING release.*;

-- name: ListDueFileVersionRetentionReleases :many
WITH due AS (
  SELECT
    release.*,
    SUM(release.size) OVER (
      ORDER BY release.created_at, release.version_id
    ) AS accumulated_bytes
  FROM file_version_retention_releases release
  WHERE (
    (release.state = 'retry' AND release.retry_after <= sqlc.arg(now)::TIMESTAMPTZ)
    OR (release.state = 'releasing' AND release.lease_expires_at <= sqlc.arg(now)::TIMESTAMPTZ)
  )
)
SELECT
  version_id,
  version_number,
  scope,
  personal_file_id,
  workspace_file_id,
  workspace_id,
  bucket,
  storage_key,
  size,
  state,
  claim_token,
  lease_expires_at,
  retry_after,
  attempts,
  last_error_code,
  created_at,
  updated_at
FROM due
WHERE accumulated_bytes <= sqlc.arg(max_bytes)::BIGINT
ORDER BY created_at, version_id
LIMIT sqlc.arg(row_limit);

-- name: CompleteFileVersionRetentionRelease :execrows
DELETE FROM file_version_retention_releases
WHERE version_id = $1
  AND claim_token = $2;

-- name: RetryFileVersionRetentionRelease :execrows
UPDATE file_version_retention_releases
SET
  state = 'retry',
  retry_after = $3,
  last_error_code = $4,
  updated_at = now()
WHERE version_id = $1
  AND claim_token = $2;

-- name: RetentionReleaseBacklog :one
SELECT
  COUNT(*)::BIGINT AS versions,
  COALESCE(SUM(size), 0)::BIGINT AS bytes
FROM file_version_retention_releases;

-- name: PersonalRetentionBacklog :one
WITH ranked AS (
  SELECT
    fv.id,
    fv.size,
    fv.created_at,
    ROW_NUMBER() OVER (
      PARTITION BY fv.personal_file_id
      ORDER BY fv.version_number DESC, fv.id
    ) AS non_current_rank,
    EXISTS (
      SELECT 1
      FROM file_versions current_version
      WHERE current_version.personal_file_id = fv.personal_file_id
        AND current_version.is_current
    ) AS has_current,
    p.max_file_versions,
    COALESCE(f.version_retention_seconds, p.version_retention_seconds, 604800) AS version_retention_seconds
  FROM file_versions fv
  JOIN files f ON f.id = fv.personal_file_id
  JOIN users u ON u.id = f.owner_id
  LEFT JOIN plans p ON p.id = u.plan_id
  WHERE NOT fv.is_current
)
SELECT
  COUNT(*)::BIGINT AS versions,
  COALESCE(SUM(size), 0)::BIGINT AS bytes
FROM ranked
WHERE created_at < sqlc.arg(now)::TIMESTAMPTZ
  AND has_current
  AND (
    (max_file_versions IS NOT NULL AND non_current_rank >= max_file_versions)
    OR (
      version_retention_seconds IS NOT NULL
      AND created_at < sqlc.arg(now)::TIMESTAMPTZ
        - (version_retention_seconds * INTERVAL '1 second')
    )
  );

-- name: WorkspaceRetentionBacklog :one
WITH ranked AS (
  SELECT
    fv.id,
    fv.size,
    fv.created_at,
    ROW_NUMBER() OVER (
      PARTITION BY fv.workspace_file_id
      ORDER BY fv.version_number DESC, fv.id
    ) AS non_current_rank,
    EXISTS (
      SELECT 1
      FROM file_versions current_version
      WHERE current_version.workspace_file_id = fv.workspace_file_id
        AND current_version.is_current
    ) AS has_current,
    COALESCE(
      wf.version_retention_seconds,
      CASE
        WHEN w.version_retention_seconds IS NOT NULL
          AND w.version_retention_seconds <= COALESCE(p.version_retention_seconds, 604800)
          THEN w.version_retention_seconds
      END,
      p.version_retention_seconds,
      604800
    ) AS version_retention_seconds,
    CASE
      WHEN w.max_file_versions IS NOT NULL
        AND (p.max_file_versions IS NULL OR w.max_file_versions <= p.max_file_versions)
        THEN w.max_file_versions
      ELSE p.max_file_versions
    END AS max_file_versions
  FROM file_versions fv
  JOIN workspace_files wf ON wf.id = fv.workspace_file_id
  JOIN workspaces w ON w.id = wf.workspace_id
  JOIN users owner ON owner.id = w.owner_id
  LEFT JOIN plans p ON p.id = owner.plan_id
  WHERE NOT fv.is_current
)
SELECT
  COUNT(*)::BIGINT AS versions,
  COALESCE(SUM(size), 0)::BIGINT AS bytes
FROM ranked
WHERE created_at < sqlc.arg(now)::TIMESTAMPTZ
  AND has_current
  AND (
    (max_file_versions IS NOT NULL AND non_current_rank >= max_file_versions)
    OR (
      version_retention_seconds IS NOT NULL
      AND created_at < sqlc.arg(now)::TIMESTAMPTZ
        - (version_retention_seconds * INTERVAL '1 second')
    )
  );

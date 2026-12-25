-- name: GetPersonalFileRetentionPolicy :one
SELECT
    f.id,
    f.owner_id,
    f.version_retention_seconds,
    f.retention_updated_by,
    f.retention_updated_at,
    p.version_retention_seconds AS plan_version_retention_seconds
FROM files f
JOIN users u ON u.id = f.owner_id
LEFT JOIN plans p ON p.id = u.plan_id
WHERE f.id = $1;

-- name: LockPersonalFileForRetention :one
SELECT id, owner_id
FROM files
WHERE id = $1
FOR UPDATE;

-- name: UpdatePersonalFileRetention :execrows
UPDATE files
SET
    version_retention_seconds = sqlc.narg(version_retention_seconds),
    retention_updated_by = sqlc.narg(retention_updated_by),
    retention_updated_at = now()
WHERE id = sqlc.arg(file_id);

-- name: GetWorkspaceFileRetentionPolicy :one
SELECT
    wf.id,
    wf.workspace_id,
    w.owner_id,
    wf.version_retention_seconds,
    wf.retention_updated_by,
    wf.retention_updated_at,
    w.version_retention_seconds AS workspace_version_retention_seconds,
    p.version_retention_seconds AS plan_version_retention_seconds
FROM workspace_files wf
JOIN workspaces w ON w.id = wf.workspace_id
JOIN users owner ON owner.id = w.owner_id
LEFT JOIN plans p ON p.id = owner.plan_id
WHERE wf.id = sqlc.arg(file_id)
  AND wf.workspace_id = sqlc.arg(workspace_id);

-- name: LockWorkspaceFileForRetention :one
SELECT id, workspace_id
FROM workspace_files
WHERE id = sqlc.arg(file_id)
  AND workspace_id = sqlc.arg(workspace_id)
FOR UPDATE;

-- name: UpdateWorkspaceFileRetention :execrows
UPDATE workspace_files
SET
    version_retention_seconds = sqlc.narg(version_retention_seconds),
    retention_updated_by = sqlc.narg(retention_updated_by),
    retention_updated_at = now()
WHERE id = sqlc.arg(file_id)
  AND workspace_id = sqlc.arg(workspace_id);

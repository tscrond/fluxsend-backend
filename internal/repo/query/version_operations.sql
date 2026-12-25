-- name: InsertVersionOperation :execrows
INSERT INTO file_version_operations (
  personal_file_id,
  workspace_file_id,
  workspace_id,
  target_upload_id,
  actor_kind,
  actor_id,
  actor_display,
  action,
  source_version_id,
  result_version_id,
  source_version_number,
  result_version_number,
  outcome,
  reason,
  source,
  correlation_id,
  attempt_key,
  detail
)
VALUES (
  sqlc.narg(personal_file_id),
  sqlc.narg(workspace_file_id),
  sqlc.narg(workspace_id),
  sqlc.narg(target_upload_id),
  sqlc.arg(actor_kind),
  sqlc.arg(actor_id),
  sqlc.arg(actor_display),
  sqlc.arg(action),
  sqlc.narg(source_version_id),
  sqlc.narg(result_version_id),
  sqlc.narg(source_version_number),
  sqlc.narg(result_version_number),
  sqlc.arg(outcome),
  sqlc.arg(reason),
  sqlc.arg(source),
  sqlc.arg(correlation_id),
  sqlc.arg(attempt_key),
  sqlc.arg(detail)::jsonb
)
ON CONFLICT (attempt_key) DO NOTHING;

-- name: ListPersonalVersionOperations :many
SELECT *
FROM file_version_operations
WHERE personal_file_id = sqlc.arg(personal_file_id)
  AND (
    NOT sqlc.arg(has_cursor)::BOOLEAN
    OR (created_at, id) < (sqlc.arg(before_created_at)::TIMESTAMPTZ, sqlc.arg(before_id)::UUID)
  )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListWorkspaceVersionOperations :many
SELECT *
FROM file_version_operations
WHERE workspace_file_id = sqlc.arg(workspace_file_id)
  AND (
    NOT sqlc.arg(has_cursor)::BOOLEAN
    OR (created_at, id) < (sqlc.arg(before_created_at)::TIMESTAMPTZ, sqlc.arg(before_id)::UUID)
  )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListExpiredVersionOperations :many
WITH evaluated AS (
  SELECT
    operation.id,
    operation.created_at,
    CASE
      WHEN file.id IS NOT NULL
        THEN COALESCE(file.version_retention_seconds, plan.version_retention_seconds, 604800)
      WHEN workspace_file.id IS NOT NULL
        THEN COALESCE(
          workspace_file.version_retention_seconds,
          CASE
            WHEN workspace.version_retention_seconds IS NOT NULL
              AND workspace.version_retention_seconds <= COALESCE(plan.version_retention_seconds, 604800)
              THEN workspace.version_retention_seconds
          END,
          plan.version_retention_seconds,
          604800
        )
      WHEN target_workspace.id IS NOT NULL
        THEN COALESCE(
          CASE
            WHEN target_workspace.version_retention_seconds IS NOT NULL
              AND target_workspace.version_retention_seconds <= COALESCE(plan.version_retention_seconds, 604800)
              THEN target_workspace.version_retention_seconds
          END,
          plan.version_retention_seconds,
          604800
        )
      ELSE COALESCE(plan.version_retention_seconds, 604800)
    END::BIGINT AS effective_retention_seconds
  FROM file_version_operations operation
  LEFT JOIN files file ON file.id = operation.personal_file_id
  LEFT JOIN workspace_files workspace_file ON workspace_file.id = operation.workspace_file_id
  LEFT JOIN file_uploads upload ON upload.id = operation.target_upload_id
  LEFT JOIN workspaces target_workspace
    ON target_workspace.id = COALESCE(operation.workspace_id, workspace_file.workspace_id, upload.workspace_id)
  LEFT JOIN workspaces workspace ON workspace.id = workspace_file.workspace_id
  LEFT JOIN users owner ON owner.id = COALESCE(file.owner_id, target_workspace.owner_id, upload.owner_id)
  LEFT JOIN plans plan ON plan.id = owner.plan_id
  WHERE operation.id > sqlc.arg(after_id)::UUID
)
SELECT
  id,
  created_at,
  effective_retention_seconds
FROM evaluated
WHERE created_at < sqlc.arg(now)::TIMESTAMPTZ
  - (effective_retention_seconds * INTERVAL '1 second')
ORDER BY id
LIMIT sqlc.arg(row_limit);

-- name: DeleteExpiredVersionOperations :many
WITH selected AS (
  SELECT operation.id
  FROM file_version_operations operation
  LEFT JOIN files file ON file.id = operation.personal_file_id
  LEFT JOIN workspace_files workspace_file ON workspace_file.id = operation.workspace_file_id
  LEFT JOIN file_uploads upload ON upload.id = operation.target_upload_id
  LEFT JOIN workspaces target_workspace
    ON target_workspace.id = COALESCE(operation.workspace_id, workspace_file.workspace_id, upload.workspace_id)
  LEFT JOIN workspaces workspace ON workspace.id = workspace_file.workspace_id
  LEFT JOIN users owner ON owner.id = COALESCE(file.owner_id, target_workspace.owner_id, upload.owner_id)
  LEFT JOIN plans plan ON plan.id = owner.plan_id
  WHERE operation.id > sqlc.arg(after_id)::UUID
    AND operation.created_at < sqlc.arg(now)::TIMESTAMPTZ
      - (
        CASE
          WHEN file.id IS NOT NULL
            THEN COALESCE(file.version_retention_seconds, plan.version_retention_seconds, 604800)
          WHEN workspace_file.id IS NOT NULL
            THEN COALESCE(
              workspace_file.version_retention_seconds,
              CASE
                WHEN workspace.version_retention_seconds IS NOT NULL
                  AND workspace.version_retention_seconds <= COALESCE(plan.version_retention_seconds, 604800)
                  THEN workspace.version_retention_seconds
              END,
              plan.version_retention_seconds,
              604800
            )
          WHEN target_workspace.id IS NOT NULL
            THEN COALESCE(
              CASE
                WHEN target_workspace.version_retention_seconds IS NOT NULL
                  AND target_workspace.version_retention_seconds <= COALESCE(plan.version_retention_seconds, 604800)
                  THEN target_workspace.version_retention_seconds
              END,
              plan.version_retention_seconds,
              604800
            )
          ELSE COALESCE(plan.version_retention_seconds, 604800)
        END * INTERVAL '1 second'
      )
  ORDER BY operation.id
  FOR UPDATE OF operation SKIP LOCKED
  LIMIT sqlc.arg(row_limit)
),
deleted AS (
  DELETE FROM file_version_operations operation
  USING selected
  WHERE operation.id = selected.id
  RETURNING operation.id, operation.created_at
)
SELECT id, created_at
FROM deleted
ORDER BY id;

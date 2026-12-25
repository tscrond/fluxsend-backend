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

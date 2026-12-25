# Version retention policy

Status: accepted for BOB-199/200 implementation

Version retention is configured directly on plans and optional workspace
overrides. There is no separate policy configuration table.

## Plan defaults

Each plan has two nullable fields:

| Field | Meaning |
| --- | --- |
| `max_file_versions` | Maximum retained versions per logical file, including the current version. `null` means unlimited. |
| `version_retention_days` | Maximum age of a retained version in days. `null` means unlimited age. |

Existing plans are backfilled to 50 versions and 365 days. Creating a plan while
omitting either field uses those defaults. Sending an explicit JSON `null`
stores unlimited retention for that field. Updating a plan while omitting a
field preserves its current value; an explicit `null` changes that field to
unlimited.

Non-null values must be positive. The administration bounds are 10,000 retained
versions and 36,500 days. Rejected input returns a field-specific validation
error and does not update the plan.

Plan administration exposes both nullable values from `GET /admin/plans`,
`GET /admin/plans/{plan_id}`, `POST /admin/plans`, and
`PUT /admin/plans/{plan_id}`. Responses encode `null` as JSON `null`. Existing
request bodies that omit both fields remain valid.

The count includes the current version. The age boundary is inclusive: a
version exactly `version_retention_days` old is retained, while a version
strictly older than the boundary is eligible for expiration. Concurrent
uploads and expiration must preserve exactly one current version.

Changing a plan or workspace policy never deletes versions. Policy evaluation
is deferred to the retention worker; administrative create and update responses
do not imply that history has already been removed.

## Workspace overrides

Each workspace stores an optional override for each field in the existing
workspace row. A null workspace field inherits the live plan value. A workspace
application cannot opt a finite plan out to unlimited: JSON `null` on update
means "clear the override and inherit", not "unlimited".

A non-null override must be positive and no greater than the corresponding
finite plan value. Overrides are unavailable while the plan value is unlimited,
because there is no finite bound to tighten. A plan update that later lowers a
bound makes an existing larger override inactive; the effective result falls
back to the plan value until an administrator updates or clears the override.

The effective policy reports the active value and source for each field:

- `workspace` when a valid override is active;
- `plan` when the workspace inherits a finite plan value;
- `unlimited` with a null value when neither a finite plan value nor an active
  override applies.

It also reports the stored overrides, the finite plan values, whether each
field can currently be overridden, and `next_evaluation: "deferred"`.
`updated_by` and `updated_at` identify the last actual override update.

Workspace owners and admins may read and update these policies. Editors,
viewers, and callers outside the workspace receive forbidden. Updates take
workspace, owner, and plan locks, validate every requested field before
writing, and update both override fields and audit metadata atomically. A
rejected update leaves the previous policy and metadata unchanged. Omitted
fields preserve their stored override; explicit null clears that field.

The protected endpoints are:

- `GET /workspaces/{workspace_id}/retention`
- `PATCH /workspaces/{workspace_id}/retention`

The CLI/API-key server exposes the same paths. The read route requires
`workspaces:read`, and the update route requires `workspaces:write`, in
addition to the owner/admin role check. Workspace-bound keys cannot address a
different workspace.

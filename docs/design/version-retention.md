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

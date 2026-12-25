# Version retention policy

Status: authoritative contract for BOB-211/212 and the BOB-199–202 updates

Version retention has two independent limits:

| Field | Meaning |
| --- | --- |
| `max_file_versions` | Maximum retained versions per logical file, including the current version. `null` means unlimited. |
| `version_retention_seconds` | Maximum age of a retained version. Plans have a finite value; workspace and file fields are optional overrides. |

Age is measured in seconds. Non-null age values, including plan values, must be
between `3600` (one hour) and `31536000` (one year), inclusive. The default and
fallback plan value is `604800` seconds (seven days). Plan age retention cannot
be made unlimited.

## Precedence

Age retention resolves in this order:

1. a non-null per-file override;
2. an active non-null workspace override;
3. the plan value, or `604800` seconds when no plan is assigned.

The effective source is `file`, `workspace`, or `plan`. Workspace and file
fields use JSON `null` to inherit. A workspace override cannot exceed its plan
bound. A file override is independent of the workspace value and may be shorter
or longer than it, but remains within the universal one-hour to one-year
range. A plan reduction that makes an existing workspace override exceed the
new bound makes that workspace override inactive until it is updated or
cleared.

Count and age selection are independent. Count selection always includes the
current version; age selection never removes the current version. A version
exactly at its age boundary is retained, and only a version strictly older
than the boundary is eligible. Zero-byte historical versions are eligible.
The retention worker resolves the policy and current state transactionally and
revalidates both before deleting a retained version.

## Administration

Plans store the finite age limit in `plans.version_retention_seconds`.
Existing plans migrate to `604800`; omitting the field while creating a plan
uses the same default, and omitting it while updating preserves the current
value. An explicit JSON `null` is invalid for plan age retention. Plan count
retention still accepts `null` as unlimited.

Workspaces store nullable `max_file_versions` and
`version_retention_seconds` overrides plus `retention_updated_by` and
`retention_updated_at`. Workspace owners and admins may read and update them.
Omitted fields preserve their stored override. Updates lock the workspace,
owner, and plan, validate all requested fields, and change levels atomically.

Personal `files` and `workspace_files` rows store nullable
`version_retention_seconds`, `retention_updated_by`, and
`retention_updated_at`. A personal file may be read and updated only by its
owner. A workspace file may be read and updated only by the workspace owner or
an admin. Editors, viewers, and callers outside that ownership boundary are
forbidden.

The protected policy endpoints are:

- `GET/PATCH /api/files/{file_id}/retention`
- `GET/PATCH /api/workspaces/{workspace_id}/files/{file_id}/retention`
- `GET/PATCH /api/workspaces/{workspace_id}/retention`

Per-file PATCH bodies contain only:

```json
{"version_retention_seconds": 3600}
```

The value may be `null` to inherit. Responses include the effective duration,
its `plan`, `workspace`, or `file` source, the stored override, and audit
metadata. `next_evaluation: "deferred"` means a policy change never deletes a
version immediately; the next eligible retention run applies it.

The CLI/API-key server exposes the same paths. Personal policy reads and writes
require `private_files:read` and `private_files:write`; workspace policy reads
and writes require `workspaces:files:read` and `workspaces:files:write`.
Workspace-wide retention reads and writes require `workspaces:read` and
`workspaces:write`. The service still enforces the ownership/role checks.

## Operation history lifecycle

Operation records have no independent TTL. At cleanup time, each record uses
the effective age duration of its affected logical file. A failed operation
with no logical file uses the affected owner's current plan or the affected
workspace's current plan/workspace default.

Cleanup evaluates the current policy when it deletes a row, is keyset-paged by
record ID, and keeps separate live and dry-run cursors so both modes are
bounded and resumable. Dry runs return matching records without deleting.
Count retention never purges operation history.

The stable actor kind, ID, and display snapshot stay unchanged for the lifetime
of a live record. Cleanup removes the entire record; it never redacts actor
data early. History rows cascade with their logical file or workspace.

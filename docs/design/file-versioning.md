# File versioning contract

Status: accepted for BOB-33 core implementation

## Outcome

FluxSend stores one logical file and zero or more immutable content versions.
Personal files and workspace files keep their existing logical models so
current listing, rename, move, sharing, and quota APIs remain compatible.

Each content file has exactly one current version. Uploading a new version
appends history and updates the logical file's current metadata; it never
overwrites a previous version's object.

## Data model

`file_versions` is shared by personal files and workspace files:

| Field | Meaning |
| --- | --- |
| `id` | opaque UUID for one immutable content version |
| `personal_file_id` | nullable reference to `files.id` |
| `workspace_file_id` | nullable reference to `workspace_files.id` |
| `version_number` | positive, monotonically increasing number within one logical file |
| `storage_key` | provider-independent object key in the logical bucket |
| `size` | stored object size in bytes |
| `mime_type` | MIME type captured when this version was created |
| `checksum` | integrity value available when the version was created |
| `created_by` | user who uploaded or restored the version |
| `created_at` | version creation time |
| `source_version_id` | nullable source for a restore |
| `comment` | optional mutable metadata, up to 500 Unicode characters; changing it never creates a version |
| `is_current` | whether this version is the logical file's current content |

Exactly one of `personal_file_id` and `workspace_file_id` is non-null.
Version numbers are unique within each logical file. Two partial unique
indexes enforce at most one `is_current` version per personal or workspace
file. Content columns are immutable after insert; only `comment` is mutable.

The logical `files` row remains the personal-file identity. The logical
`workspace_files` row remains the workspace identity and continues to hold
folder placeholders. Their existing size, type, checksum, name, path, and
storage-mapping columns remain read compatibility fields for the current
version and are updated in the same transaction as `is_current`.

`is_current` is used instead of a circular foreign key from the logical file
to the version. The partial unique indexes make current selection simple and
avoid delete-cycle problems while transactions still guarantee one current
version.

## Storage layout

Storage keys are independent of provider-native versioning.

- Personal files use the existing user bucket. A backfilled version uses its
  current `files.storage_mapping` UUID as `storage_key`. New versions use a
  newly generated UUID for both version identity and object key.
- Workspace files use the base bucket with a workspace prefix. Backfilled
  versions retain `<workspace_id>/<file_id>`. Every new version uses
  `<workspace_id>/<version_id>`.
- Restore copies the source object to a new version key before publishing the
  new row. The source and prior current objects are never overwritten or
  deleted by restore.
- Rename and move change only the logical file row. They never change
  `storage_key`, version number, or history.

The logical storage-mapping/current metadata is updated only after the object
and version row can be committed. Failed publication cleans up only the new
object. A committed object is never removed because a later transaction step
has an unknown commit result.

## Upload and concurrency behavior

Uploading to the same logical file identity appends the next version:

- Personal identity is `(owner_id, file_name)`, including the existing virtual
  folder portion of the name.
- Workspace identity is `(workspace_id, path, file_name)`. The same filename in
  another folder is a different logical file.

Personal completion locks the user row; workspace completion locks the
workspace row. The transaction then selects the existing logical file (or
creates it), computes the next number from the locked history, clears the old
current marker, inserts the new current version, and updates current
compatibility metadata. The database uniqueness constraints remain the final
protection against duplicate numbers or current markers.

Completed multipart retries resolve the already-created version by the
upload's storage mapping/version identity. They do not create another version.
Aborted, canceled, quota-rejected, and failed completions do not change the
current version.

## Quota

- Storage usage sums `size` for every retained `file_versions` row in the
  user's or workspace's scope. Current bytes are the current versions' size;
  history bytes are total version bytes minus current bytes.
- File limits count logical personal or workspace file rows only. Folders are
  excluded. Version rows never increase file counts.
- Adding a version consumes its full object size because the prior current
  object remains retained. A rejected upload cannot change current or history.
- Deletion and retention release exactly the removed physical version's size.
  A future shared-object optimization must account for object references
  before it can change this rule.
- Quota checks and version publication use the same user/workspace lock
  transaction. Preflight API checks are advisory and cannot replace the
  completion-time check.

## Restore and deletion

Restore always appends a new immutable version with the source's content
metadata and a `source_version_id`. Supplying a stale
`expected_current_version_id` returns a conflict. Version numbers and old
rows are never rolled back.

Deleting a non-current version is permanent, invalidates all list/download/
share resolution immediately, and frees its bytes once. The current or only
remaining version cannot be deleted. Deleting a logical file removes all its
version rows and all corresponding objects before the logical row is removed.

## Permissions and sharing

Personal files are owner-only. Private API keys may use the corresponding
read, write, or delete scope.

For workspace files:

| Action | Viewer | Editor | Admin/Owner |
| --- | --- | --- | --- |
| List/download history | yes | yes | yes |
| Upload a new version | no | yes | yes |
| Edit version comments | no | yes | yes |
| Restore a version | no | own logical file | any |
| Delete a non-current version | no | own logical file | any |

Internal API and API-key routes use the same service-level guard. A version
must belong to the file and workspace named by the request.

Existing public and private share links continue to resolve the logical file's
current version. Pinned-version sharing is a later additive feature. If a
future pinned version is deleted, its link fails closed rather than falling
back to current.

## API contract

Core endpoints:

- `GET /files/{file_id}/versions?limit=&cursor=`
- `GET /files/{file_id}/versions/{version_id}`
- `PATCH /files/{file_id}/versions/{version_id}`
- `GET /files/{file_id}/versions/{version_id}/download?mode=`
- `POST /files/{file_id}/versions/{version_id}/restore`
- `DELETE /files/{file_id}/versions/{version_id}`

Equivalent workspace routes live under
`/workspaces/{workspace_id}/files/{file_id}/versions`.

Lists are newest first and use the version-number cursor. Responses expose
opaque logical-file and version IDs, version number, size, MIME type, checksum,
creator, timestamps, comment, current marker, and source version. Responses
never expose buckets or storage keys. Downloads use the existing signed-URL or
proxy response path and short expiry.

Restore accepts optional `expected_current_version_id`; stale expectations
return conflict. Quota rejection uses `storage_quota_exceeded` and includes
authorized usage, incoming size, remaining bytes, and the oldest eligible
non-current candidate when one exists. No deletion is automatic.

Comment updates accept `comment` and an optional `expected_current_version_id`.
An empty string clears the comment. A stale expected current version returns
conflict without changing anything. Comments reject Unicode control
characters, and overlength or invalid comments use field-specific errors.
Updating a comment never changes content, version number, current status,
count, or storage usage. Private API keys need `private_files:write`; workspace
API keys need `workspaces:files:write`. Workspace editors may edit comments on
any version in the workspace, while viewers remain read-only.

## Migration and rollout

The migration is additive:

1. Create `file_versions` and its constraints/indexes.
2. Backfill one current version for every existing personal file and every
   non-directory workspace file without moving objects.
3. Enable dual-write of version rows and current compatibility columns in
   upload completion transactions.
4. Enable read endpoints and UI.
5. Enable restore, quota-aware deletion, and then automatic retention.

The backfill is idempotent with conflict-safe inserts and runs in one migration
transaction for a consistent cutover. Existing code can continue reading
logical-file current columns if a release is rolled back. Rolling back after
new versions exist leaves historical objects/rows unused but does not corrupt
current access; a forward-fix migration is preferred after the feature is
used.

## Verification contract

- Migration/backfill tests use PostgreSQL fixtures containing personal files,
  workspace files, folders, multipart mappings, and duplicate names in
  different paths.
- Upload tests cover first upload, appended versions, unique keys, concurrent
  completion, idempotent completed retry, and failure cleanup.
- Read/download tests prove old-version bytes are returned rather than current.
- Restore tests prove v2 becomes a new v5 while v1-v4 remain.
- Quota tests cover current/history breakdown, file-count exclusion, concurrent
  capacity races, and deletion release.
- Authorization tests cover all personal, workspace-role, and API-key callers.
- Provider tests exercise immutable-key object behavior on S3, GCS, and MinIO.

# Workspace sharing

Workspace shares are separate from personal shares. They always resolve through a workspace file and one of its stored versions, and their public links use the `/workspace-share/{token}` namespace. Personal `/share/{token}` links are unchanged.

## Capabilities

- Workspace owners always have share capability and cannot be overridden.
- Admins and editors have share capability by default; viewers do not.
- An owner or admin can set `share_permission_override` to `true` or `false` for any non-owner member. Sending `null` clears the override and returns the member to their role default.
- Capability controls both creation and revocation. A permitted member can revoke any share in that workspace.

Member responses include both `can_share` (the effective value) and `share_permission_override` (the stored value or `null`). Update it with `PATCH /api/workspaces/members/share-permission`.

## Create and revoke

Create a share with `POST /api/workspaces/{workspace_id}/files/{file_id}/shares`:

```json
{
  "duration": "24h",
  "email": "recipient@example.com",
  "password": "optional-password",
  "version_id": "optional-version-uuid"
}
```

Omit `email` for a public share. With an existing user's email, the share is private to that user and must be opened while signed in as them. Omit `version_id` for a **current** share: downloads follow the file's current version at request time. Supplying `version_id` creates a **pinned** share whose downloads always use that version. Pinned shares fail closed if the version is deleted.

List active shares with `GET /api/workspaces/{workspace_id}/shares`. Revoke one with `POST /api/workspaces/{workspace_id}/shares/{share_id}/revoke`.

Each created workspace share counts once against the workspace owner's daily `max_shares_per_day` quota. Personal shares, downloads, accesses, and versions do not count against this workspace quota.

## Public and private resolution

- Public metadata: `GET /api/workspace-shares/info/{token}`
- Public resolve: `POST /api/workspace-shares/resolve/{token}`
- Recipient metadata: `GET /api/workspace-shares/targeted/info/{token}` while signed in
- Recipient resolve: `POST /api/workspace-shares/targeted/resolve/{token}` while signed in

Resolution returns a short-lived signed or proxy URL. Pass the optional password as `{"password":"..."}`. Expired, revoked, blocked, and deleted-pinned shares do not resolve. A public route never resolves a targeted share.

Workspace API keys need `workspaces:shares:read` to list, `workspaces:shares:write` to create, or `workspaces:shares:delete` to revoke. The key must also be bound to the route workspace.

# Send-me links

Send-me links are upload-only public links scoped either to a workspace folder or to the creator's personal storage (My Files). Anyone holding an active link token can upload without signing in; recipients can never browse, preview, or download files or workspace members. Links are associated with their creator, a unique unguessable token, and a canonical destination folder. Public links use the `/send/{token}` namespace.

Every link result includes `scope` (`"workspace"` or `"personal"`). Workspace links include their `workspace_id`; personal links omit `workspace_id`.

## Manage workspace links

All workspace management routes require workspace share capability and are denied with `403` for other members. Existing workspace payloads are unchanged apart from the added `scope` field.

- Create: `POST /api/workspaces/{workspace_id}/send-me-links` with `{"destination_folder":"/Inbox","duration":"24h"}`. Both fields are optional; the folder defaults to `/` and an omitted or empty duration never expires. Invalid folders return `400 invalid_destination_folder`; invalid or negative durations return `400 invalid_duration`.
- List: `GET /api/workspaces/{workspace_id}/send-me-links` returns active, expired, and revoked links newest first, including `status`, creator email, `upload_count`, and `last_uploaded_at`.
- Revoke: `POST /api/workspaces/{workspace_id}/send-me-links/{link_id}/revoke` sets `revoked_at` and returns the link with `status: "revoked"`. Missing, other-workspace, or already-revoked links return `404 send_me_link_not_found`.
- Upload history: `GET /api/workspaces/{workspace_id}/send-me-links/{link_id}/uploads` returns completed uploads newest first.

## Manage personal links

Personal management routes require authentication and are owner-scoped: a user can only list, revoke, or read upload history for their own personal links.

- Create: `POST /api/send-me-links` with the same optional body as workspace links (`destination_folder`, `duration`). The folder must be a canonical personal folder path (`/` or a leading-slash path without a trailing slash) and defaults to `/`; an omitted or empty duration never expires. Invalid folders return `400 invalid_destination_folder`; invalid or negative durations return `400 invalid_duration`.
- List: `GET /api/send-me-links` returns the caller's active, expired, and revoked personal links newest first, including `status`, creator email, `upload_count`, and `last_uploaded_at`.
- Revoke: `POST /api/send-me-links/{link_id}/revoke` sets `revoked_at` and returns the link with `status: "revoked"`. Missing links, links owned by another user, workspace links, or already-revoked links return `404 send_me_link_not_found`.
- Upload history: `GET /api/send-me-links/{link_id}/uploads` returns caller-owned personal uploads newest first. Each entry includes `personal_file_id` (and omits `workspace_file_id`).

`status` is derived as `revoked` when `revoked_at` is set, otherwise `expired` when `expires_at` is in the past, otherwise `active`.

## Public upload flow

No authentication is required for these routes:

- Metadata: `GET /api/send-me/info/{token}` returns `status`, `scope`, `destination_folder`, `workspace_name`, optional `expires_at`, and `max_file_size_bytes` (`0` means unlimited). Workspace links report the workspace name and workspace owner plan limit; personal links report an empty `workspace_name`, their canonical personal destination folder, and the link creator's personal plan limit. Unknown tokens return `404 send_me_link_not_found`.
- Initialize: `POST /api/send-me/{token}/uploads` with `{"filename":"report.pdf","size":104857600,"content_type":"application/pdf"}`. Any `folder` field is ignored; files always go to the link destination folder.
- Upload parts: `POST` or `PUT /api/send-me/{token}/uploads/{upload_id}/parts/{part_id}` with raw chunk bytes and `Content-Length`.
- Complete: `POST /api/send-me/{token}/uploads/{upload_id}/complete`.
- Abort: `DELETE /api/send-me/{token}/uploads/{upload_id}`.

Expired tokens return `410 send_me_link_expired`; revoked tokens return `410 send_me_link_revoked` on every upload step. Uploads enforce safe single-segment filenames (`400 invalid_file_name`), positive sizes (`400 invalid_file_size`), the link plan's per-file limit (`413 file_too_large`), and quotas (`429 exceeded_plan_limits`). Workspace links enforce workspace file-count and storage quotas. Personal links enforce the creator's personal plan file-count, storage, and daily-upload quotas, and personal buckets use the creator's storage bucket.

Completed workspace uploads are stored in the destination workspace folder, appear in the workspace file browser, and create a new version when a file with the same name already exists there. Completed personal uploads are stored under the destination folder in the creator's personal storage (for example `/Inbox/report.pdf` appears in My Files under `Inbox`), create a new personal file version when a file with the same name already exists, and remain manageable by the owner. Each completion is recorded in the link's upload history with its timestamp, file identifier, and version; personal history entries reference `personal_file_id` instead of a workspace file.

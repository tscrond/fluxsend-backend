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

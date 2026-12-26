# Endpoint Reference

This page is generated from the current OpenAPI 3 document. Regenerate it with `make swagger`.

## Api Keys

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| GET | /api/api_keys/private/list | List private API keys | Returns all private API keys created by the authenticated user. |
| DELETE | /api/api_keys/private/delete | Delete private API key | Deletes a private API key owned by the authenticated user. |
| POST | /api/api_keys/private/create | Create private API key | Creates a private API key for the current user. |
| GET | /api/api_keys/{workspace_id}/list | List workspace API keys | Returns the API keys created for the selected workspace. |
| DELETE | /api/api_keys/{workspace_id}/delete | Delete workspace API key | Deletes a workspace-scoped API key by ID. |
| POST | /api/api_keys/{workspace_id}/create | Create workspace API key | Creates a workspace-scoped API key for users allowed to manage workspace API keys. |

## Downloads

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| GET | /api/d/{token} | Download public share | Resolves a public share token and either redirects or proxies the file content. |
| GET | /api/d/private/{token} | Download private file | Resolves a private download token for the authenticated file owner and redirects to the download URL. |
| GET | /api/files/{file_id}/versions/{version_id}/download | Download personal file version | Resolves a short-lived authorized URL for one retained version. |
| GET | /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}/download | Download workspace file version | Resolves a short-lived authorized URL for one retained version. |

## Files

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| POST | /api/folders/move | Move folder | Moves a personal folder to another path. |
| GET | /api/folders | List folders | Returns the folders that exist at the supplied personal path. |
| DELETE | /api/folders | Delete folder | Deletes a personal folder and optionally all nested files and folders when recursive is true. |
| POST | /api/files/uploads | Initialize personal file multipart upload | Creates an upload session for a personal file and returns the upload ID and recommended chunk size. |
| POST | /api/files/upload | Upload a file | Uploads a file to the current user's personal storage and optionally stores it in a folder. |
| GET | /api/files/tree | Get file tree | Returns the authenticated user's personal file tree for a given path prefix. |
| POST | /api/files/move | Move file | Moves a personal file from one path to another. |
| DELETE | /api/files/delete/batch | Delete multiple files | Deletes several personal files in one request. |
| DELETE | /api/files/delete | Delete a file | Deletes a file from the authenticated user's personal storage. |
| GET | /api/files/{file_id}/versions | List personal file versions | Returns immutable versions of a personal file, newest first. |
| GET | /api/files/{file_id}/version-operations | List personal file version operations | Returns newest-first version operation history with an opaque pagination cursor. Cleanup uses the file's current effective age policy; version-count limits never purge history, and actor snapshots remain until the event is removed. |
| GET | /api/files/{file_id}/retention | Get personal file version retention | Returns the file override, effective age duration and source, and audit metadata for the personal-file owner. |
| PATCH | /api/files/{file_id}/retention | Update personal file version retention | Sets an explicit 3600–31536000 second override or clears it to inherit the plan. Changes are evaluated by a later retention run and never delete versions immediately. |
| GET | /api/files/{checksum}/note | Get file note | Returns the note content for a file identified by checksum and file name. |
| PUT | /api/files/{checksum}/note | Edit file note | Updates or creates the note for a file identified by checksum and file name. |
| POST | /api/files/uploads/{upload_id}/complete | Complete personal file multipart upload | Finalizes a personal multipart upload after all parts have been uploaded and creates the file. |
| DELETE | /api/files/uploads/{upload_id} | Abort personal file multipart upload | Aborts an incomplete personal multipart upload and releases its uploaded parts. |
| POST | /api/files/{file_id}/versions/{version_id}/restore | Restore personal file version | Creates a new immutable current version from a retained version. |
| GET | /api/files/{file_id}/versions/{version_id} | Get personal file version | Returns immutable metadata for one retained personal-file version. |
| PATCH | /api/files/{file_id}/versions/{version_id} | Update personal file version comment | Sets or clears a comment without changing the version's content, number, or current marker. The comment is limited to 500 Unicode characters and cannot contain control characters. |
| DELETE | /api/files/{file_id}/versions/{version_id} | Delete personal file version | Permanently deletes a non-current personal file version. This action is irreversible. |
| POST | /api/files/uploads/{upload_id}/parts/{part_id} | Upload personal file multipart part | Uploads one raw chunk for a personal multipart upload. Chunks may be uploaded concurrently and must use part numbers starting at 1. POST is the canonical method; PUT is also accepted. |

## Send-me Links

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| GET | /api/send-me-links | List personal send-me links | Lists active, expired, and revoked personal send-me links owned by the authenticated user. |
| POST | /api/send-me-links | Create personal send-me link | Creates a shareable upload-only link into the authenticated user's personal storage destination folder. |
| GET | /api/workspaces/{workspace_id}/send-me-links | List send-me links | Lists active, expired, and revoked send-me links in a workspace. Requires workspace share capability. |
| POST | /api/workspaces/{workspace_id}/send-me-links | Create send-me link | Creates a shareable upload-only link for a workspace destination folder. Requires workspace share capability. |
| POST | /api/send-me/{token}/uploads | Initialize send-me upload | Creates a resumable multipart upload through an active send-me link. The link destination folder is always used. |
| GET | /api/send-me/info/{token} | Get public send-me link info | Returns upload-link status, scope, and destination metadata without authentication. Never exposes files or members. |
| GET | /api/send-me-links/{link_id}/uploads | List personal send-me link uploads | Returns completed uploads for a caller-owned personal send-me link, newest first. |
| POST | /api/send-me-links/{link_id}/revoke | Revoke personal send-me link | Revokes an active personal send-me link owned by the authenticated user. |
| GET | /api/workspaces/{workspace_id}/send-me-links/{link_id}/uploads | List send-me link uploads | Returns completed uploads for a send-me link, newest first. Requires workspace share capability. |
| POST | /api/workspaces/{workspace_id}/send-me-links/{link_id}/revoke | Revoke send-me link | Revokes an active send-me link in a workspace. Requires workspace share capability. |
| POST | /api/send-me/{token}/uploads/{upload_id}/complete | Complete send-me upload | Finalizes a send-me multipart upload, publishes a file version in the link destination folder (workspace or personal storage), and records upload history. |
| DELETE | /api/send-me/{token}/uploads/{upload_id} | Abort send-me upload | Aborts an incomplete send-me multipart upload and releases its uploaded parts. |
| POST | /api/send-me/{token}/uploads/{upload_id}/parts/{part_id} | Upload send-me multipart part | Uploads one raw chunk for a send-me multipart upload. POST is the canonical method; PUT is also accepted. |

## Sharing

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| GET | /api/files/shared_by_user | List outgoing shares | Returns all files that the current user has shared with others. |
| POST | /api/files/share | Share files | Shares one or more personal files with another user, optionally emailing the recipient. |
| GET | /api/files/received/unseen_count | Count unseen received files | Returns how many received shares have not yet been marked as seen. |
| POST | /api/files/received/mark_seen | Mark received share as seen | Marks a received share as seen by token. |
| GET | /api/files/received | List received shares | Returns all files shared with the current user. |
| POST | /api/files/quick_share | Create quick share | Creates a public share token for a personal file. |
| GET | /embed/{token} | View embedded shared file | Renders an HTML page with social preview metadata and inline content for a public share token. |
| POST | /api/share/revoke/{token} | Revoke share | Revokes a previously created public share token. |
| POST | /api/share/resolve/{token} | Resolve public share | Resolves a public share token and returns a signed download URL. |
| GET | /api/share/info/{token} | Get public share info | Returns public metadata for a share token without requiring authentication. |

## User

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| GET | /api/user/stats | Get user statistics | Returns aggregate file, share, and workspace statistics for the current user. |
| GET | /api/user/private/download_token | Create private download token | Generates a download token for a private file name. |
| GET | /api/user/identities | Get linked identities | Returns all identities attached to the current account. |
| GET | /api/user/data | Get current user data | Returns the authenticated user's profile and plan details. |
| GET | /api/user/bucket | Get user bucket data | Returns the current user's bucket metadata and usage details. |
| DELETE | /api/user/account/delete | Delete account | Deletes the authenticated user's account and optionally keeps or removes bucket data. |

## Workspace Files

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| POST | /api/workspaces/{workspace_id}/files/uploads | Initialize workspace file multipart upload | Creates an upload session for a workspace file and returns the upload ID and recommended chunk size. |
| POST | /api/workspaces/{workspace_id}/files/upload | Upload workspace file | Uploads a file into a workspace folder for users with write access. |
| GET | /api/workspaces/{workspace_id}/files/tree | Get workspace file tree | Returns the file tree for a workspace path visible to the caller. |
| PATCH | /api/workspaces/{workspace_id}/files/move | Move workspace file | Moves a file to another path within the same workspace. |
| POST | /api/workspaces/{workspace_id}/files/mkdir | Create workspace folder | Creates a new folder inside the selected workspace. |
| PATCH | /api/workspaces/{workspace_id}/files/folder/move | Move workspace folder | Moves a folder to a new location inside the workspace. |
| DELETE | /api/workspaces/{workspace_id}/files/folder/delete | Delete workspace folder | Deletes a workspace folder when the caller has write access. |
| GET | /api/workspaces/{workspace_id}/files/download | Download workspace file | Creates a signed download URL for a workspace file and redirects or proxies based on mode. |
| DELETE | /api/workspaces/{workspace_id}/files/delete | Delete workspace file | Deletes a workspace file when the caller has write access. |
| GET | /api/workspaces/{workspace_id}/files/{file_id}/versions | List workspace file versions | Returns immutable versions of a workspace file, newest first. |
| GET | /api/workspaces/{workspace_id}/files/{file_id}/version-operations | List workspace file version operations | Returns newest-first version operation history with an opaque pagination cursor. Cleanup uses the workspace file's current effective age policy; version-count limits never purge history, and actor snapshots remain until the event is removed. |
| GET | /api/workspaces/{workspace_id}/files/{file_id}/retention | Get workspace file version retention | Returns the file override, effective age duration and source, and audit metadata for workspace owners and admins. |
| PATCH | /api/workspaces/{workspace_id}/files/{file_id}/retention | Update workspace file version retention | Sets an explicit 3600–31536000 second override or clears it to inherit the workspace or plan policy. Only workspace owners and admins may update it, and changes never delete versions immediately. |
| POST | /api/workspaces/{workspace_id}/files/uploads/{upload_id}/complete | Complete workspace file multipart upload | Finalizes a workspace multipart upload after all parts have been uploaded and creates the file. |
| DELETE | /api/workspaces/{workspace_id}/files/uploads/{upload_id} | Abort workspace file multipart upload | Aborts an incomplete workspace multipart upload and releases its uploaded parts. |
| POST | /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}/restore | Restore workspace file version | Creates a new immutable current version from a retained version. |
| GET | /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id} | Get workspace file version | Returns immutable metadata for one retained workspace-file version. |
| PATCH | /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id} | Update workspace file version comment | Sets or clears a comment without changing the version's content, number, or current marker. The comment is limited to 500 Unicode characters and cannot contain control characters. |
| DELETE | /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id} | Delete workspace file version | Permanently deletes a non-current workspace file version. This action is irreversible. |
| POST | /api/workspaces/{workspace_id}/files/uploads/{upload_id}/parts/{part_id} | Upload workspace file multipart part | Uploads one raw chunk for a workspace multipart upload. Chunks may be uploaded concurrently and must use part numbers starting at 1. POST is the canonical method; PUT is also accepted. |

## Workspace Sharing

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| GET | /api/workspaces/{workspace_id}/shares | List workspace shares | Lists active shares for a workspace when the caller has create/revoke share capability. |
| POST | /api/workspace-shares/targeted/resolve/{token} | Resolve targeted workspace share | Resolves a targeted workspace share only for the authenticated recipient. |
| GET | /api/workspace-shares/targeted/info/{token} | Get targeted workspace share info | Returns metadata only when the authenticated user is the share recipient. |
| POST | /api/workspace-shares/resolve/{token} | Resolve public workspace share | Resolves a public workspace share token, checking expiry, password, and failed-attempt state. |
| GET | /api/workspace-shares/info/{token} | Get public workspace share info | Returns metadata for a public workspace share. Targeted shares are never visible through this route. |
| GET | /api/workspace-d/{token} | Download public workspace share | Resolves a public workspace share and redirects or proxies the selected version. |
| GET | /api/workspace-d/private/{token} | Download targeted workspace share | Resolves a targeted workspace share for its authenticated recipient and redirects or proxies the selected version. |
| POST | /api/workspaces/{workspace_id}/shares/{share_id}/revoke | Revoke workspace share | Revokes a workspace share when the caller has create/revoke share capability in that workspace. |
| POST | /api/workspaces/{workspace_id}/files/{file_id}/shares | Create workspace share | Creates a current-version or pinned workspace file share and charges it to the workspace owner's daily share quota. |

## Workspaces

| Method | Path | Summary | Description |
| --- | --- | --- | --- |
| PATCH | /api/workspaces/rename | Rename workspace | Updates the name and optionally the slug of a workspace owned by the current user. |
| PATCH | /api/workspaces/members/share-permission | Change member share permission | Sets an explicit share capability override for a non-owner, or clears it by sending null. The owner is always allowed and cannot be overridden. |
| PATCH | /api/workspaces/members/role | Change member role | Updates the role of a workspace member when the caller has permission to manage members. |
| DELETE | /api/workspaces/members/remove | Remove workspace member | Removes a member from a workspace when the caller has permission. |
| GET | /api/workspaces/members | List workspace members | Returns the members of a workspace when the caller has access to it. |
| GET | /api/workspaces/list | List workspaces | Returns all workspaces visible to the authenticated user. |
| DELETE | /api/workspaces/invites/reject | Reject workspace invite | Rejects a workspace invite using its token. |
| GET | /api/workspaces/invites/mine | List my workspace invites | Returns all workspace invites associated with the authenticated user. |
| DELETE | /api/workspaces/invites/delete | Delete workspace invite | Deletes a pending workspace invite when the caller can manage the workspace. |
| POST | /api/workspaces/invites/create | Create workspace invite | Creates a workspace invite for a specific email and role. |
| POST | /api/workspaces/invites/accept | Accept workspace invite | Accepts a workspace invite token for the authenticated user. |
| GET | /api/workspaces/invites | List workspace invites | Returns pending invites for a workspace when the caller is allowed to view them. |
| DELETE | /api/workspaces/delete | Delete workspace | Deletes a workspace owned by the authenticated user. |
| POST | /api/workspaces/create | Create workspace | Creates a new workspace using the authenticated user's account. |
| GET | /api/workspaces/{workspace_id}/retention | Get workspace version retention | Returns the effective version count and age limits with the source of each value for workspace owners and admins. The count includes the current version; the age boundary is inclusive. |
| PATCH | /api/workspaces/{workspace_id}/retention | Update workspace version retention | Sets or clears workspace overrides. Omitted fields preserve their current override; JSON null inherits the plan value. Age overrides must be 3600–31536000 seconds and cannot exceed the plan bound. Changes never delete versions immediately. |
| GET | /api/workspaces/{workspace_id}/quota | Get workspace quota | Returns storage, file, folder, member, and API key quota information for a workspace. |


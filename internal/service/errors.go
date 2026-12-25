package service

import "errors"

var (
	ErrRecursiveRequired              = errors.New("recursive deletion required for non-empty folder")
	ErrNoteTooLong                    = errors.New("note exceeds 500 character limit")
	ErrTokenExpired                   = errors.New("sharing token has expired")
	ErrAccessDenied                   = errors.New("access denied")
	ErrShareBlocked                   = errors.New("share blocked: too many failed password attempts")
	ErrPinnedShareRequiresSingleFile  = errors.New("pinned shares require exactly one file")
	ErrShareQuotaExceeded             = errors.New("daily share quota exceeded")
	ErrFileQuotaExceeded              = errors.New("file quota exceeded")
	ErrStorageQuotaExceeded           = errors.New("storage quota exceeded")
	ErrDailyUploadQuotaExceeded       = errors.New("daily upload quota exceeded")
	ErrWorkspaceFileQuotaExceeded     = errors.New("workspace file quota exceeded")
	ErrWorkspaceStorageQuotaExceeded  = errors.New("workspace storage quota exceeded")
	ErrWorkspaceMemberQuotaExceeded   = errors.New("workspace member quota exceeded")
	ErrWorkspaceCountQuotaExceeded    = errors.New("workspaces per user quota exceeded")
	ErrWorkspaceShareNotFound         = errors.New("workspace share not found")
	ErrWorkspaceOwnerImmutable        = errors.New("workspace owner share capability is immutable")
	ErrWorkspaceShareRecipientMissing = errors.New("workspace share recipient not found")
)

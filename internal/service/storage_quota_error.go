package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

type VersionDeletionCandidate struct {
	VersionID     uuid.UUID `json:"version_id"`
	FileID        string    `json:"file_id"`
	FileName      string    `json:"file_name"`
	VersionNumber int32     `json:"version_number"`
	Size          int64     `json:"size"`
}

type StorageQuotaErrorDetails struct {
	CurrentBytes   int64                     `json:"current_bytes"`
	HistoryBytes   int64                     `json:"history_bytes"`
	TotalBytes     int64                     `json:"total_bytes"`
	IncomingBytes  int64                     `json:"incoming_bytes"`
	MaxBytes       int64                     `json:"max_bytes"`
	RemainingBytes int64                     `json:"remaining_bytes"`
	Candidate      *VersionDeletionCandidate `json:"candidate,omitempty"`
}

type StorageQuotaError struct {
	cause   error
	Details StorageQuotaErrorDetails
}

func (e *StorageQuotaError) Error() string {
	return e.cause.Error()
}

func (e *StorageQuotaError) Unwrap() error {
	return e.cause
}

func PersonalUploadQuotaError(
	ctx context.Context,
	queries sqlc.Querier,
	ownerID uuid.UUID,
	quota sqlc.CheckUploadQuotaIncomingRow,
	incoming int64,
	excludeVersionID *uuid.UUID,
) error {
	return personalUploadQuotaError(ctx, queries, ownerID, quota, incoming, excludeVersionID)
}

func WorkspaceUploadQuotaError(
	ctx context.Context,
	queries sqlc.Querier,
	workspaceID uuid.UUID,
	quota sqlc.CheckWorkspaceResourceQuotaRow,
	incoming int64,
	excludeVersionID *uuid.UUID,
	callerID uuid.UUID,
	canDeleteAny bool,
) error {
	return workspaceUploadQuotaError(ctx, queries, workspaceID, quota, incoming, excludeVersionID, callerID, canDeleteAny)
}

func personalUploadQuotaError(
	ctx context.Context,
	queries sqlc.Querier,
	ownerID uuid.UUID,
	quota sqlc.CheckUploadQuotaIncomingRow,
	incoming int64,
	excludeVersionID *uuid.UUID,
) error {
	switch {
	case quota.FilesExceeded:
		return ErrFileQuotaExceeded
	case quota.DailyExceeded:
		return ErrDailyUploadQuotaExceeded
	case quota.StorageExceeded:
		q := oldestPersonalVersionArgs(ownerID, excludeVersionID)
		candidate, err := queries.GetOldestRemovablePersonalFileVersion(ctx, q)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var eligible *VersionDeletionCandidate
		if err == nil {
			eligible = &VersionDeletionCandidate{
				VersionID:     candidate.VersionID,
				FileID:        fmt.Sprintf("%d", candidate.PersonalFileID.Int32),
				FileName:      candidate.FileName,
				VersionNumber: candidate.VersionNumber,
				Size:          candidate.Size,
			}
		}
		return &StorageQuotaError{
			cause: ErrStorageQuotaExceeded,
			Details: quotaDetails(
				quota.CurrentBytes,
				quota.HistoryBytes,
				quota.TotalBytes,
				incoming,
				quota.MaxTotalStorageBytes,
				eligible,
			),
		}
	default:
		return nil
	}
}

func workspaceUploadQuotaError(
	ctx context.Context,
	queries sqlc.Querier,
	workspaceID uuid.UUID,
	quota sqlc.CheckWorkspaceResourceQuotaRow,
	incoming int64,
	excludeVersionID *uuid.UUID,
	callerID uuid.UUID,
	canDeleteAny bool,
) error {
	switch {
	case quota.FilesExceeded:
		return ErrWorkspaceFileQuotaExceeded
	case quota.StorageExceeded:
		q := oldestWorkspaceVersionArgs(workspaceID, excludeVersionID, callerID, canDeleteAny)
		candidate, err := queries.GetOldestRemovableWorkspaceFileVersion(ctx, q)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var eligible *VersionDeletionCandidate
		if err == nil {
			eligible = &VersionDeletionCandidate{
				VersionID:     candidate.VersionID,
				FileID:        candidate.WorkspaceFileID.UUID.String(),
				FileName:      candidate.FileName,
				VersionNumber: candidate.VersionNumber,
				Size:          candidate.Size,
			}
		}
		return &StorageQuotaError{
			cause: ErrWorkspaceStorageQuotaExceeded,
			Details: quotaDetails(
				quota.CurrentBytes,
				quota.HistoryBytes,
				quota.TotalBytes,
				incoming,
				quota.MaxTotalStorageBytesWorkspace,
				eligible,
			),
		}
	default:
		return nil
	}
}

func quotaDetails(current, history, total, incoming, maxBytes int64, candidate *VersionDeletionCandidate) StorageQuotaErrorDetails {
	remaining := maxBytes - total
	if remaining < 0 {
		remaining = 0
	}
	return StorageQuotaErrorDetails{
		CurrentBytes:   current,
		HistoryBytes:   history,
		TotalBytes:     total,
		IncomingBytes:  incoming,
		MaxBytes:       maxBytes,
		RemainingBytes: remaining,
		Candidate:      candidate,
	}
}

func oldestPersonalVersionArgs(ownerID uuid.UUID, excludeVersionID *uuid.UUID) sqlc.GetOldestRemovablePersonalFileVersionParams {
	if excludeVersionID == nil {
		return sqlc.GetOldestRemovablePersonalFileVersionParams{OwnerID: ownerID}
	}
	return sqlc.GetOldestRemovablePersonalFileVersionParams{
		OwnerID:           ownerID,
		ExcludeVersionID:  true,
		ExcludedVersionID: *excludeVersionID,
	}
}

func oldestWorkspaceVersionArgs(
	workspaceID uuid.UUID,
	excludeVersionID *uuid.UUID,
	callerID uuid.UUID,
	canDeleteAny bool,
) sqlc.GetOldestRemovableWorkspaceFileVersionParams {
	if excludeVersionID == nil {
		return sqlc.GetOldestRemovableWorkspaceFileVersionParams{
			WorkspaceID:  workspaceID,
			CallerID:     callerID,
			CanDeleteAny: canDeleteAny,
		}
	}
	return sqlc.GetOldestRemovableWorkspaceFileVersionParams{
		WorkspaceID:       workspaceID,
		CallerID:          callerID,
		CanDeleteAny:      canDeleteAny,
		ExcludeVersionID:  true,
		ExcludedVersionID: *excludeVersionID,
	}
}

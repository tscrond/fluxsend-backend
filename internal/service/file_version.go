package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.uber.org/zap"

	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

var (
	ErrFileVersionNotFound  = errors.New("file version not found")
	ErrFileVersionIsCurrent = errors.New("current file version cannot be deleted")
)

type FileVersionService interface {
	DeletePersonalVersion(ctx context.Context, ownerID uuid.UUID, fileID int32, versionID uuid.UUID) error
	DeleteWorkspaceVersion(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID, callerRole string) error
}

type fileVersionService struct {
	log     *zap.SugaredLogger
	queries sqlc.Querier
	storage storagetypes.ObjectStorage
}

func NewFileVersionService(log *zap.SugaredLogger, queries sqlc.Querier, storage storagetypes.ObjectStorage) FileVersionService {
	return &fileVersionService{log: log, queries: queries, storage: storage}
}

func (s *fileVersionService) DeletePersonalVersion(ctx context.Context, ownerID uuid.UUID, fileID int32, versionID uuid.UUID) error {
	file, err := s.queries.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{
		OwnerID: ownerID,
		ID:      fileID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileVersionNotFound
		}
		return fmt.Errorf("loading personal file: %w", err)
	}

	personalFileID := sql.NullInt32{Int32: file.ID, Valid: true}
	version, err := s.queries.GetPersonalFileVersion(ctx, sqlc.GetPersonalFileVersionParams{
		PersonalFileID: personalFileID,
		ID:             versionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileVersionNotFound
		}
		return fmt.Errorf("loading personal file version: %w", err)
	}
	if version.IsCurrent {
		return ErrFileVersionIsCurrent
	}

	deleted, err := s.queries.DeletePersonalFileVersion(ctx, sqlc.DeletePersonalFileVersionParams{
		PersonalFileID: personalFileID,
		ID:             versionID,
	})
	if err != nil {
		return fmt.Errorf("deleting personal file version: %w", err)
	}
	if deleted == 0 {
		return ErrFileVersionNotFound
	}

	s.log.Infow("personal file version deleted", "user_id", ownerID, "file_id", fileID, "version_id", versionID)
	cleanupCtx := context.WithoutCancel(ctx)
	bucket, err := resolveUserBucketName(cleanupCtx, s.queries, s.storage.GetBucketBaseName(), ownerID)
	if err != nil {
		s.log.Warnw("resolved bucket unavailable for deleted version cleanup", "file_id", fileID, "version_id", versionID, "error", err)
		return nil
	}
	if err := s.storage.DeleteObjectFromBucket(cleanupCtx, version.StorageKey, bucket); err != nil {
		s.log.Warnw("version metadata deleted; storage object cleanup failed", "file_id", fileID, "version_id", versionID, "error", err)
	}
	return nil
}

func (s *fileVersionService) DeleteWorkspaceVersion(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID, callerRole string) error {
	file, err := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
		ID:          fileID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileVersionNotFound
		}
		return fmt.Errorf("loading workspace file: %w", err)
	}
	if err := checkWsOwnership(callerRole, file.UploadedBy, callerID); err != nil {
		return err
	}

	workspaceFileID := uuid.NullUUID{UUID: file.ID, Valid: true}
	version, err := s.queries.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: workspaceFileID,
		ID:              versionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileVersionNotFound
		}
		return fmt.Errorf("loading workspace file version: %w", err)
	}
	if version.IsCurrent {
		return ErrFileVersionIsCurrent
	}

	deleted, err := s.queries.DeleteWorkspaceFileVersion(ctx, sqlc.DeleteWorkspaceFileVersionParams{
		WorkspaceFileID: workspaceFileID,
		ID:              versionID,
	})
	if err != nil {
		return fmt.Errorf("deleting workspace file version: %w", err)
	}
	if deleted == 0 {
		return ErrFileVersionNotFound
	}

	s.log.Infow("workspace file version deleted", "workspace_id", workspaceID, "file_id", fileID, "version_id", versionID, "caller_id", callerID)
	if err := s.storage.DeleteObjectFromBucket(context.WithoutCancel(ctx), version.StorageKey, s.storage.GetBucketBaseName()); err != nil {
		s.log.Warnw("version metadata deleted; storage object cleanup failed", "workspace_id", workspaceID, "file_id", fileID, "version_id", versionID, "error", err)
	}
	return nil
}

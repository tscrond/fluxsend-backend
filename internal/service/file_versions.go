package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.uber.org/zap"

	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

const (
	defaultVersionPageLimit = 50
	maxVersionPageLimit     = 100
	maxVersionCommentLength = 500
)

var (
	ErrFileVersionNotFound   = errors.New("file version not found")
	ErrInvalidVersionCursor  = errors.New("invalid version cursor")
	ErrVersionConflict       = errors.New("current file version changed")
	ErrFileVersionIsCurrent  = errors.New("current file version cannot be deleted")
	ErrVersionCommentTooLong = errors.New("comment exceeds 500 character limit")
	ErrVersionCommentInvalid = errors.New("comment contains control characters")
)

type FileVersionResult struct {
	ID              uuid.UUID `json:"id"`
	FileID          string    `json:"file_id"`
	VersionNumber   int32     `json:"version_number"`
	Size            int64     `json:"size"`
	MIMEType        string    `json:"mime_type"`
	Checksum        string    `json:"checksum"`
	CreatedBy       string    `json:"created_by,omitempty"`
	CreatedByEmail  string    `json:"created_by_email,omitempty"`
	CreatedAt       string    `json:"created_at"`
	IsCurrent       bool      `json:"is_current"`
	SourceVersionID string    `json:"source_version_id,omitempty"`
	Comment         string    `json:"comment,omitempty"`
}

type FileVersionPage struct {
	Versions   []FileVersionResult `json:"versions"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

type FileVersionDownloadInfo struct {
	Bucket    string `json:"-"`
	ObjectKey string `json:"-"`
	FileName  string `json:"file_name"`
	MIMEType  string `json:"mime_type"`
	Size      int64  `json:"size"`
}

type FileVersionService interface {
	ListPersonalVersions(ctx context.Context, userID uuid.UUID, fileID int32, cursor string, limit int) (*FileVersionPage, error)
	GetPersonalVersion(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID) (*FileVersionResult, error)
	GetPersonalVersionDownloadInfo(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID) (*FileVersionDownloadInfo, error)
	RestorePersonalVersion(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID, expectedCurrentVersionID *uuid.UUID) (*FileVersionResult, error)
	DeletePersonalVersion(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID) error
	UpdatePersonalVersionComment(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID, comment string, expectedCurrentVersionID *uuid.UUID) (*FileVersionResult, error)
	ListWorkspaceVersions(ctx context.Context, workspaceID, fileID, callerID uuid.UUID, cursor string, limit int) (*FileVersionPage, error)
	GetWorkspaceVersion(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID) (*FileVersionResult, error)
	GetWorkspaceVersionDownloadInfo(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID) (*FileVersionDownloadInfo, error)
	RestoreWorkspaceVersion(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID, expectedCurrentVersionID *uuid.UUID) (*FileVersionResult, error)
	DeleteWorkspaceVersion(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID) error
	UpdateWorkspaceVersionComment(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID, comment string, expectedCurrentVersionID *uuid.UUID) (*FileVersionResult, error)
}

type fileVersionService struct {
	log        *zap.SugaredLogger
	queries    sqlc.Querier
	storage    storagetypes.ObjectStorage
	repo       repo.Repository
	operations *VersionOperationRecorder
}

func NewFileVersionService(log *zap.SugaredLogger, queries sqlc.Querier, storage storagetypes.ObjectStorage) FileVersionService {
	return &fileVersionService{log: log, queries: queries, storage: storage}
}

func NewFileVersionServiceWithRepository(log *zap.SugaredLogger, queries sqlc.Querier, storage storagetypes.ObjectStorage, repository repo.Repository) FileVersionService {
	return &fileVersionService{log: log, queries: queries, storage: storage, repo: repository}
}

func NewFileVersionServiceWithVersionOperations(log *zap.SugaredLogger, queries sqlc.Querier, storage storagetypes.ObjectStorage, repository repo.Repository, operations *VersionOperationRecorder) FileVersionService {
	return &fileVersionService{log: log, queries: queries, storage: storage, repo: repository, operations: operations}
}

func (s *fileVersionService) ListPersonalVersions(ctx context.Context, userID uuid.UUID, fileID int32, cursor string, limit int) (*FileVersionPage, error) {
	if _, err := s.queries.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{
		OwnerID: userID,
		ID:      fileID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}

	before, pageLimit, err := versionPageArgs(cursor, limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.queries.ListPersonalFileVersions(ctx, sqlc.ListPersonalFileVersionsParams{
		PersonalFileID:      sql.NullInt32{Int32: fileID, Valid: true},
		BeforeVersionNumber: before,
		RowLimit:            int32(pageLimit + 1),
	})
	if err != nil {
		return nil, err
	}

	versions := make([]FileVersionResult, 0, min(len(rows), pageLimit))
	for i, row := range rows {
		if i == pageLimit {
			break
		}
		versions = append(versions, FileVersionResult{
			ID:              row.ID,
			FileID:          strconv.FormatInt(int64(fileID), 10),
			VersionNumber:   row.VersionNumber,
			Size:            row.Size,
			MIMEType:        row.MimeType.String,
			Checksum:        row.Checksum.String,
			CreatedBy:       nullableUUIDString(row.CreatedBy),
			CreatedByEmail:  row.UploaderEmail,
			CreatedAt:       row.CreatedAt.Format(time.RFC3339),
			IsCurrent:       row.IsCurrent,
			SourceVersionID: nullableUUIDString(row.SourceVersionID),
			Comment:         row.Comment.String,
		})
	}
	page := &FileVersionPage{Versions: versions}
	if len(rows) > pageLimit && len(versions) > 0 {
		page.NextCursor = strconv.FormatInt(int64(versions[len(versions)-1].VersionNumber), 10)
	}
	return page, nil
}

func (s *fileVersionService) GetPersonalVersionDownloadInfo(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID) (*FileVersionDownloadInfo, error) {
	file, err := s.queries.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{
		OwnerID: userID,
		ID:      fileID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	version, err := s.queries.GetPersonalFileVersion(ctx, sqlc.GetPersonalFileVersionParams{
		PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
		ID:             versionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), userID)
	if err != nil {
		return nil, fmt.Errorf("resolving bucket: %w", err)
	}
	return &FileVersionDownloadInfo{
		Bucket:    bucket,
		ObjectKey: version.StorageKey,
		FileName:  file.FileName,
		MIMEType:  version.MimeType.String,
		Size:      version.Size,
	}, nil
}

func (s *fileVersionService) RestorePersonalVersion(ctx context.Context, userID uuid.UUID, fileID int32, sourceVersionID uuid.UUID, expectedCurrentVersionID *uuid.UUID) (result *FileVersionResult, err error) {
	operationVersion := &versionOperationVersion{ID: sourceVersionID}
	operationConfirmed := false
	defer func() {
		if err == nil || !operationConfirmed || s.operations == nil || operationVersion.Number <= 0 {
			return
		}
		outcome, reason := operationFailureOutcome(err)
		recordErr := s.operations.Record(ctx, s.queries, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   userID.String(),
			Action:           VersionActionRestore,
			Target:           VersionOperationTarget{PersonalFileID: &fileID},
			SourceVersion:    operationVersion,
			Outcome:          outcome,
			Reason:           reason,
			Source:           "version_restore",
		})
		if recordErr != nil {
			logger.FromContext(ctx).Errorw("failed to record personal restore failure", "file_id", fileID, "error", recordErr)
		}
	}()
	if s.repo == nil {
		return nil, fmt.Errorf("restoring a file version requires repository transaction support")
	}
	file, err := s.queries.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{
		OwnerID: userID,
		ID:      fileID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	source, err := s.queries.GetPersonalFileVersion(ctx, sqlc.GetPersonalFileVersionParams{
		PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
		ID:             sourceVersionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	operationVersion.Number = source.VersionNumber
	operationConfirmed = true
	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), userID)
	if err != nil {
		return nil, fmt.Errorf("resolving bucket: %w", err)
	}
	newVersionID := uuid.New()
	destinationKey := newVersionID.String()
	if err := s.storage.CopyObject(ctx, source.StorageKey, destinationKey, bucket); err != nil {
		return nil, err
	}
	cleanupDestination := true
	defer func() {
		if cleanupDestination {
			s.deleteRestoreObject(ctx, destinationKey, bucket)
		}
	}()

	tx, err := s.repo.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	txq := s.repo.Queries().WithTx(tx)
	if _, err := txq.LockUserForUpdate(ctx, userID); err != nil {
		return nil, err
	}
	file, err = txq.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{
		OwnerID: userID,
		ID:      fileID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	source, err = txq.GetPersonalFileVersion(ctx, sqlc.GetPersonalFileVersionParams{
		PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
		ID:             sourceVersionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	current, currentErr := txq.GetCurrentPersonalFileVersion(ctx, sql.NullInt32{Int32: fileID, Valid: true})
	if err := ensureExpectedCurrentVersion(current, currentErr, expectedCurrentVersionID); err != nil {
		return nil, err
	}
	quota, err := txq.CheckUploadQuotaIncoming(ctx, sqlc.CheckUploadQuotaIncomingParams{
		ID:       userID,
		FileName: file.FileName,
		Size:     source.Size,
	})
	if err != nil {
		return nil, err
	}
	if err := personalUploadQuotaError(ctx, txq, userID, quota, source.Size, &sourceVersionID); err != nil {
		return nil, err
	}
	latest, err := txq.GetLatestPersonalFileVersionNumber(ctx, sql.NullInt32{Int32: fileID, Valid: true})
	if err != nil {
		return nil, err
	}
	if err := txq.ClearCurrentPersonalFileVersion(ctx, sql.NullInt32{Int32: fileID, Valid: true}); err != nil {
		return nil, err
	}
	version, err := txq.InsertFileVersion(ctx, sqlc.InsertFileVersionParams{
		ID:             newVersionID,
		PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
		VersionNumber:  latest + 1,
		StorageKey:     destinationKey,
		Size:           source.Size,
		MimeType:       source.MimeType,
		Checksum:       source.Checksum,
		CreatedBy:      uuid.NullUUID{UUID: userID, Valid: true},
		SourceVersionID: uuid.NullUUID{
			UUID:  source.ID,
			Valid: true,
		},
		IsCurrent: true,
	})
	if err != nil {
		return nil, err
	}
	if err := txq.UpdateFileCurrentContent(ctx, sqlc.UpdateFileCurrentContentParams{
		ID:             fileID,
		FileType:       source.MimeType,
		Size:           sql.NullInt64{Int64: source.Size, Valid: true},
		Md5Checksum:    source.Checksum.String,
		StorageMapping: newVersionID,
	}); err != nil {
		return nil, err
	}
	if s.operations != nil {
		if err := s.operations.Record(ctx, txq, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   userID.String(),
			Action:           VersionActionRestore,
			Target:           VersionOperationTarget{PersonalFileID: &fileID},
			SourceVersion:    VersionOperationVersion(source.ID, source.VersionNumber),
			ResultVersion:    VersionOperationVersion(version.ID, version.VersionNumber),
			Outcome:          VersionOutcomeSucceeded,
			Reason:           "version_restored",
			Source:           "version_restore",
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		cleanupDestination = false
		return nil, err
	}
	committed = true
	cleanupDestination = false
	resultValue := personalVersionResult(version, fileID)
	return &resultValue, nil
}

func (s *fileVersionService) DeletePersonalVersion(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID) (err error) {
	operationVersion := &versionOperationVersion{ID: versionID}
	operationConfirmed := false
	defer func() {
		if err == nil || !operationConfirmed || s.operations == nil {
			return
		}
		outcome, reason := operationFailureOutcome(err)
		recordErr := s.operations.Record(ctx, s.queries, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   userID.String(),
			Action:           VersionActionDelete,
			Target:           VersionOperationTarget{PersonalFileID: &fileID},
			SourceVersion:    operationVersion,
			Outcome:          outcome,
			Reason:           reason,
			Source:           "version_delete",
		})
		if recordErr != nil {
			logger.FromContext(ctx).Warnw("failed to record personal delete failure", "file_id", fileID, "error", recordErr)
		}
	}()
	if s.repo == nil {
		return fmt.Errorf("deleting a file version requires repository transaction support")
	}
	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), userID)
	if err != nil {
		return fmt.Errorf("resolving bucket: %w", err)
	}

	tx, err := s.repo.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txq := s.repo.Queries().WithTx(tx)
	if _, err := txq.LockUserForUpdate(ctx, userID); err != nil {
		return err
	}
	file, err := txq.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{
		OwnerID: userID,
		ID:      fileID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileVersionNotFound
		}
		return err
	}
	version, err := txq.GetPersonalFileVersion(ctx, sqlc.GetPersonalFileVersionParams{
		PersonalFileID: sql.NullInt32{Int32: file.ID, Valid: true},
		ID:             versionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileVersionNotFound
		}
		return err
	}
	operationVersion.Number = version.VersionNumber
	operationConfirmed = true
	if version.IsCurrent {
		return ErrFileVersionIsCurrent
	}
	deleted, err := txq.DeletePersonalFileVersion(ctx, sqlc.DeletePersonalFileVersionParams{
		PersonalFileID: sql.NullInt32{Int32: file.ID, Valid: true},
		ID:             versionID,
	})
	if err != nil {
		return err
	}
	if deleted == 0 {
		return ErrFileVersionNotFound
	}
	if s.operations != nil {
		if err := s.operations.Record(ctx, txq, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   userID.String(),
			Action:           VersionActionDelete,
			Target:           VersionOperationTarget{PersonalFileID: &fileID},
			SourceVersion:    VersionOperationVersion(version.ID, version.VersionNumber),
			Outcome:          VersionOutcomeSucceeded,
			Reason:           "version_deleted",
			Source:           "version_delete",
		}); err != nil {
			return err
		}
	}
	if err := s.storage.DeleteObjectFromBucket(ctx, version.StorageKey, bucket); err != nil {
		return fmt.Errorf("deleting file version object: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func (s *fileVersionService) UpdatePersonalVersionComment(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID, comment string, expectedCurrentVersionID *uuid.UUID) (result *FileVersionResult, err error) {
	operationVersion := &versionOperationVersion{ID: versionID}
	operationConfirmed := false
	defer func() {
		if err == nil || !operationConfirmed || s.operations == nil {
			return
		}
		outcome, reason := operationFailureOutcome(err)
		recordErr := s.operations.Record(ctx, s.queries, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   userID.String(),
			Action:           VersionActionCommentUpdate,
			Target:           VersionOperationTarget{PersonalFileID: &fileID},
			SourceVersion:    operationVersion,
			Outcome:          outcome,
			Reason:           reason,
			Source:           "version_comment",
		})
		if recordErr != nil {
			logger.FromContext(ctx).Warnw("failed to record personal comment failure", "file_id", fileID, "error", recordErr)
		}
	}()
	if s.repo == nil {
		return nil, fmt.Errorf("updating a file version comment requires repository transaction support")
	}
	tx, err := s.repo.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txq := s.repo.Queries().WithTx(tx)
	if _, err := txq.LockUserForUpdate(ctx, userID); err != nil {
		return nil, versionStorageError(err)
	}
	if _, err := txq.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{OwnerID: userID, ID: fileID}); err != nil {
		return nil, versionStorageError(err)
	}
	versionRecord, err := txq.GetPersonalFileVersion(ctx, sqlc.GetPersonalFileVersionParams{
		PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
		ID:             versionID,
	})
	if err != nil {
		return nil, versionStorageError(err)
	}
	operationVersion.Number = versionRecord.VersionNumber
	operationConfirmed = true
	current, currentErr := txq.GetCurrentPersonalFileVersion(ctx, sql.NullInt32{Int32: fileID, Valid: true})
	if err := ensureExpectedCurrentVersion(current, currentErr, expectedCurrentVersionID); err != nil {
		return nil, err
	}
	if err := validateVersionComment(comment); err != nil {
		return nil, err
	}
	version, err := txq.SetPersonalFileVersionComment(ctx, sqlc.SetPersonalFileVersionCommentParams{
		PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
		ID:             versionID,
		Comment:        comment,
	})
	if err != nil {
		return nil, versionStorageError(err)
	}
	if s.operations != nil {
		if err := s.operations.Record(ctx, txq, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   userID.String(),
			Action:           VersionActionCommentUpdate,
			Target:           VersionOperationTarget{PersonalFileID: &fileID},
			SourceVersion:    VersionOperationVersion(version.ID, version.VersionNumber),
			ResultVersion:    VersionOperationVersion(version.ID, version.VersionNumber),
			Outcome:          VersionOutcomeSucceeded,
			Reason:           "comment_updated",
			Source:           "version_comment",
			Detail:           map[string]any{"comment_present": comment != ""},
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	logger.FromContext(ctx).Infow("file version comment updated", "user_id", userID, "file_id", fileID, "version_id", versionID, "comment_present", comment != "")
	resultValue := personalVersionResult(version, fileID)
	return &resultValue, nil
}

func (s *fileVersionService) GetPersonalVersion(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID) (*FileVersionResult, error) {
	if _, err := s.queries.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{
		OwnerID: userID,
		ID:      fileID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	version, err := s.queries.GetPersonalFileVersion(ctx, sqlc.GetPersonalFileVersionParams{
		PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
		ID:             versionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	result := personalVersionResult(version, fileID)
	return &result, nil
}

func (s *fileVersionService) ListWorkspaceVersions(ctx context.Context, workspaceID, fileID, callerID uuid.UUID, cursor string, limit int) (*FileVersionPage, error) {
	if _, err := s.queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if _, err := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
		ID:          fileID,
		WorkspaceID: workspaceID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}

	before, pageLimit, err := versionPageArgs(cursor, limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.queries.ListWorkspaceFileVersions(ctx, sqlc.ListWorkspaceFileVersionsParams{
		WorkspaceFileID:     uuid.NullUUID{UUID: fileID, Valid: true},
		BeforeVersionNumber: before,
		RowLimit:            int32(pageLimit + 1),
	})
	if err != nil {
		return nil, err
	}

	versions := make([]FileVersionResult, 0, min(len(rows), pageLimit))
	for i, row := range rows {
		if i == pageLimit {
			break
		}
		versions = append(versions, FileVersionResult{
			ID:              row.ID,
			FileID:          fileID.String(),
			VersionNumber:   row.VersionNumber,
			Size:            row.Size,
			MIMEType:        row.MimeType.String,
			Checksum:        row.Checksum.String,
			CreatedBy:       nullableUUIDString(row.CreatedBy),
			CreatedByEmail:  row.UploaderEmail,
			CreatedAt:       row.CreatedAt.Format(time.RFC3339),
			IsCurrent:       row.IsCurrent,
			SourceVersionID: nullableUUIDString(row.SourceVersionID),
			Comment:         row.Comment.String,
		})
	}
	page := &FileVersionPage{Versions: versions}
	if len(rows) > pageLimit && len(versions) > 0 {
		page.NextCursor = strconv.FormatInt(int64(versions[len(versions)-1].VersionNumber), 10)
	}
	return page, nil
}

func (s *fileVersionService) GetWorkspaceVersionDownloadInfo(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID) (*FileVersionDownloadInfo, error) {
	if _, err := s.queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	file, err := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
		ID:          fileID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	version, err := s.queries.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              versionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	return &FileVersionDownloadInfo{
		Bucket:    s.storage.GetBucketBaseName(),
		ObjectKey: version.StorageKey,
		FileName:  file.FileName,
		MIMEType:  version.MimeType.String,
		Size:      version.Size,
	}, nil
}

func (s *fileVersionService) RestoreWorkspaceVersion(ctx context.Context, workspaceID, fileID, sourceVersionID, callerID uuid.UUID, expectedCurrentVersionID *uuid.UUID) (result *FileVersionResult, err error) {
	operationVersion := &versionOperationVersion{ID: sourceVersionID}
	operationConfirmed := false
	defer func() {
		if err == nil || !operationConfirmed || s.operations == nil {
			return
		}
		outcome, reason := operationFailureOutcome(err)
		var sourceVersion *versionOperationVersion
		if operationVersion.Number > 0 {
			sourceVersion = operationVersion
		}
		recordErr := s.operations.Record(ctx, s.queries, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   callerID.String(),
			Action:           VersionActionRestore,
			Target: VersionOperationTarget{
				WorkspaceID: &workspaceID, WorkspaceFileID: &fileID,
			},
			SourceVersion: sourceVersion,
			Outcome:       outcome,
			Reason:        reason,
			Source:        "version_restore",
		})
		if recordErr != nil {
			logger.FromContext(ctx).Warnw("failed to record workspace restore failure", "file_id", fileID, "error", recordErr)
		}
	}()
	if s.repo == nil {
		return nil, fmt.Errorf("restoring a file version requires repository transaction support")
	}
	role, err := s.queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if !wsCanWrite(role) {
		if s.operations != nil {
			if _, fileErr := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{ID: fileID, WorkspaceID: workspaceID}); fileErr == nil {
				if versionRecord, versionErr := s.queries.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
					WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
					ID:              sourceVersionID,
				}); versionErr == nil {
					operationVersion.Number = versionRecord.VersionNumber
					operationConfirmed = true
				}
			}
		}
		return nil, ErrWsForbidden
	}
	file, err := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
		ID:          fileID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	if err := checkWsOwnership(role, file.UploadedBy, callerID); err != nil {
		if s.operations != nil {
			operationConfirmed = true
			if sourceRecord, sourceErr := s.queries.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
				WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
				ID:              sourceVersionID,
			}); sourceErr == nil {
				operationVersion.Number = sourceRecord.VersionNumber
			}
		}
		return nil, err
	}
	source, err := s.queries.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              sourceVersionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	operationVersion.Number = source.VersionNumber
	operationConfirmed = true
	newVersionID := uuid.New()
	destinationKey := workspaceUploadObjectKey(workspaceID, newVersionID)
	bucket := s.storage.GetBucketBaseName()
	if err := s.storage.CopyObject(ctx, source.StorageKey, destinationKey, bucket); err != nil {
		return nil, err
	}
	cleanupDestination := true
	defer func() {
		if cleanupDestination {
			s.deleteRestoreObject(ctx, destinationKey, bucket)
		}
	}()

	tx, err := s.repo.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	txq := s.repo.Queries().WithTx(tx)
	if _, err := txq.LockWorkspace(ctx, workspaceID); err != nil {
		return nil, err
	}
	file, err = txq.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
		ID:          fileID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	source, err = txq.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              sourceVersionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	current, currentErr := txq.GetCurrentWorkspaceFileVersion(ctx, uuid.NullUUID{UUID: fileID, Valid: true})
	if err := ensureExpectedCurrentVersion(current, currentErr, expectedCurrentVersionID); err != nil {
		return nil, err
	}
	quota, err := txq.CheckWorkspaceResourceQuota(ctx, sqlc.CheckWorkspaceResourceQuotaParams{
		ID:            workspaceID,
		IncomingFiles: 0,
		IncomingBytes: source.Size,
	})
	if err != nil {
		return nil, err
	}
	if err := workspaceUploadQuotaError(
		ctx,
		txq,
		workspaceID,
		quota,
		source.Size,
		&sourceVersionID,
		callerID,
		wsCanAdmin(role),
	); err != nil {
		return nil, err
	}
	latest, err := txq.GetLatestWorkspaceFileVersionNumber(ctx, uuid.NullUUID{UUID: fileID, Valid: true})
	if err != nil {
		return nil, err
	}
	if err := txq.ClearCurrentWorkspaceFileVersion(ctx, uuid.NullUUID{UUID: fileID, Valid: true}); err != nil {
		return nil, err
	}
	version, err := txq.InsertFileVersion(ctx, sqlc.InsertFileVersionParams{
		ID:              newVersionID,
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		VersionNumber:   latest + 1,
		StorageKey:      destinationKey,
		Size:            source.Size,
		MimeType:        source.MimeType,
		Checksum:        source.Checksum,
		CreatedBy:       uuid.NullUUID{UUID: callerID, Valid: true},
		SourceVersionID: uuid.NullUUID{
			UUID:  source.ID,
			Valid: true,
		},
		IsCurrent: true,
	})
	if err != nil {
		return nil, err
	}
	if err := txq.UpdateWorkspaceFileCurrentContent(ctx, sqlc.UpdateWorkspaceFileCurrentContentParams{
		ID:          fileID,
		WorkspaceID: workspaceID,
		FileType:    source.MimeType,
		Size:        source.Size,
		Md5Checksum: source.Checksum,
	}); err != nil {
		return nil, err
	}
	if s.operations != nil {
		if err := s.operations.Record(ctx, txq, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   callerID.String(),
			Action:           VersionActionRestore,
			Target: VersionOperationTarget{
				WorkspaceID: &workspaceID, WorkspaceFileID: &fileID,
			},
			SourceVersion: VersionOperationVersion(source.ID, source.VersionNumber),
			ResultVersion: VersionOperationVersion(version.ID, version.VersionNumber),
			Outcome:       VersionOutcomeSucceeded,
			Reason:        "version_restored",
			Source:        "version_restore",
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		cleanupDestination = false
		return nil, err
	}
	committed = true
	cleanupDestination = false
	resultValue := personalVersionResult(version, 0)
	resultValue.FileID = fileID.String()
	return &resultValue, nil
}

func (s *fileVersionService) DeleteWorkspaceVersion(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID) (err error) {
	operationVersion := &versionOperationVersion{ID: versionID}
	operationConfirmed := false
	defer func() {
		if err == nil || !operationConfirmed || s.operations == nil {
			return
		}
		outcome, reason := operationFailureOutcome(err)
		recordErr := s.operations.Record(ctx, s.queries, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   callerID.String(),
			Action:           VersionActionDelete,
			Target: VersionOperationTarget{
				WorkspaceID: &workspaceID, WorkspaceFileID: &fileID,
			},
			SourceVersion: operationVersion,
			Outcome:       outcome,
			Reason:        reason,
			Source:        "version_delete",
		})
		if recordErr != nil {
			logger.FromContext(ctx).Warnw("failed to record workspace delete failure", "file_id", fileID, "error", recordErr)
		}
	}()
	if s.repo == nil {
		return fmt.Errorf("deleting a file version requires repository transaction support")
	}

	tx, err := s.repo.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txq := s.repo.Queries().WithTx(tx)
	if _, err := txq.LockWorkspace(ctx, workspaceID); err != nil {
		return err
	}
	role, err := txq.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWsForbidden
		}
		return err
	}
	file, err := txq.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
		ID:          fileID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileVersionNotFound
		}
		return err
	}
	if err := checkWsOwnership(role, file.UploadedBy, callerID); err != nil {
		if s.operations != nil {
			operationConfirmed = true
			if versionRecord, versionErr := txq.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
				WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
				ID:              versionID,
			}); versionErr == nil {
				operationVersion.Number = versionRecord.VersionNumber
			}
		}
		return err
	}
	version, err := txq.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              versionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFileVersionNotFound
		}
		return err
	}
	operationVersion.Number = version.VersionNumber
	operationConfirmed = true
	if version.IsCurrent {
		return ErrFileVersionIsCurrent
	}
	deleted, err := txq.DeleteWorkspaceFileVersion(ctx, sqlc.DeleteWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              versionID,
	})
	if err != nil {
		return err
	}
	if deleted == 0 {
		return ErrFileVersionNotFound
	}
	if s.operations != nil {
		if err := s.operations.Record(ctx, txq, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   callerID.String(),
			Action:           VersionActionDelete,
			Target: VersionOperationTarget{
				WorkspaceID: &workspaceID, WorkspaceFileID: &fileID,
			},
			SourceVersion: VersionOperationVersion(version.ID, version.VersionNumber),
			Outcome:       VersionOutcomeSucceeded,
			Reason:        "version_deleted",
			Source:        "version_delete",
		}); err != nil {
			return err
		}
	}
	if err := s.storage.DeleteObjectFromBucket(ctx, version.StorageKey, s.storage.GetBucketBaseName()); err != nil {
		return fmt.Errorf("deleting file version object: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func (s *fileVersionService) UpdateWorkspaceVersionComment(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID, comment string, expectedCurrentVersionID *uuid.UUID) (result *FileVersionResult, err error) {
	operationVersion := &versionOperationVersion{ID: versionID}
	operationConfirmed := false
	defer func() {
		if err == nil || !operationConfirmed || s.operations == nil {
			return
		}
		outcome, reason := operationFailureOutcome(err)
		recordErr := s.operations.Record(ctx, s.queries, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   callerID.String(),
			Action:           VersionActionCommentUpdate,
			Target: VersionOperationTarget{
				WorkspaceID: &workspaceID, WorkspaceFileID: &fileID,
			},
			SourceVersion: operationVersion,
			Outcome:       outcome,
			Reason:        reason,
			Source:        "version_comment",
		})
		if recordErr != nil {
			logger.FromContext(ctx).Warnw("failed to record workspace comment failure", "file_id", fileID, "error", recordErr)
		}
	}()
	if s.repo == nil {
		return nil, fmt.Errorf("updating a file version comment requires repository transaction support")
	}
	tx, err := s.repo.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txq := s.repo.Queries().WithTx(tx)
	if _, err := txq.LockWorkspace(ctx, workspaceID); err != nil {
		return nil, versionStorageError(err)
	}
	role, err := txq.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: callerID})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if !wsCanWrite(role) {
		if s.operations != nil {
			if _, fileErr := txq.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{ID: fileID, WorkspaceID: workspaceID}); fileErr == nil {
				if versionRecord, versionErr := txq.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
					WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
					ID:              versionID,
				}); versionErr == nil {
					operationVersion.Number = versionRecord.VersionNumber
					operationConfirmed = true
				}
			}
		}
		return nil, ErrWsForbidden
	}
	if _, err := txq.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{ID: fileID, WorkspaceID: workspaceID}); err != nil {
		return nil, versionStorageError(err)
	}
	versionRecord, err := txq.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              versionID,
	})
	if err != nil {
		return nil, versionStorageError(err)
	}
	operationVersion.Number = versionRecord.VersionNumber
	operationConfirmed = true
	current, currentErr := txq.GetCurrentWorkspaceFileVersion(ctx, uuid.NullUUID{UUID: fileID, Valid: true})
	if err := ensureExpectedCurrentVersion(current, currentErr, expectedCurrentVersionID); err != nil {
		return nil, err
	}
	if err := validateVersionComment(comment); err != nil {
		return nil, err
	}
	version, err := txq.SetWorkspaceFileVersionComment(ctx, sqlc.SetWorkspaceFileVersionCommentParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              versionID,
		Comment:         comment,
	})
	if err != nil {
		return nil, versionStorageError(err)
	}
	if s.operations != nil {
		if err := s.operations.Record(ctx, txq, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   callerID.String(),
			Action:           VersionActionCommentUpdate,
			Target: VersionOperationTarget{
				WorkspaceID: &workspaceID, WorkspaceFileID: &fileID,
			},
			SourceVersion: VersionOperationVersion(version.ID, version.VersionNumber),
			ResultVersion: VersionOperationVersion(version.ID, version.VersionNumber),
			Outcome:       VersionOutcomeSucceeded,
			Reason:        "comment_updated",
			Source:        "version_comment",
			Detail:        map[string]any{"comment_present": comment != ""},
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	logger.FromContext(ctx).Infow("file version comment updated", "workspace_id", workspaceID, "file_id", fileID, "version_id", versionID, "caller_id", callerID, "comment_present", comment != "")
	resultValue := personalVersionResult(version, 0)
	resultValue.FileID = fileID.String()
	return &resultValue, nil
}

func (s *fileVersionService) GetWorkspaceVersion(ctx context.Context, workspaceID, fileID, versionID, callerID uuid.UUID) (*FileVersionResult, error) {
	if _, err := s.queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if _, err := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
		ID:          fileID,
		WorkspaceID: workspaceID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	version, err := s.queries.GetWorkspaceFileVersion(ctx, sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              versionID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFileVersionNotFound
		}
		return nil, err
	}
	result := personalVersionResult(version, 0)
	result.FileID = fileID.String()
	return &result, nil
}

func versionPageArgs(cursor string, limit int) (int32, int, error) {
	if limit <= 0 {
		limit = defaultVersionPageLimit
	}
	if limit > maxVersionPageLimit {
		limit = maxVersionPageLimit
	}
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return 0, limit, nil
	}
	parsed, err := strconv.ParseInt(cursor, 10, 32)
	if err != nil || parsed <= 0 {
		return 0, 0, ErrInvalidVersionCursor
	}
	return int32(parsed), limit, nil
}

func nullableUUIDString(value uuid.NullUUID) string {
	if !value.Valid {
		return ""
	}
	return value.UUID.String()
}

func ensureExpectedCurrentVersion(current sqlc.FileVersion, currentErr error, expected *uuid.UUID) error {
	if currentErr != nil {
		if errors.Is(currentErr, sql.ErrNoRows) {
			if expected != nil {
				return ErrVersionConflict
			}
			return nil
		}
		return currentErr
	}
	if expected != nil && current.ID != *expected {
		return ErrVersionConflict
	}
	return nil
}

func validateVersionComment(comment string) error {
	if !utf8.ValidString(comment) || strings.IndexFunc(comment, unicode.IsControl) >= 0 {
		return ErrVersionCommentInvalid
	}
	if utf8.RuneCountInString(comment) > maxVersionCommentLength {
		return ErrVersionCommentTooLong
	}
	return nil
}

func versionStorageError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrFileVersionNotFound
	}
	return err
}

func (s *fileVersionService) deleteRestoreObject(ctx context.Context, objectKey, bucket string) {
	if err := s.storage.DeleteObjectFromBucket(ctx, objectKey, bucket); err != nil {
		logger.FromContext(ctx).Errorw("error deleting failed restore object", "object", objectKey, "error", err)
	}
}

func personalVersionResult(version sqlc.FileVersion, fileID int32) FileVersionResult {
	return FileVersionResult{
		ID:              version.ID,
		FileID:          strconv.FormatInt(int64(fileID), 10),
		VersionNumber:   version.VersionNumber,
		Size:            version.Size,
		MIMEType:        version.MimeType.String,
		Checksum:        version.Checksum.String,
		CreatedBy:       nullableUUIDString(version.CreatedBy),
		CreatedAt:       version.CreatedAt.Format(time.RFC3339),
		IsCurrent:       version.IsCurrent,
		SourceVersionID: nullableUUIDString(version.SourceVersionID),
		Comment:         version.Comment.String,
	}
}

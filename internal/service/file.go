package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/google/uuid"
	"github.com/microcosm-cc/bluemonday"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
	"github.com/tscrond/fluxsend-backend/pkg"
)

// FileTreeEntry describes a single file within the virtual filesystem tree.
type FileTreeEntry struct {
	ID                   int32  `json:"id"`
	Name                 string `json:"name"`
	FileType             string `json:"file_type"`
	Size                 int64  `json:"size"`
	MD5Checksum          string `json:"md5_checksum"`
<<<<<<< Updated upstream
	CreatedAt            string `json:"created_at"`
=======
>>>>>>> Stashed changes
	CurrentVersionNumber int32  `json:"current_version_number"`
}

// FilesTree is the result of a directory listing at a given path.
type FilesTree struct {
	Path    string          `json:"path"`
	Folders []string        `json:"folders"`
	Files   []FileTreeEntry `json:"files"`
}

// FileService encapsulates all business logic for file management.
type FileService interface {
	CreateUploadWithId(ctx context.Context, fd *filedata.CreateUploadIdParams) (*filedata.CreateUploadIdResponse, error)
	UploadPart(ctx context.Context, uploadId string, userID uuid.UUID, partNumber int32, body io.ReadCloser, size int64) (*filedata.UploadPartResult, error)
	AbortUpload(ctx context.Context, uploadId string, userID uuid.UUID) (*filedata.AbortUploadResult, error)
	CompleteUpload(ctx context.Context, uploadId string, userID uuid.UUID) (*filedata.CompleteUploadResult, error)
	Upload(ctx context.Context, fd *filedata.FileData) error
	GetFilesTree(ctx context.Context, userID uuid.UUID, path string) (*FilesTree, error)
	GetFolders(ctx context.Context, userID uuid.UUID, path string) ([]string, error)
	DeleteFile(ctx context.Context, userID uuid.UUID, fileName string) error
	DeleteFiles(ctx context.Context, userID uuid.UUID, fileNames []string) (deleted []string, failed []string, err error)
	DeleteFolder(ctx context.Context, userID uuid.UUID, folderPath string, recursive bool) (int, error)
	MoveFile(ctx context.Context, userID uuid.UUID, source, destination string) error
	MoveFolder(ctx context.Context, userID uuid.UUID, source, destination string) (int, error)
	GetNote(ctx context.Context, userID uuid.UUID, checksum, fileName string) (string, error)
	UpsertNote(ctx context.Context, userID uuid.UUID, checksum, fileName, content string) (string, error)
}

type fileService struct {
	log        *zap.SugaredLogger
	queries    sqlc.Querier
	storage    storagetypes.ObjectStorage
	sanitizer  *bluemonday.Policy
	repository repo.Repository
	operations *VersionOperationRecorder
}

func NewFileService(log *zap.SugaredLogger, queries sqlc.Querier, storage storagetypes.ObjectStorage, sanitizer *bluemonday.Policy, repository repo.Repository) FileService {
	return newFileService(log, queries, storage, sanitizer, repository, nil)
}

func NewFileServiceWithVersionOperations(log *zap.SugaredLogger, queries sqlc.Querier, storage storagetypes.ObjectStorage, sanitizer *bluemonday.Policy, repository repo.Repository, operations *VersionOperationRecorder) FileService {
	return newFileService(log, queries, storage, sanitizer, repository, operations)
}

func newFileService(log *zap.SugaredLogger, queries sqlc.Querier, storage storagetypes.ObjectStorage, sanitizer *bluemonday.Policy, repository repo.Repository, operations *VersionOperationRecorder) FileService {
	return &fileService{
		log:        log,
		queries:    queries,
		storage:    storage,
		sanitizer:  sanitizer,
		repository: repository,
		operations: operations,
	}
}

var (
	ErrMultipartUploadClosed      = errors.New("multipart upload is not open")
	ErrMultipartUploadIncomplete  = errors.New("multipart upload is incomplete")
	ErrMultipartUploadUnsupported = errors.New("multipart upload backend is not supported")
)

func (s *fileService) UploadPart(ctx context.Context, uploadId string, userID uuid.UUID, partNumber int32, body io.ReadCloser, size int64) (*filedata.UploadPartResult, error) {
	if body != nil {
		defer body.Close()
	}
	if partNumber <= 0 {
		return nil, fmt.Errorf("%w: invalid part number", storagetypes.ErrTypeConversion)
	}
	if size <= 0 {
		return nil, fmt.Errorf("%w: invalid part size", storagetypes.ErrTypeConversion)
	}

	id, err := uuid.Parse(uploadId)
	if err != nil {
		return nil, fmt.Errorf("invalid_upload_id")
	}

	upload, err := s.queries.GetFileUploadById(ctx, id)
	if err != nil {
		return nil, err
	}
	if upload.WorkspaceID.Valid {
		return nil, fmt.Errorf("invalid_upload_id")
	}
	if upload.OwnerID != userID {
		return nil, ErrAccessDenied
	}

	if upload.Status != "uploading" {
		return nil, fmt.Errorf("upload_closed")
	}

	if !upload.StorageUploadID.Valid || strings.TrimSpace(upload.StorageUploadID.String) == "" {
		return nil, fmt.Errorf("%w: missing storage upload id", storagetypes.ErrUploadFailed)
	}

	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), upload.OwnerID)
	if err != nil {
		return nil, fmt.Errorf("resolving bucket: %w", err)
	}
	uploadPartResult, err := s.storage.UploadPart(
		ctx,
		bucket,
		upload.StorageMapping.String(),
		upload.StorageUploadID.String,
		partNumber,
		body,
		size,
	)
	if err != nil {
		s.log.Errorw("error uploading chunk to s3", "err", err)
		return nil, err
	}
	if uploadPartResult == nil {
		return nil, fmt.Errorf("%w: storage backend returned empty part result", storagetypes.ErrUploadFailed)
	}

	metadata, err := json.Marshal(uploadPartResult.StorageMetadata)
	if err != nil {
		return nil, err
	}

	_, err = s.queries.SaveFileUploadPart(ctx, sqlc.SaveFileUploadPartParams{
		ID:              upload.ID,
		PartNumber:      partNumber,
		StorageMetadata: metadata,
		Size:            uploadPartResult.Size,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMultipartUploadClosed
		}
		logger.FromContext(ctx).Errorw("error updating file upload parts DB ", "chunk_id", partNumber, "error", err)
		return nil, err
	}

	return &filedata.UploadPartResult{
		PartNumber:      uploadPartResult.PartNumber,
		Size:            uploadPartResult.Size,
		StorageMetadata: uploadPartResult.StorageMetadata,
	}, nil
}

func (s *fileService) AbortUpload(ctx context.Context, uploadId string, userID uuid.UUID) (*filedata.AbortUploadResult, error) {
	id, err := uuid.Parse(uploadId)
	if err != nil {
		return nil, fmt.Errorf("invalid_upload_id")
	}

	upload, err := s.queries.GetFileUploadById(ctx, id)
	if err != nil {
		return nil, err
	}
	if upload.WorkspaceID.Valid {
		return nil, fmt.Errorf("invalid_upload_id")
	}
	if upload.OwnerID != userID {
		return nil, ErrAccessDenied
	}

	switch upload.Status {
	case "completed", "aborted", "failed":
		return uploadAbortResult(upload), nil
	case "uploading":
	default:
		return uploadAbortResult(upload), nil
	}

	abortedUpload, err := s.queries.AbortFileUpload(ctx, upload.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			refreshed, refreshErr := s.queries.GetFileUploadById(ctx, upload.ID)
			if refreshErr != nil {
				return nil, refreshErr
			}
			return uploadAbortResult(refreshed), nil
		}
		return nil, err
	}

	if !abortedUpload.StorageUploadID.Valid || strings.TrimSpace(abortedUpload.StorageUploadID.String) == "" {
		if err := s.queries.DeleteFileUploadPartsByUploadID(ctx, abortedUpload.ID); err != nil {
			return nil, err
		}
		return uploadAbortResult(abortedUpload), nil
	}

	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), abortedUpload.OwnerID)
	if err != nil {
		_, _ = s.queries.FailFileUpload(ctx, abortedUpload.ID)
		return nil, fmt.Errorf("resolving bucket: %w", err)
	}

	if err := s.storage.AbortMultipartUpload(ctx, bucket, abortedUpload.StorageMapping.String(), abortedUpload.StorageUploadID.String); err != nil {
		_, _ = s.queries.FailFileUpload(ctx, abortedUpload.ID)
		return nil, err
	}

	if err := s.queries.DeleteFileUploadPartsByUploadID(ctx, abortedUpload.ID); err != nil {
		return nil, err
	}

	return uploadAbortResult(abortedUpload), nil
}

func (s *fileService) CompleteUpload(ctx context.Context, uploadId string, userID uuid.UUID) (*filedata.CompleteUploadResult, error) {
	result, err := s.completeUpload(ctx, uploadId, userID)
	if err != nil && s.operations != nil {
		if uploadID, parseErr := uuid.Parse(uploadId); parseErr == nil {
			outcome, reason := operationFailureOutcome(err)
			recordErr := s.operations.Record(ctx, s.queries, VersionOperationInput{
				DefaultActorKind: "session",
				DefaultActorID:   userID.String(),
				Action:           VersionActionUploadComplete,
				Target:           VersionOperationTarget{UploadID: &uploadID},
				Outcome:          outcome,
				Reason:           reason,
				Source:           "multipart_upload",
			})
			if recordErr != nil {
				logger.FromContext(ctx).Errorw("failed to record upload completion operation", "upload_id", uploadID, "error", recordErr)
			}
		}
	}
	return result, err
}

func (s *fileService) completeUpload(ctx context.Context, uploadId string, userID uuid.UUID) (*filedata.CompleteUploadResult, error) {
	id, err := uuid.Parse(uploadId)
	if err != nil {
		return nil, fmt.Errorf("invalid_upload_id")
	}

	upload, err := s.queries.GetFileUploadById(ctx, id)
	if err != nil {
		return nil, err
	}
	if upload.WorkspaceID.Valid {
		return nil, fmt.Errorf("invalid_upload_id")
	}
	if upload.OwnerID != userID {
		return nil, ErrAccessDenied
	}

	if upload.Status == "completed" {
		return s.completedPersonalUploadResult(ctx, upload)
	}

	if upload.Status != "uploading" {
		return nil, ErrMultipartUploadClosed
	}

	if !upload.StorageUploadID.Valid || strings.TrimSpace(upload.StorageUploadID.String) == "" {
		return nil, fmt.Errorf("%w: missing storage upload id", storagetypes.ErrUploadFailed)
	}

	partRows, err := s.queries.ListFileUploadPartsByUploadID(ctx, upload.ID)
	if err != nil {
		return nil, err
	}

	parts, uploadedSize, err := buildCompletedParts(partRows, upload.ExpectedSize)
	if err != nil {
		return nil, err
	}

	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), upload.OwnerID)
	if err != nil {
		return nil, fmt.Errorf("resolving bucket: %w", err)
	}

	if s.repository == nil {
		return nil, fmt.Errorf("multipart completion requires repository transaction support")
	}

	completed, err := s.storage.CompleteMultipartUpload(
		ctx,
		bucket,
		upload.StorageMapping.String(),
		upload.StorageUploadID.String,
		parts,
	)
	if err != nil {
		s.log.Errorw("error completing multipart upload", "upload_id", upload.ID, "err", err)
		return nil, err
	}
	if completed == nil {
		return nil, fmt.Errorf("%w: storage backend returned empty completion result", storagetypes.ErrUploadFailed)
	}

	checksum := strings.TrimSpace(completed.ETag)
	if checksum == "" {
		checksum = upload.StorageMapping.String()
	}

	privateDownloadToken, err := pkg.RandToken(32)
	if err != nil {
		s.cleanupCompletedMultipartObject(ctx, upload, bucket, "token generation failure")
		return nil, err
	}

	tx, err := s.repository.BeginTx(ctx, nil)
	if err != nil {
		s.handleCompletedUploadFailure(ctx, upload, bucket, "begin tx failure")
		return nil, err
	}

	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	txq := s.repository.Queries().WithTx(tx)
	if _, err := txq.LockUserForUpdate(ctx, upload.OwnerID); err != nil {
		s.handleCompletedUploadFailure(ctx, upload, bucket, "quota lock failure")
		return nil, err
	}
	quota, err := txq.CheckUploadQuotaIncoming(ctx, sqlc.CheckUploadQuotaIncomingParams{
		ID:       upload.OwnerID,
		Size:     uploadedSize,
		FileName: upload.FileName,
	})
	if err != nil {
		s.handleCompletedUploadFailure(ctx, upload, bucket, "quota check failure")
		return nil, err
	}
	if err := personalUploadQuotaError(ctx, txq, upload.OwnerID, quota, uploadedSize, nil); err != nil {
		s.handleCompletedUploadFailure(ctx, upload, bucket, "quota exceeded")
		return nil, err
	}

	file, err := publishPersonalFileVersion(
		ctx,
		txq,
		upload.OwnerID,
		upload.FileName,
		upload.FileType,
		uploadedSize,
		checksum,
		upload.StorageMapping,
		privateDownloadToken,
	)
	if err != nil {
		s.handleCompletedUploadFailure(ctx, upload, bucket, "file insert failure")
		return nil, err
	}

	if _, err := txq.CompleteFileUploadWithVersion(ctx, sqlc.CompleteFileUploadWithVersionParams{
		ID:              upload.ID,
		UploadedSize:    uploadedSize,
		ResultVersionID: uuid.NullUUID{UUID: upload.StorageMapping, Valid: true},
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = tx.Rollback()
			committed = true

			refreshed, refreshErr := s.queries.GetFileUploadById(ctx, upload.ID)
			if refreshErr == nil {
				switch refreshed.Status {
				case "completed":
					result, resultErr := s.completedPersonalUploadResult(ctx, refreshed)
					if resultErr == nil {
						return result, nil
					}
				case "aborted":
					s.cleanupCompletedMultipartObject(ctx, upload, bucket, "upload completion closed")
					return nil, ErrMultipartUploadClosed
				case "failed":
					s.cleanupCompletedMultipartObject(ctx, upload, bucket, "upload completion closed")
					return nil, ErrMultipartUploadClosed
				}
			}

			s.handleCompletedUploadFailure(ctx, upload, bucket, "upload completion closed")
			return nil, ErrMultipartUploadClosed
		}
		s.handleCompletedUploadFailure(ctx, upload, bucket, "upload completion update failure")
		return nil, err
	}
	if s.operations != nil {
		resultVersion, versionErr := txq.GetPersonalFileVersionByID(ctx, upload.StorageMapping)
		if versionErr != nil {
			return nil, versionErr
		}
		if err := s.operations.Record(ctx, txq, VersionOperationInput{
			DefaultActorKind: "session",
			DefaultActorID:   userID.String(),
			Action:           VersionActionUploadComplete,
			Target: VersionOperationTarget{
				PersonalFileID: &file.ID,
			},
			ResultVersion: VersionOperationVersion(resultVersion.ID, resultVersion.VersionNumber),
			Outcome:       VersionOutcomeSucceeded,
			Reason:        "upload_published",
			Source:        "multipart_upload",
		}); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		s.handleCompletedUploadFailure(ctx, upload, bucket, "commit failure")
		return nil, err
	}
	committed = true

	return &filedata.CompleteUploadResult{
		UploadId:    upload.ID.String(),
		FileName:    file.FileName,
		Md5Checksum: file.Md5Checksum,
		Size:        uploadedSize,
	}, nil
}

func uploadAbortResult(upload sqlc.FileUpload) *filedata.AbortUploadResult {
	return &filedata.AbortUploadResult{
		UploadId:     upload.ID.String(),
		Status:       upload.Status,
		UploadedSize: upload.UploadedSize,
	}
}

func (s *fileService) completedPersonalUploadResult(ctx context.Context, upload sqlc.FileUpload) (*filedata.CompleteUploadResult, error) {
	if upload.ResultVersionID.Valid {
		version, err := s.queries.GetPersonalFileVersionByID(ctx, upload.ResultVersionID.UUID)
		if err != nil {
			return nil, err
		}
		return &filedata.CompleteUploadResult{
			UploadId:    upload.ID.String(),
			FileName:    upload.FileName,
			Md5Checksum: version.Checksum.String,
			Size:        version.Size,
		}, nil
	}

	// Backward compatibility for uploads completed before version persistence.
	file, err := s.queries.GetFileByOwnerAndName(ctx, sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  upload.OwnerID,
		FileName: upload.FileName,
	})
	if err != nil {
		return nil, err
	}
	return &filedata.CompleteUploadResult{
		UploadId:    upload.ID.String(),
		FileName:    file.FileName,
		Md5Checksum: file.Md5Checksum,
		Size:        upload.UploadedSize,
	}, nil
}

func (s *fileService) handleCompletedUploadFailure(ctx context.Context, upload sqlc.FileUpload, bucket, reason string) {
	if _, err := s.queries.FailFileUpload(ctx, upload.ID); err != nil {
		logger.FromContext(ctx).Errorw("error marking upload failed", "upload_id", upload.ID, "reason", reason, "error", err)
	}
	s.cleanupCompletedMultipartObject(ctx, upload, bucket, reason)
}

func (s *fileService) cleanupCompletedMultipartObject(ctx context.Context, upload sqlc.FileUpload, bucket, reason string) {
	if delErr := s.storage.DeleteObjectFromBucket(ctx, upload.StorageMapping.String(), bucket); delErr != nil {
		logger.FromContext(ctx).Errorw("error deleting completed multipart object after failure", "upload_id", upload.ID, "reason", reason, "object", upload.StorageMapping.String(), "error", delErr)
	}
}

func (s *fileService) CreateUploadWithId(ctx context.Context, fd *filedata.CreateUploadIdParams) (*filedata.CreateUploadIdResponse, error) {

	fileName := fd.FileName
	if fd.Folder != "" {
		fileName = fd.Folder + "/" + fileName
	}

	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), fd.OwnerUserID)
	if err != nil {
		return nil, err
	}

	storageMapping := uuid.New()
	uploadId, err := s.storage.CreateMultipartUpload(ctx, bucket, storageMapping.String(), fd.ContentType)
	if err != nil {
		logger.FromContext(ctx).Errorw("error creating file upload ID", "error", err)
		return nil, err
	}
	if uploadId == nil || strings.TrimSpace(*uploadId) == "" {
		return nil, fmt.Errorf("%w: storage backend returned empty upload id", storagetypes.ErrUploadFailed)
	}
	storageBackend := strings.TrimSpace(strings.ToLower(fd.StorageBackend))
	if storageBackend == "" {
		storageBackend = "s3"
	}

	result, err := s.queries.CreateFileUpload(ctx, sqlc.CreateFileUploadParams{
		OwnerID:         fd.OwnerUserID,
		WorkspaceID:     uuid.NullUUID{},
		Path:            "/",
		StorageBackend:  storageBackend,
		StorageUploadID: sql.NullString{Valid: true, String: *uploadId},
		StorageMapping:  storageMapping,
		FileName:        fileName,
		FileType:        sql.NullString{Valid: strings.TrimSpace(fd.ContentType) != "", String: fd.ContentType},
		ExpectedSize:    fd.Size,
		Status:          "uploading",
	})
	if err != nil {
		logger.FromContext(ctx).Errorw("error creating new file upload", "error", err)
		if abortErr := s.storage.AbortMultipartUpload(ctx, bucket, storageMapping.String(), *uploadId); abortErr != nil {
			logger.FromContext(ctx).Warnw("error aborting multipart upload after DB failure", "error", abortErr)
		}
		return nil, err
	}

	return &filedata.CreateUploadIdResponse{
		UploadId:  result.ID.String(),
		ChunkSize: pkg.OptimalChunkSize(fd.Size),
	}, nil
}

func (s *fileService) Upload(ctx context.Context, fd *filedata.FileData) error {
	fileName := fd.RequestHeaders.Filename
	if fd.Folder != "" {
		fileName = fd.Folder + "/" + fileName
	}
	if s.repository == nil {
		return fmt.Errorf("file upload requires repository transaction support")
	}

	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), fd.OwnerUserID)
	if err != nil {
		return err
	}

	contentType := fd.RequestHeaders.Header.Get("Content-Type")
	if contentType == "" {
		buffer := make([]byte, 512)
		_, readErr := fd.MultipartFile.Read(buffer)
		if readErr != nil && readErr != io.EOF {
			return readErr
		}
		fd.MultipartFile.Seek(0, io.SeekStart)
		contentType = http.DetectContentType(buffer)
	}

	storageMapping := uuid.New()

	result, err := s.storage.PutObject(ctx, bucket, storageMapping.String(), fd.MultipartFile, fd.RequestHeaders.Size, contentType)
	if err != nil {
		logger.FromContext(ctx).Errorw("error uploading file", "error", err)
		return err
	}
	cleanupObject := func(reason string) {
		if delErr := s.storage.DeleteObjectFromBucket(ctx, storageMapping.String(), bucket); delErr != nil {
			logger.FromContext(ctx).Errorw("error deleting object during rollback", "object", storageMapping.String(), "reason", reason, "error", delErr)
		}
	}

	privateDownloadToken, err := pkg.RandToken(32)
	if err != nil {
		logger.FromContext(ctx).Errorw("error generating private download token", "error", err)
		cleanupObject("token generation failure")
		return err
	}

	tx, err := s.repository.BeginTx(ctx, nil)
	if err != nil {
		cleanupObject("begin tx failure")
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	txq := s.repository.Queries().WithTx(tx)
	if _, err := txq.LockUserForUpdate(ctx, fd.OwnerUserID); err != nil {
		cleanupObject("quota lock failure")
		return err
	}
	quota, err := txq.CheckUploadQuotaIncoming(ctx, sqlc.CheckUploadQuotaIncomingParams{
		ID:       fd.OwnerUserID,
		Size:     result.Size,
		FileName: fileName,
	})
	if err != nil {
		cleanupObject("quota check failure")
		return err
	}
	if err := personalUploadQuotaError(ctx, txq, fd.OwnerUserID, quota, result.Size, nil); err != nil {
		cleanupObject("quota exceeded")
		return err
	}

	file, err := publishPersonalFileVersion(
		ctx,
		txq,
		fd.OwnerUserID,
		fileName,
		sql.NullString{Valid: true, String: result.ContentType},
		result.Size,
		result.MD5,
		storageMapping,
		privateDownloadToken,
	)
	if err != nil {
		logger.FromContext(ctx).Errorw("error inserting file to DB, removing object from storage", "error", err)
		cleanupObject("file insert failure")
		return storagetypes.ErrUploadFailed
	}
	if err := tx.Commit(); err != nil {
		logger.FromContext(ctx).Errorw("error committing file upload; keeping stored object because commit outcome is unknown", "object", storageMapping.String(), "error", err)
		return err
	}
	committed = true
	logger.FromContext(ctx).Infow("file uploaded", "file", fileName, "checksum", file.Md5Checksum)
	return nil
}

// publishPersonalFileVersion appends an immutable version while the caller
// holds the user lock. For a new logical file it creates the current metadata
// and v1 in the same transaction.
func publishPersonalFileVersion(
	ctx context.Context,
	queries *sqlc.Queries,
	ownerID uuid.UUID,
	fileName string,
	fileType sql.NullString,
	size int64,
	checksum string,
	versionID uuid.UUID,
	privateDownloadToken string,
) (sqlc.File, error) {
	checksumValue := sql.NullString{String: checksum, Valid: strings.TrimSpace(checksum) != ""}
	createdBy := uuid.NullUUID{UUID: ownerID, Valid: true}
	version := sqlc.InsertFileVersionParams{
		ID:              versionID,
		VersionNumber:   1,
		StorageKey:      versionID.String(),
		Size:            size,
		MimeType:        fileType,
		Checksum:        checksumValue,
		CreatedBy:       createdBy,
		SourceVersionID: uuid.NullUUID{},
		Comment:         sql.NullString{},
		IsCurrent:       true,
	}

	file, err := queries.LockFileByOwnerAndName(ctx, sqlc.LockFileByOwnerAndNameParams{
		OwnerID:  ownerID,
		FileName: fileName,
	})
	if errors.Is(err, sql.ErrNoRows) {
		file, err = queries.InsertFile(ctx, sqlc.InsertFileParams{
			OwnerID:              ownerID,
			FileName:             fileName,
			FileType:             fileType,
			Size:                 sql.NullInt64{Valid: true, Int64: size},
			Md5Checksum:          checksum,
			PrivateDownloadToken: sql.NullString{Valid: true, String: privateDownloadToken},
			StorageMapping:       versionID,
		})
		if err != nil {
			return sqlc.File{}, err
		}
		version.PersonalFileID = sql.NullInt32{Int32: file.ID, Valid: true}
		if _, err := queries.InsertFileVersion(ctx, version); err != nil {
			return sqlc.File{}, err
		}
		return file, nil
	}
	if err != nil {
		return sqlc.File{}, err
	}

	current, err := queries.GetCurrentPersonalFileVersion(ctx, sql.NullInt32{Int32: file.ID, Valid: true})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return sqlc.File{}, err
	}
	version.PersonalFileID = sql.NullInt32{Int32: file.ID, Valid: true}
	if err == nil {
		version.VersionNumber = current.VersionNumber + 1
	}
	if err := queries.ClearCurrentPersonalFileVersion(ctx, sql.NullInt32{Int32: file.ID, Valid: true}); err != nil {
		return sqlc.File{}, err
	}
	if _, err := queries.InsertFileVersion(ctx, version); err != nil {
		return sqlc.File{}, err
	}
	if err := queries.UpdateFileCurrentContent(ctx, sqlc.UpdateFileCurrentContentParams{
		ID:             file.ID,
		FileType:       fileType,
		Size:           sql.NullInt64{Valid: true, Int64: size},
		Md5Checksum:    checksum,
		StorageMapping: versionID,
	}); err != nil {
		return sqlc.File{}, err
	}

	file.FileType = fileType
	file.Size = sql.NullInt64{Valid: true, Int64: size}
	file.Md5Checksum = checksum
	file.StorageMapping = versionID
	return file, nil
}

func buildCompletedParts(rows []sqlc.FileUploadPart, expectedSize int64) ([]storagetypes.CompletedPart, int64, error) {
	if len(rows) == 0 {
		return nil, 0, ErrMultipartUploadIncomplete
	}

	parts := make([]storagetypes.CompletedPart, 0, len(rows))
	var uploadedSize int64
	expectedPartNumber := int32(1)

	for _, row := range rows {
		if row.PartNumber != expectedPartNumber {
			return nil, 0, ErrMultipartUploadIncomplete
		}
		if row.Size <= 0 {
			return nil, 0, ErrMultipartUploadIncomplete
		}

		metadata := map[string]any{}
		if len(row.StorageMetadata) > 0 {
			if err := json.Unmarshal(row.StorageMetadata, &metadata); err != nil {
				return nil, 0, fmt.Errorf("%w: invalid multipart storage metadata", storagetypes.ErrTypeConversion)
			}
		}

		parts = append(parts, storagetypes.CompletedPart{
			PartNumber:      row.PartNumber,
			Size:            row.Size,
			StorageMetadata: metadata,
		})
		uploadedSize += row.Size
		expectedPartNumber++
	}

	if uploadedSize != expectedSize {
		return nil, 0, ErrMultipartUploadIncomplete
	}

	return parts, uploadedSize, nil
}

func (s *fileService) GetFilesTree(ctx context.Context, userID uuid.UUID, path string) (*FilesTree, error) {
	filesByOwner, err := s.queries.GetFilesWithCurrentVersionsByOwner(ctx, userID)
	if err != nil {
		return nil, err
	}

	foldersSet := map[string]struct{}{}
	files := make([]FileTreeEntry, 0)
	for _, f := range filesByOwner {
		rel, include := relativeToPath(f.FileName, path)
		if !include || rel == "" {
			continue
		}
		if slash := strings.Index(rel, "/"); slash >= 0 {
			foldersSet[rel[:slash]] = struct{}{}
			continue
		}
		files = append(files, FileTreeEntry{
			ID:                   f.ID,
			Name:                 f.FileName,
			FileType:             f.FileType.String,
			Size:                 f.Size.Int64,
			MD5Checksum:          f.Md5Checksum,
<<<<<<< Updated upstream
			CreatedAt:            f.CreatedAt.String(),
=======
>>>>>>> Stashed changes
			CurrentVersionNumber: f.CurrentVersionNumber,
		})
	}

	folders := make([]string, 0, len(foldersSet))
	for folder := range foldersSet {
		folders = append(folders, folder)
	}
	sort.Strings(folders)
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })

	return &FilesTree{Path: path, Folders: folders, Files: files}, nil
}

func (s *fileService) GetFolders(ctx context.Context, userID uuid.UUID, path string) ([]string, error) {
	filesByOwner, err := s.queries.GetFilesByOwner(ctx, userID)
	if err != nil {
		return nil, err
	}

	foldersSet := map[string]struct{}{}
	for _, f := range filesByOwner {
		rel, include := relativeToPath(f.FileName, path)
		if !include || rel == "" {
			continue
		}
		if slash := strings.Index(rel, "/"); slash >= 0 {
			foldersSet[rel[:slash]] = struct{}{}
		}
	}

	folders := make([]string, 0, len(foldersSet))
	for folder := range foldersSet {
		folders = append(folders, folder)
	}
	sort.Strings(folders)
	return folders, nil
}

func (s *fileService) DeleteFile(ctx context.Context, userID uuid.UUID, fileName string) error {
	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), userID)
	if err != nil {
		return fmt.Errorf("resolving bucket: %w", err)
	}

	fileRow, err := s.queries.GetFileByOwnerAndName(ctx, sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  userID,
		FileName: fileName,
	})
	if err != nil {
		return err
	}

	keys, err := s.personalVersionStorageKeys(ctx, fileRow.ID, fileRow.StorageMapping)
	if err != nil {
		return err
	}
	if err := s.deletePersonalVersionObjects(ctx, bucket, keys); err != nil {
		return fmt.Errorf("deleting object from storage: %w", err)
	}

	return s.queries.DeleteFileByNameAndId(ctx, sqlc.DeleteFileByNameAndIdParams{
		OwnerID:  userID,
		FileName: fileName,
	})
}

func (s *fileService) DeleteFiles(ctx context.Context, userID uuid.UUID, fileNames []string) (deleted []string, failed []string, err error) {
	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), userID)
	if err != nil {
		return nil, nil, fmt.Errorf("resolving bucket: %w", err)
	}

	type resolvedEntry struct {
		logicalName string
		objectKeys  []string
	}

	resolved := make([]resolvedEntry, 0, len(fileNames))
	storageKeys := make([]string, 0, len(fileNames))

	for _, name := range fileNames {
		if name == "" {
			continue
		}
		fileRow, lookupErr := s.queries.GetFileByOwnerAndName(ctx, sqlc.GetFileByOwnerAndNameParams{
			OwnerID:  userID,
			FileName: name,
		})
		if lookupErr != nil {
			logger.FromContext(ctx).Warnw("resolving file from DB", "file", name, "error", lookupErr)
			failed = append(failed, name)
			continue
		}
		keys, keyErr := s.personalVersionStorageKeys(ctx, fileRow.ID, fileRow.StorageMapping)
		if keyErr != nil {
			failed = append(failed, name)
			continue
		}
		resolved = append(resolved, resolvedEntry{logicalName: name, objectKeys: keys})
		for _, key := range keys {
			storageKeys = append(storageKeys, key)
		}
	}

	failedKeys, deleteErr := s.storage.DeleteObjectsFromBucket(ctx, storageKeys, bucket)
	if deleteErr != nil {
		logger.FromContext(ctx).Warnw("issues bulk-deleting objects from storage (non-fatal)", "error", deleteErr)
	}
	if deleteErr != nil && len(failedKeys) == 0 {
		failedKeys = storageKeys
	}
	failedStorage := make(map[string]struct{}, len(failedKeys))
	for _, key := range failedKeys {
		failedStorage[key] = struct{}{}
	}

	for _, entry := range resolved {
		hasFailedStorage := false
		for _, key := range entry.objectKeys {
			if _, ok := failedStorage[key]; ok {
				hasFailedStorage = true
				break
			}
		}
		if hasFailedStorage {
			failed = append(failed, entry.logicalName)
			continue
		}
		if dbErr := s.queries.DeleteFileByNameAndId(ctx, sqlc.DeleteFileByNameAndIdParams{
			OwnerID:  userID,
			FileName: entry.logicalName,
		}); dbErr != nil {
			logger.FromContext(ctx).Warnw("deleting file from DB", "file", entry.logicalName, "error", dbErr)
			failed = append(failed, entry.logicalName)
			continue
		}
		deleted = append(deleted, entry.logicalName)
	}
	return deleted, failed, nil
}

func (s *fileService) DeleteFolder(ctx context.Context, userID uuid.UUID, folderPath string, recursive bool) (int, error) {
	filesByOwner, err := s.queries.GetFilesByOwner(ctx, userID)
	if err != nil {
		return 0, err
	}

	prefix := folderPrefix(folderPath)
	toDelete := make([]sqlc.File, 0)
	for _, f := range filesByOwner {
		if strings.HasPrefix(f.FileName, prefix) {
			toDelete = append(toDelete, f)
		}
	}

	if len(toDelete) > 0 && !recursive {
		return 0, ErrRecursiveRequired
	}

	bucket, err := resolveUserBucketName(ctx, s.queries, s.storage.GetBucketBaseName(), userID)
	if err != nil {
		return 0, fmt.Errorf("resolving bucket: %w", err)
	}

	count := 0
	for _, f := range toDelete {
		keys, keyErr := s.personalVersionStorageKeys(ctx, f.ID, f.StorageMapping)
		if keyErr != nil {
			return count, keyErr
		}
		if err := s.deletePersonalVersionObjects(ctx, bucket, keys); err != nil {
			return count, fmt.Errorf("deleting object %q from storage: %w", f.FileName, err)
		}
		if err := s.queries.DeleteFileByNameAndId(ctx, sqlc.DeleteFileByNameAndIdParams{
			OwnerID:  userID,
			FileName: f.FileName,
		}); err != nil {
			return count, fmt.Errorf("deleting file %q from DB: %w", f.FileName, err)
		}
		count++
	}
	return count, nil
}

func (s *fileService) personalVersionStorageKeys(ctx context.Context, fileID int32, currentMapping uuid.UUID) ([]string, error) {
	keys, err := s.queries.ListPersonalFileVersionStorageKeys(ctx, sql.NullInt32{Int32: fileID, Valid: true})
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		// Compatibility for a file created before the version table was backfilled.
		keys = []string{currentMapping.String()}
	}
	return keys, nil
}

func (s *fileService) deletePersonalVersionObjects(ctx context.Context, bucket string, keys []string) error {
	for _, key := range keys {
		if err := s.storage.DeleteObjectFromBucket(ctx, key, bucket); err != nil {
			return err
		}
	}
	return nil
}

func (s *fileService) MoveFile(ctx context.Context, userID uuid.UUID, source, destination string) error {
	sourceFile, err := s.queries.GetFileByOwnerAndName(ctx, sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  userID,
		FileName: source,
	})
	if err != nil {
		return err
	}
	return s.queries.UpdateFileNameByID(ctx, sqlc.UpdateFileNameByIDParams{
		FileName: destination,
		ID:       sourceFile.ID,
	})
}

func (s *fileService) MoveFolder(ctx context.Context, userID uuid.UUID, source, destination string) (int, error) {
	filesByOwner, err := s.queries.GetFilesByOwner(ctx, userID)
	if err != nil {
		return 0, err
	}

	sourcePrefix := folderPrefix(source)
	toMove := make([]sqlc.File, 0)
	for _, f := range filesByOwner {
		if strings.HasPrefix(f.FileName, sourcePrefix) {
			toMove = append(toMove, f)
		}
	}

	if len(toMove) == 0 {
		return 0, sql.ErrNoRows
	}

	moved := 0
	for _, f := range toMove {
		relative := strings.TrimPrefix(f.FileName, sourcePrefix)
		newPath := destination + "/" + relative
		if err := s.queries.UpdateFileNameByID(ctx, sqlc.UpdateFileNameByIDParams{
			FileName: newPath,
			ID:       f.ID,
		}); err != nil {
			return moved, fmt.Errorf("renaming file %q: %w", f.FileName, err)
		}
		moved++
	}
	return moved, nil
}

func (s *fileService) GetNote(ctx context.Context, userID uuid.UUID, checksum, fileName string) (string, error) {
	fileID, err := s.findOwnedFileIDByChecksum(ctx, userID, checksum, fileName)
	if err != nil {
		return "", err
	}
	note, err := s.queries.GetNoteForFileById(ctx, sqlc.GetNoteForFileByIdParams{
		UserID: userID,
		FileID: sql.NullInt32{Valid: true, Int32: fileID},
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return note.Content, nil
}

func (s *fileService) UpsertNote(ctx context.Context, userID uuid.UUID, checksum, fileName, content string) (string, error) {
	sanitized := s.sanitizer.Sanitize(content)
	if utf8.RuneCountInString(sanitized) > 500 {
		return "", ErrNoteTooLong
	}
	fileID, err := s.findOwnedFileIDByChecksum(ctx, userID, checksum, fileName)
	if err != nil {
		return "", err
	}
	if _, err := s.queries.UpdateNoteForFile(ctx, sqlc.UpdateNoteForFileParams{
		UserID:  userID,
		FileID:  sql.NullInt32{Valid: true, Int32: fileID},
		Content: sanitized,
	}); err != nil {
		return "", err
	}
	return sanitized, nil
}

func (s *fileService) findOwnedFileIDByChecksum(ctx context.Context, userID uuid.UUID, checksum, fileName string) (int32, error) {
	file, err := s.queries.GetFileByOwnerAndName(ctx, sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  userID,
		FileName: fileName,
	})
	if err != nil {
		return 0, err
	}
	if file.Md5Checksum != checksum {
		return 0, sql.ErrNoRows
	}
	return file.ID, nil
}

// resolveUserBucketName resolves the stored bucket name for a user, falling back
// to constructing it from the base name and users.id.
func resolveUserBucketName(ctx context.Context, queries sqlc.Querier, baseBucketName string, userID uuid.UUID) (string, error) {
	stored, err := queries.GetUserBucketById(ctx, userID)
	if err != nil {
		return "", err
	}
	if stored.Valid && strings.TrimSpace(stored.String) != "" {
		return strings.TrimSpace(stored.String), nil
	}
	return pkg.GetUserBucketName(baseBucketName, userID.String()), nil
}

func relativeToPath(fullPath, currentPath string) (string, bool) {
	if currentPath == "" {
		return fullPath, true
	}
	prefix := currentPath + "/"
	if strings.HasPrefix(fullPath, prefix) {
		return strings.TrimPrefix(fullPath, prefix), true
	}
	return "", false
}

func folderPrefix(path string) string {
	if path == "" {
		return ""
	}
	return path + "/"
}

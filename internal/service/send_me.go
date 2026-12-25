package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/google/uuid"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/operation"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

const (
	maxSendMeDestinationFolderLength = 1024
	maxSendMeFileNameLength          = 255
)

type SendMeFileTooLargeError struct {
	MaxFileSizeBytes int64
}

func (e *SendMeFileTooLargeError) Error() string {
	return ErrSendMeLinkFileTooLarge.Error()
}

func (e *SendMeFileTooLargeError) Unwrap() error {
	return ErrSendMeLinkFileTooLarge
}

type SendMeLinkCreateInput struct {
	WorkspaceID       uuid.UUID
	ActorID           uuid.UUID
	ActorEmail        string
	DestinationFolder string
	Duration          string
}

type SendMeLinkResult struct {
	ID                uuid.UUID  `json:"id"`
	WorkspaceID       uuid.UUID  `json:"workspace_id"`
	CreatedBy         uuid.UUID  `json:"created_by"`
	CreatedByEmail    string     `json:"created_by_email"`
	DestinationFolder string     `json:"destination_folder"`
	SharingToken      string     `json:"sharing_token"`
	SharingLink       string     `json:"sharing_link"`
	Status            string     `json:"status"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty" extensions:"x-nullable"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty" extensions:"x-nullable"`
	CreatedAt         time.Time  `json:"created_at"`
	UploadCount       int64      `json:"upload_count"`
	LastUploadedAt    *time.Time `json:"last_uploaded_at,omitempty" extensions:"x-nullable"`
}

type SendMeLinkUploadResult struct {
	ID              uuid.UUID `json:"id"`
	LinkID          uuid.UUID `json:"link_id"`
	FileName        string    `json:"file_name"`
	Size            int64     `json:"size"`
	UploadedAt      time.Time `json:"uploaded_at"`
	WorkspaceFileID string    `json:"workspace_file_id,omitempty"`
	FileVersionID   string    `json:"file_version_id,omitempty"`
}

type SendMePublicInfo struct {
	Status            string     `json:"status"`
	DestinationFolder string     `json:"destination_folder"`
	WorkspaceName     string     `json:"workspace_name"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty" extensions:"x-nullable"`
	MaxFileSizeBytes  int64      `json:"max_file_size_bytes"`
}

type SendMeUploadInitInput struct {
	FileName    string
	ContentType string
	Size        int64
}

type SendMeService interface {
	CreateSendMeLink(ctx context.Context, input SendMeLinkCreateInput) (*SendMeLinkResult, error)
	ListSendMeLinks(ctx context.Context, workspaceID, actorID uuid.UUID) ([]SendMeLinkResult, error)
	RevokeSendMeLink(ctx context.Context, workspaceID, linkID, actorID uuid.UUID) (*SendMeLinkResult, error)
	ListSendMeLinkUploads(ctx context.Context, workspaceID, linkID, actorID uuid.UUID) ([]SendMeLinkUploadResult, error)
	GetPublicSendMeInfo(ctx context.Context, token string) (*SendMePublicInfo, error)

	InitSendMeUpload(ctx context.Context, token string, input SendMeUploadInitInput) (*filedata.CreateUploadIdResponse, error)
	UploadSendMePart(ctx context.Context, token, uploadID string, partNumber int32, body io.ReadCloser, size int64) (*filedata.UploadPartResult, error)
	CompleteSendMeUpload(ctx context.Context, token, uploadID string) (*filedata.CompleteUploadResult, error)
	AbortSendMeUpload(ctx context.Context, token, uploadID string) (*filedata.AbortUploadResult, error)
}

type sendMeService struct {
	log              *zap.SugaredLogger
	queries          sqlc.Querier
	repository       repo.Repository
	storage          storagetypes.ObjectStorage
	backendEndpoint  string
	frontendEndpoint string
	operations       *VersionOperationRecorder
}

func NewSendMeService(
	log *zap.SugaredLogger,
	queries sqlc.Querier,
	repository repo.Repository,
	storage storagetypes.ObjectStorage,
	backendEndpoint, frontendEndpoint string,
	operations *VersionOperationRecorder,
) SendMeService {
	return &sendMeService{
		log:              log,
		queries:          queries,
		repository:       repository,
		storage:          storage,
		backendEndpoint:  backendEndpoint,
		frontendEndpoint: frontendEndpoint,
		operations:       operations,
	}
}

func (s *sendMeService) baseURL() string {
	if s.frontendEndpoint != "" {
		return strings.TrimRight(s.frontendEndpoint, "/")
	}
	return strings.TrimRight(s.backendEndpoint, "/")
}

func (s *sendMeService) sendMeLink(token string) string {
	return fmt.Sprintf("%s/send/%s", s.baseURL(), token)
}

func validateSendMeDestinationFolder(folder string) (string, error) {
	if folder == "" {
		folder = "/"
	}
	if !utf8.ValidString(folder) || len(folder) > maxSendMeDestinationFolderLength {
		return "", ErrSendMeLinkInvalidDestinationFolder
	}
	if strings.ContainsRune(folder, '\x00') || !strings.HasPrefix(folder, "/") {
		return "", ErrSendMeLinkInvalidDestinationFolder
	}
	if folder == "/" {
		return folder, nil
	}
	if strings.HasSuffix(folder, "/") {
		return "", ErrSendMeLinkInvalidDestinationFolder
	}
	for _, segment := range strings.Split(folder[1:], "/") {
		if segment == "" || segment == "." || segment == ".." {
			return "", ErrSendMeLinkInvalidDestinationFolder
		}
		for _, r := range segment {
			if r < 0x20 || r == 0x7f {
				return "", ErrSendMeLinkInvalidDestinationFolder
			}
		}
	}
	return folder, nil
}

func validateSendMeFileName(fileName string) error {
	if !utf8.ValidString(fileName) || fileName == "" || len(fileName) > maxSendMeFileNameLength {
		return ErrSendMeLinkInvalidFileName
	}
	if strings.TrimSpace(fileName) == "" || fileName == "." || fileName == ".." {
		return ErrSendMeLinkInvalidFileName
	}
	if strings.ContainsAny(fileName, "/\\\x00") {
		return ErrSendMeLinkInvalidFileName
	}
	return nil
}

func sendMeLinkStatus(revokedAt, expiresAt sql.NullTime, now time.Time) string {
	if revokedAt.Valid {
		return "revoked"
	}
	if expiresAt.Valid && !expiresAt.Time.After(now) {
		return "expired"
	}
	return "active"
}

func nullTimePointer(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time
	return &t
}

func (s *sendMeService) makeLinkResult(
	id, workspaceID, createdBy uuid.UUID,
	destinationFolder, sharingToken string,
	expiresAt, revokedAt sql.NullTime,
	createdAt time.Time,
	creatorEmail string,
	uploadCount int64,
	lastUploadedAt time.Time,
	now time.Time,
) SendMeLinkResult {
	result := SendMeLinkResult{
		ID:                id,
		WorkspaceID:       workspaceID,
		CreatedBy:         createdBy,
		CreatedByEmail:    creatorEmail,
		DestinationFolder: destinationFolder,
		SharingToken:      sharingToken,
		SharingLink:       s.sendMeLink(sharingToken),
		Status:            sendMeLinkStatus(revokedAt, expiresAt, now),
		ExpiresAt:         nullTimePointer(expiresAt),
		RevokedAt:         nullTimePointer(revokedAt),
		CreatedAt:         createdAt,
		UploadCount:       uploadCount,
	}
	if uploadCount > 0 {
		t := lastUploadedAt
		result.LastUploadedAt = &t
	}
	return result
}

func (s *sendMeService) requireSharePermission(ctx context.Context, workspaceID, actorID uuid.UUID) error {
	canShare, err := s.queries.GetWorkspaceSharePermission(ctx, sqlc.GetWorkspaceSharePermissionParams{
		WorkspaceID: workspaceID,
		UserID:      actorID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWsForbidden
		}
		return err
	}
	if !canShare {
		return ErrWsForbidden
	}
	return nil
}

func (s *sendMeService) CreateSendMeLink(ctx context.Context, input SendMeLinkCreateInput) (*SendMeLinkResult, error) {
	destinationFolder, err := validateSendMeDestinationFolder(input.DestinationFolder)
	if err != nil {
		return nil, err
	}

	var expiresAt sql.NullTime
	if strings.TrimSpace(input.Duration) != "" {
		duration, durationErr := pkg.CustomParseDuration(input.Duration)
		if durationErr != nil || duration <= 0 {
			return nil, ErrSendMeLinkInvalidDuration
		}
		expiresAt = sql.NullTime{Time: time.Now().Add(duration), Valid: true}
	}

	if err := s.requireSharePermission(ctx, input.WorkspaceID, input.ActorID); err != nil {
		return nil, err
	}

	token, err := pkg.RandToken(32)
	if err != nil {
		return nil, fmt.Errorf("generating send-me link token: %w", err)
	}

	row, err := s.queries.CreateSendMeLink(ctx, sqlc.CreateSendMeLinkParams{
		WorkspaceID:       input.WorkspaceID,
		CreatedBy:         input.ActorID,
		DestinationFolder: destinationFolder,
		SharingToken:      token,
		ExpiresAt:         expiresAt,
	})
	if err != nil {
		return nil, fmt.Errorf("creating send-me link: %w", err)
	}

	result := s.makeLinkResult(
		row.ID, row.WorkspaceID, row.CreatedBy, row.DestinationFolder, row.SharingToken,
		row.ExpiresAt, row.RevokedAt, row.CreatedAt, input.ActorEmail, 0, time.Time{}, time.Now(),
	)
	return &result, nil
}

func (s *sendMeService) ListSendMeLinks(ctx context.Context, workspaceID, actorID uuid.UUID) ([]SendMeLinkResult, error) {
	if err := s.requireSharePermission(ctx, workspaceID, actorID); err != nil {
		return nil, err
	}
	rows, err := s.queries.ListSendMeLinks(ctx, sqlc.ListSendMeLinksParams{
		WorkspaceID: workspaceID,
		ActorID:     actorID,
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	results := make([]SendMeLinkResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, s.makeLinkResult(
			row.ID, row.WorkspaceID, row.CreatedBy, row.DestinationFolder, row.SharingToken,
			row.ExpiresAt, row.RevokedAt, row.CreatedAt, row.CreatorEmail, row.UploadCount,
			row.LastUploadedAt, now,
		))
	}
	return results, nil
}

func (s *sendMeService) RevokeSendMeLink(ctx context.Context, workspaceID, linkID, actorID uuid.UUID) (*SendMeLinkResult, error) {
	if err := s.requireSharePermission(ctx, workspaceID, actorID); err != nil {
		return nil, err
	}
	_, err := s.queries.RevokeSendMeLink(ctx, sqlc.RevokeSendMeLinkParams{
		ActorID:     uuid.NullUUID{UUID: actorID, Valid: true},
		LinkID:      linkID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSendMeLinkNotFound
		}
		return nil, err
	}

	row, err := s.queries.GetSendMeLinkByID(ctx, sqlc.GetSendMeLinkByIDParams{
		ID:          linkID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSendMeLinkNotFound
		}
		return nil, err
	}
	result := s.makeLinkResult(
		row.ID, row.WorkspaceID, row.CreatedBy, row.DestinationFolder, row.SharingToken,
		row.ExpiresAt, row.RevokedAt, row.CreatedAt, row.CreatorEmail, row.UploadCount,
		row.LastUploadedAt, time.Now(),
	)
	return &result, nil
}

func (s *sendMeService) ListSendMeLinkUploads(ctx context.Context, workspaceID, linkID, actorID uuid.UUID) ([]SendMeLinkUploadResult, error) {
	if err := s.requireSharePermission(ctx, workspaceID, actorID); err != nil {
		return nil, err
	}
	if _, err := s.queries.GetSendMeLinkByID(ctx, sqlc.GetSendMeLinkByIDParams{
		ID:          linkID,
		WorkspaceID: workspaceID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSendMeLinkNotFound
		}
		return nil, err
	}

	rows, err := s.queries.ListSendMeLinkUploads(ctx, linkID)
	if err != nil {
		return nil, err
	}
	results := make([]SendMeLinkUploadResult, 0, len(rows))
	for _, row := range rows {
		item := SendMeLinkUploadResult{
			ID:         row.ID,
			LinkID:     row.LinkID,
			FileName:   row.FileName,
			Size:       row.Size,
			UploadedAt: row.UploadedAt,
		}
		if row.WorkspaceFileID.Valid {
			item.WorkspaceFileID = row.WorkspaceFileID.UUID.String()
		}
		if row.FileVersionID.Valid {
			item.FileVersionID = row.FileVersionID.UUID.String()
		}
		results = append(results, item)
	}
	return results, nil
}

func (s *sendMeService) GetPublicSendMeInfo(ctx context.Context, token string) (*SendMePublicInfo, error) {
	link, err := s.lookupSendMeLinkByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	info := &SendMePublicInfo{
		Status:            sendMeLinkStatus(link.RevokedAt, link.ExpiresAt, time.Now()),
		DestinationFolder: link.DestinationFolder,
		WorkspaceName:     link.WorkspaceName,
		ExpiresAt:         nullTimePointer(link.ExpiresAt),
		MaxFileSizeBytes:  link.MaxFileSizeBytes,
	}
	return info, nil
}

func (s *sendMeService) lookupSendMeLinkByToken(ctx context.Context, token string) (sqlc.GetSendMeLinkByTokenRow, error) {
	if strings.TrimSpace(token) == "" {
		return sqlc.GetSendMeLinkByTokenRow{}, ErrSendMeLinkNotFound
	}
	link, err := s.queries.GetSendMeLinkByToken(ctx, token)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlc.GetSendMeLinkByTokenRow{}, ErrSendMeLinkNotFound
		}
		return sqlc.GetSendMeLinkByTokenRow{}, err
	}
	return link, nil
}

func (s *sendMeService) resolveActiveSendMeLink(ctx context.Context, token string) (sqlc.GetSendMeLinkByTokenRow, error) {
	link, err := s.lookupSendMeLinkByToken(ctx, token)
	if err != nil {
		return sqlc.GetSendMeLinkByTokenRow{}, err
	}
	if link.RevokedAt.Valid {
		return sqlc.GetSendMeLinkByTokenRow{}, ErrSendMeLinkRevoked
	}
	if link.ExpiresAt.Valid && !link.ExpiresAt.Time.After(time.Now()) {
		return sqlc.GetSendMeLinkByTokenRow{}, ErrSendMeLinkExpired
	}
	return link, nil
}

func (s *sendMeService) getSendMeUpload(ctx context.Context, link sqlc.GetSendMeLinkByTokenRow, uploadID string) (sqlc.FileUpload, error) {
	id, err := uuid.Parse(strings.TrimSpace(uploadID))
	if err != nil {
		return sqlc.FileUpload{}, ErrSendMeLinkUploadNotFound
	}
	session, err := s.queries.GetSendMeUploadSession(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlc.FileUpload{}, ErrSendMeLinkUploadNotFound
		}
		return sqlc.FileUpload{}, err
	}
	if session.LinkID != link.ID {
		return sqlc.FileUpload{}, ErrSendMeLinkUploadNotFound
	}
	upload, err := s.queries.GetFileUploadById(ctx, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sqlc.FileUpload{}, ErrSendMeLinkUploadNotFound
		}
		return sqlc.FileUpload{}, err
	}
	if !upload.WorkspaceID.Valid || upload.WorkspaceID.UUID != link.WorkspaceID {
		return sqlc.FileUpload{}, ErrSendMeLinkUploadNotFound
	}
	return upload, nil
}

func (s *sendMeService) InitSendMeUpload(ctx context.Context, token string, input SendMeUploadInitInput) (*filedata.CreateUploadIdResponse, error) {
	link, err := s.resolveActiveSendMeLink(ctx, token)
	if err != nil {
		return nil, err
	}
	if input.Size <= 0 {
		return nil, ErrSendMeLinkInvalidFileSize
	}
	if err := validateSendMeFileName(input.FileName); err != nil {
		return nil, err
	}
	if link.MaxFileSizeBytes > 0 && input.Size > link.MaxFileSizeBytes {
		return nil, &SendMeFileTooLargeError{MaxFileSizeBytes: link.MaxFileSizeBytes}
	}

	_, existingErr := s.queries.GetWorkspaceFileByName(ctx, sqlc.GetWorkspaceFileByNameParams{
		WorkspaceID: link.WorkspaceID,
		Path:        link.DestinationFolder,
		FileName:    input.FileName,
	})
	if existingErr != nil && !errors.Is(existingErr, sql.ErrNoRows) {
		return nil, existingErr
	}
	incomingFiles := int64(1)
	if existingErr == nil {
		incomingFiles = 0
	}
	quota, err := s.queries.CheckWorkspaceResourceQuota(ctx, sqlc.CheckWorkspaceResourceQuotaParams{
		ID:            link.WorkspaceID,
		IncomingFiles: incomingFiles,
		IncomingBytes: input.Size,
	})
	if err != nil {
		return nil, fmt.Errorf("checking workspace resource quota: %w", err)
	}
	if quota.FilesExceeded {
		return nil, ErrWorkspaceFileQuotaExceeded
	}
	if quota.StorageExceeded {
		return nil, ErrWorkspaceStorageQuotaExceeded
	}

	bucket := s.storage.GetBucketBaseName()
	storageMapping := uuid.New()
	objectKey := workspaceUploadObjectKey(link.WorkspaceID, storageMapping)
	storageUploadID, err := s.storage.CreateMultipartUpload(ctx, bucket, objectKey, input.ContentType)
	if err != nil {
		logger.FromContext(ctx).Errorw("error creating send-me file upload ID", "workspace_id", link.WorkspaceID, "error", err)
		return nil, err
	}
	if storageUploadID == nil || strings.TrimSpace(*storageUploadID) == "" {
		return nil, fmt.Errorf("%w: storage backend returned empty upload id", storagetypes.ErrUploadFailed)
	}

	upload, err := s.queries.CreateFileUpload(ctx, sqlc.CreateFileUploadParams{
		OwnerID:         link.CreatedBy,
		WorkspaceID:     uuid.NullUUID{UUID: link.WorkspaceID, Valid: true},
		Path:            link.DestinationFolder,
		StorageBackend:  "s3",
		StorageUploadID: sql.NullString{Valid: true, String: *storageUploadID},
		StorageMapping:  storageMapping,
		FileName:        input.FileName,
		FileType:        sql.NullString{Valid: strings.TrimSpace(input.ContentType) != "", String: input.ContentType},
		ExpectedSize:    input.Size,
		Status:          "uploading",
	})
	if err != nil {
		logger.FromContext(ctx).Errorw("error creating send-me multipart upload", "workspace_id", link.WorkspaceID, "error", err)
		if abortErr := s.storage.AbortMultipartUpload(ctx, bucket, objectKey, *storageUploadID); abortErr != nil {
			logger.FromContext(ctx).Warnw("error aborting send-me multipart upload after DB failure", "workspace_id", link.WorkspaceID, "error", abortErr)
		}
		return nil, err
	}

	if _, err := s.queries.CreateSendMeUploadSession(ctx, sqlc.CreateSendMeUploadSessionParams{
		UploadID: upload.ID,
		LinkID:   link.ID,
	}); err != nil {
		if abortErr := s.storage.AbortMultipartUpload(ctx, bucket, objectKey, *storageUploadID); abortErr != nil {
			logger.FromContext(ctx).Warnw("error aborting send-me multipart upload after session failure", "workspace_id", link.WorkspaceID, "error", abortErr)
		}
		if _, failErr := s.queries.FailFileUpload(ctx, upload.ID); failErr != nil {
			logger.FromContext(ctx).Warnw("error failing send-me upload after session failure", "upload_id", upload.ID, "error", failErr)
		}
		return nil, fmt.Errorf("binding send-me upload session: %w", err)
	}

	return &filedata.CreateUploadIdResponse{
		UploadId:  upload.ID.String(),
		ChunkSize: pkg.OptimalChunkSize(input.Size),
	}, nil
}

func (s *sendMeService) UploadSendMePart(ctx context.Context, token, uploadID string, partNumber int32, body io.ReadCloser, size int64) (*filedata.UploadPartResult, error) {
	if body != nil {
		defer body.Close()
	}
	link, err := s.resolveActiveSendMeLink(ctx, token)
	if err != nil {
		return nil, err
	}
	if partNumber <= 0 {
		return nil, ErrSendMeLinkInvalidPartNumber
	}
	if size <= 0 {
		return nil, ErrSendMeLinkInvalidPartSize
	}
	upload, err := s.getSendMeUpload(ctx, link, uploadID)
	if err != nil {
		return nil, err
	}
	if upload.Status != "uploading" {
		return nil, ErrMultipartUploadClosed
	}
	if !upload.StorageUploadID.Valid || strings.TrimSpace(upload.StorageUploadID.String) == "" {
		return nil, fmt.Errorf("%w: missing storage upload id", storagetypes.ErrUploadFailed)
	}

	bucket := s.storage.GetBucketBaseName()
	uploadPartResult, err := s.storage.UploadPart(
		ctx,
		bucket,
		workspaceUploadObjectKey(link.WorkspaceID, upload.StorageMapping),
		upload.StorageUploadID.String,
		partNumber,
		body,
		size,
	)
	if err != nil {
		s.log.Errorw("error uploading send-me chunk", "upload_id", upload.ID, "err", err)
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
		return nil, err
	}
	return &filedata.UploadPartResult{
		PartNumber:      uploadPartResult.PartNumber,
		Size:            uploadPartResult.Size,
		StorageMetadata: uploadPartResult.StorageMetadata,
	}, nil
}

func (s *sendMeService) CompleteSendMeUpload(ctx context.Context, token, uploadID string) (*filedata.CompleteUploadResult, error) {
	link, err := s.resolveActiveSendMeLink(ctx, token)
	if err != nil {
		return nil, err
	}

	upload, err := s.getSendMeUpload(ctx, link, uploadID)
	if err != nil {
		return nil, err
	}
	if upload.Status == "completed" {
		return s.completedSendMeUploadResult(ctx, link.WorkspaceID, upload)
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

	bucket := s.storage.GetBucketBaseName()
	if s.repository == nil {
		return nil, fmt.Errorf("multipart completion requires repository transaction support")
	}
	completed, err := s.storage.CompleteMultipartUpload(
		ctx,
		bucket,
		workspaceUploadObjectKey(link.WorkspaceID, upload.StorageMapping),
		upload.StorageUploadID.String,
		parts,
	)
	if err != nil {
		s.log.Errorw("error completing send-me multipart upload", "upload_id", upload.ID, "err", err)
		return nil, err
	}
	if completed == nil {
		return nil, fmt.Errorf("%w: storage backend returned empty completion result", storagetypes.ErrUploadFailed)
	}
	checksum := strings.TrimSpace(completed.ETag)
	if checksum == "" {
		checksum = workspaceUploadObjectKey(link.WorkspaceID, upload.StorageMapping)
	}

	tx, err := s.repository.BeginTx(ctx, nil)
	if err != nil {
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "begin tx failure")
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	txq := s.repository.Queries().WithTx(tx)
	if _, err := txq.LockWorkspace(ctx, link.WorkspaceID); err != nil {
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "quota lock failure")
		return nil, err
	}
	existingFile, err := txq.LockWorkspaceFileByName(ctx, sqlc.LockWorkspaceFileByNameParams{
		WorkspaceID: link.WorkspaceID,
		Path:        wsNormPath(upload.Path),
		FileName:    upload.FileName,
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "file lock failure")
		return nil, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		existingFile = sqlc.WorkspaceFile{}
	}
	incomingFiles := int64(1)
	if existingFile.ID != uuid.Nil {
		incomingFiles = 0
	}
	quota, err := txq.CheckWorkspaceResourceQuota(ctx, sqlc.CheckWorkspaceResourceQuotaParams{
		ID:            link.WorkspaceID,
		IncomingFiles: incomingFiles,
		IncomingBytes: uploadedSize,
	})
	if err != nil {
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "quota check failure")
		return nil, err
	}
	canDeleteCandidateAny := false
	if quota.StorageExceeded {
		role, err := txq.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
			WorkspaceID: link.WorkspaceID,
			UserID:      upload.OwnerID,
		})
		if err != nil {
			s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "workspace role lookup failure")
			return nil, err
		}
		if !wsCanWrite(role) {
			s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "workspace role revoked")
			return nil, ErrWsForbidden
		}
		canDeleteCandidateAny = wsCanAdmin(role)
	}
	if err := workspaceUploadQuotaError(
		ctx, txq, link.WorkspaceID, quota, uploadedSize, nil, upload.OwnerID, canDeleteCandidateAny,
	); err != nil {
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "quota exceeded")
		return nil, err
	}

	file, err := publishWorkspaceFileVersion(
		ctx,
		txq,
		existingFile,
		link.WorkspaceID,
		upload.OwnerID,
		upload.FileName,
		wsNormPath(upload.Path),
		upload.FileType,
		uploadedSize,
		checksum,
		upload.StorageMapping,
	)
	if err != nil {
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "file insert failure")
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
			if refreshErr == nil && refreshed.WorkspaceID.Valid && refreshed.WorkspaceID.UUID == link.WorkspaceID {
				switch refreshed.Status {
				case "completed":
					result, resultErr := s.completedSendMeUploadResult(ctx, link.WorkspaceID, refreshed)
					if resultErr == nil {
						return result, nil
					}
				case "aborted", "failed":
					s.cleanupCompletedSendMeMultipartObject(ctx, link.WorkspaceID, upload, bucket, "upload completion closed")
					return nil, ErrMultipartUploadClosed
				}
			}
			s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "upload completion closed")
			return nil, ErrMultipartUploadClosed
		}
		_ = tx.Rollback()
		committed = true
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "upload completion update failure")
		return nil, err
	}

	if _, err := txq.InsertSendMeLinkUpload(ctx, sqlc.InsertSendMeLinkUploadParams{
		LinkID:          link.ID,
		WorkspaceFileID: uuid.NullUUID{UUID: file.ID, Valid: true},
		FileUploadID:    uuid.NullUUID{UUID: upload.ID, Valid: true},
		FileVersionID:   uuid.NullUUID{UUID: upload.StorageMapping, Valid: true},
		FileName:        upload.FileName,
		Size:            uploadedSize,
	}); err != nil {
		_ = tx.Rollback()
		committed = true
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "upload history insert failure")
		return nil, err
	}

	if s.operations != nil {
		resultVersion, versionErr := txq.GetWorkspaceFileVersionByID(ctx, upload.StorageMapping)
		if versionErr != nil {
			_ = tx.Rollback()
			committed = true
			s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "result version lookup failure")
			return nil, versionErr
		}
		if err := s.operations.Record(ctx, txq, VersionOperationInput{
			Actor:         &operation.Actor{Kind: operation.ActorWorker, ID: "send_me_link"},
			Action:        VersionActionUploadComplete,
			Target:        VersionOperationTarget{WorkspaceID: &link.WorkspaceID, WorkspaceFileID: &file.ID},
			ResultVersion: VersionOperationVersion(resultVersion.ID, resultVersion.VersionNumber),
			Outcome:       VersionOutcomeSucceeded,
			Reason:        "upload_published",
			Source:        "send_me_link",
			Detail:        map[string]any{"link_id": link.ID.String(), "upload_id": upload.ID.String()},
		}); err != nil {
			_ = tx.Rollback()
			committed = true
			s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "upload operation record failure")
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		s.handleCompletedSendMeUploadFailure(ctx, link.WorkspaceID, upload, bucket, "commit failure")
		return nil, err
	}
	committed = true

	return &filedata.CompleteUploadResult{
		UploadId:    upload.ID.String(),
		FileName:    file.FileName,
		Md5Checksum: file.Md5Checksum.String,
		Size:        uploadedSize,
	}, nil
}

func (s *sendMeService) handleCompletedSendMeUploadFailure(ctx context.Context, workspaceID uuid.UUID, upload sqlc.FileUpload, bucket, reason string) {
	if _, err := s.queries.FailFileUpload(ctx, upload.ID); err != nil {
		logger.FromContext(ctx).Errorw("error marking send-me upload failed", "upload_id", upload.ID, "reason", reason, "error", err)
	}
	s.cleanupCompletedSendMeMultipartObject(ctx, workspaceID, upload, bucket, reason)
}

func (s *sendMeService) cleanupCompletedSendMeMultipartObject(ctx context.Context, workspaceID uuid.UUID, upload sqlc.FileUpload, bucket, reason string) {
	objectKey := workspaceUploadObjectKey(workspaceID, upload.StorageMapping)
	if delErr := s.storage.DeleteObjectFromBucket(ctx, objectKey, bucket); delErr != nil {
		logger.FromContext(ctx).Errorw("error deleting completed send-me multipart object after failure", "upload_id", upload.ID, "reason", reason, "object", objectKey, "error", delErr)
	}
}

func (s *sendMeService) completedSendMeUploadResult(ctx context.Context, workspaceID uuid.UUID, upload sqlc.FileUpload) (*filedata.CompleteUploadResult, error) {
	if upload.ResultVersionID.Valid {
		version, err := s.queries.GetWorkspaceFileVersionByID(ctx, upload.ResultVersionID.UUID)
		if err != nil {
			return nil, err
		}
		if !version.WorkspaceFileID.Valid {
			return nil, fmt.Errorf("published version is not a workspace version")
		}
		file, err := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
			ID:          version.WorkspaceFileID.UUID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			return nil, err
		}
		return &filedata.CompleteUploadResult{
			UploadId:    upload.ID.String(),
			FileName:    file.FileName,
			Md5Checksum: version.Checksum.String,
			Size:        version.Size,
		}, nil
	}

	file, err := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{
		ID:          upload.StorageMapping,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, err
	}
	return &filedata.CompleteUploadResult{
		UploadId:    upload.ID.String(),
		FileName:    file.FileName,
		Md5Checksum: file.Md5Checksum.String,
		Size:        file.Size,
	}, nil
}

func (s *sendMeService) AbortSendMeUpload(ctx context.Context, token, uploadID string) (*filedata.AbortUploadResult, error) {
	link, err := s.resolveActiveSendMeLink(ctx, token)
	if err != nil {
		return nil, err
	}
	upload, err := s.getSendMeUpload(ctx, link, uploadID)
	if err != nil {
		return nil, err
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

	bucket := s.storage.GetBucketBaseName()
	if err := s.storage.AbortMultipartUpload(
		ctx,
		bucket,
		workspaceUploadObjectKey(link.WorkspaceID, abortedUpload.StorageMapping),
		abortedUpload.StorageUploadID.String,
	); err != nil {
		_, _ = s.queries.FailFileUpload(ctx, abortedUpload.ID)
		return nil, err
	}
	if err := s.queries.DeleteFileUploadPartsByUploadID(ctx, abortedUpload.ID); err != nil {
		return nil, err
	}
	return uploadAbortResult(abortedUpload), nil
}

package service

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/microcosm-cc/bluemonday"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

type memoryMultipartFile struct{ *bytes.Reader }

func (memoryMultipartFile) Close() error { return nil }

type nonEmptyStringMatcher struct{}

func (nonEmptyStringMatcher) Match(value driver.Value) bool {
	text, ok := value.(string)
	return ok && strings.TrimSpace(text) != ""
}

type uuidCaptureMatcher struct {
	value driver.Value
}

func (m *uuidCaptureMatcher) Match(value driver.Value) bool {
	m.value = value
	return value != nil
}

func (m *uuidCaptureMatcher) UUID(t *testing.T) uuid.UUID {
	t.Helper()
	switch value := m.value.(type) {
	case uuid.UUID:
		return value
	case string:
		parsed, err := uuid.Parse(value)
		require.NoError(t, err)
		return parsed
	case []byte:
		parsed, err := uuid.Parse(string(value))
		require.NoError(t, err)
		return parsed
	default:
		t.Fatalf("unexpected captured value type %T", m.value)
		return uuid.Nil
	}
}

// newFileTestSvc creates a FileService backed by the given mocks.
func newFileTestSvc(q *mocks.MockQuerier, s *mocks.MockObjectStorage) FileService {
	return NewFileService(zap.NewNop().Sugar(), q, s, bluemonday.UGCPolicy(), nil)
}

func newFileTestSvcWithRepository(db *sql.DB, s *mocks.MockObjectStorage) FileService {
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	return NewFileService(zap.NewNop().Sugar(), repository.Queries(), s, bluemonday.UGCPolicy(), repository)
}

func fileVersionSQLRows(versionID uuid.UUID, fileID int32, versionNumber int32, storageKey string, size int64, checksum string, current bool, createdAt time.Time) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "personal_file_id", "workspace_file_id", "version_number", "storage_key",
		"size", "mime_type", "checksum", "created_by", "created_at", "source_version_id",
		"comment", "is_current",
	}).AddRow(
		versionID,
		sql.NullInt32{Int32: fileID, Valid: true},
		uuid.NullUUID{},
		versionNumber,
		storageKey,
		size,
		sql.NullString{String: "application/pdf", Valid: true},
		sql.NullString{String: checksum, Valid: checksum != ""},
		uuid.NullUUID{},
		createdAt,
		uuid.NullUUID{},
		sql.NullString{},
		current,
	)
}

func fileSQLRows(file sqlc.File) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "file_name", "file_type", "size", "md5_checksum", "private_download_token",
		"owner_id", "storage_mapping", "created_at",
		"version_retention_seconds", "retention_updated_by", "retention_updated_at",
	}).AddRow(
		file.ID,
		file.FileName,
		file.FileType,
		file.Size,
		file.Md5Checksum,
		file.PrivateDownloadToken,
		file.OwnerID,
		file.StorageMapping,
		file.CreatedAt,
		file.VersionRetentionSeconds,
		file.RetentionUpdatedBy,
		file.RetentionUpdatedAt,
	)
}

// --- GetFilesTree ----------------------------------------------------------

func TestFileService_GetFilesTree_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	files := []sqlc.GetFilesWithCurrentVersionsByOwnerRow{
		{
			FileName:             "doc.txt",
			FileType:             sql.NullString{Valid: true, String: "text/plain"},
			Size:                 sql.NullInt64{Valid: true, Int64: 512},
			Md5Checksum:          "abc123",
<<<<<<< Updated upstream
			CreatedAt:            time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC),
=======
>>>>>>> Stashed changes
			CurrentVersionNumber: 4,
		},
		{FileName: "imgs/photo.jpg", FileType: sql.NullString{Valid: true, String: "image/jpeg"}, Size: sql.NullInt64{Valid: true, Int64: 1024}, Md5Checksum: "def456", CurrentVersionNumber: 1},
	}

	q.EXPECT().GetFilesWithCurrentVersionsByOwner(gomock.Any(), ownerID).Return(files, nil)

	tree, err := svc.GetFilesTree(context.Background(), ownerID, "")

	require.NoError(t, err)
	assert.Equal(t, "", tree.Path)
	assert.Len(t, tree.Files, 1)
	assert.Equal(t, "doc.txt", tree.Files[0].Name)
<<<<<<< Updated upstream
	assert.Equal(t, "2026-12-25 12:00:00 +0000 UTC", tree.Files[0].CreatedAt)
=======
>>>>>>> Stashed changes
	assert.Equal(t, int32(4), tree.Files[0].CurrentVersionNumber)
	assert.Len(t, tree.Folders, 1)
	assert.Equal(t, "imgs", tree.Folders[0])
}

func TestFileService_GetFilesTree_SubPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	files := []sqlc.GetFilesWithCurrentVersionsByOwnerRow{
		{FileName: "imgs/photo.jpg"},
		{FileName: "imgs/sub/nested.jpg"},
		{FileName: "doc.txt"},
	}

	q.EXPECT().GetFilesWithCurrentVersionsByOwner(gomock.Any(), ownerID).Return(files, nil)

	tree, err := svc.GetFilesTree(context.Background(), ownerID, "imgs")

	require.NoError(t, err)
	assert.Equal(t, "imgs", tree.Path)
	assert.Len(t, tree.Files, 1)
	assert.Equal(t, "imgs/photo.jpg", tree.Files[0].Name)
	assert.Len(t, tree.Folders, 1)
	assert.Equal(t, "sub", tree.Folders[0])
}

func TestFileService_GetFilesTree_DBError(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	dbErr := errors.New("db unavailable")
	q.EXPECT().GetFilesWithCurrentVersionsByOwner(gomock.Any(), gomock.Any()).Return(nil, dbErr)

	_, err := svc.GetFilesTree(context.Background(), uuid.New(), "")
	assert.ErrorIs(t, err, dbErr)
}

func TestFileService_GetFilesTree_EmptyResult(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	q.EXPECT().GetFilesWithCurrentVersionsByOwner(gomock.Any(), gomock.Any()).Return(nil, nil)

	tree, err := svc.GetFilesTree(context.Background(), uuid.New(), "")
	require.NoError(t, err)
	assert.Empty(t, tree.Files)
	assert.Empty(t, tree.Folders)
}

// --- GetFolders -----------------------------------------------------------

func TestFileService_GetFolders_ReturnsUniqueSorted(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	files := []sqlc.File{
		{FileName: "z-folder/a.txt"},
		{FileName: "a-folder/b.txt"},
		{FileName: "a-folder/c.txt"},
		{FileName: "root.txt"},
	}
	q.EXPECT().GetFilesByOwner(gomock.Any(), ownerID).Return(files, nil)

	folders, err := svc.GetFolders(context.Background(), ownerID, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"a-folder", "z-folder"}, folders)
}

// --- UploadPart ----------------------------------------------------------

func TestFileService_UploadPart_StorageReturnsNilResult(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	uploadID := uuid.New()
	ownerID := uuid.New()
	storageMapping := uuid.New()
	const bucket = "fluxsend-internal-123"
	const storageUploadID = "multipart-upload-1"

	q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
		ID:              uploadID,
		OwnerID:         ownerID,
		StorageUploadID: sql.NullString{Valid: true, String: storageUploadID},
		StorageMapping:  storageMapping,
		Status:          "uploading",
	}, nil)
	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).Return(sql.NullString{Valid: true, String: bucket}, nil)
	stor.EXPECT().UploadPart(gomock.Any(), bucket, storageMapping.String(), storageUploadID, int32(1), gomock.Any(), int64(4)).Return(nil, nil)

	_, err := svc.UploadPart(context.Background(), uploadID.String(), ownerID, 1, io.NopCloser(strings.NewReader("part")), 4)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty part result")
}

func TestFileService_PrivateMultipart_RejectsNonOwner(t *testing.T) {
	uploadID := uuid.New()
	ownerID := uuid.New()
	callerID := uuid.New()

	tests := []struct {
		name string
		call func(FileService) error
	}{
		{
			name: "upload part",
			call: func(svc FileService) error {
				_, err := svc.UploadPart(context.Background(), uploadID.String(), callerID, 1, io.NopCloser(strings.NewReader("part")), 4)
				return err
			},
		},
		{
			name: "complete upload",
			call: func(svc FileService) error {
				_, err := svc.CompleteUpload(context.Background(), uploadID.String(), callerID)
				return err
			},
		},
		{
			name: "abort upload",
			call: func(svc FileService) error {
				_, err := svc.AbortUpload(context.Background(), uploadID.String(), callerID)
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			q := mocks.NewMockQuerier(ctrl)
			stor := mocks.NewMockObjectStorage(ctrl)
			svc := newFileTestSvc(q, stor)

			q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
				ID:      uploadID,
				OwnerID: ownerID,
				Status:  "uploading",
			}, nil)

			assert.ErrorIs(t, tt.call(svc), ErrAccessDenied)
		})
	}
}

func TestFileService_CompleteUpload_HappyPath(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
	})

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvcWithRepository(db, stor)

	uploadID := uuid.New()
	ownerID := uuid.New()
	storageMapping := uuid.New()
	partOneID := uuid.New()
	partTwoID := uuid.New()
	createdAt := time.Date(2026, 7, 26, 12, 0, 0, 0, time.UTC)

	partOneMetadata, err := json.Marshal(map[string]any{"etag": "etag-1"})
	require.NoError(t, err)
	partTwoMetadata, err := json.Marshal(map[string]any{"etag": "etag-2"})
	require.NoError(t, err)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, owner_id, storage_backend, storage_upload_id, storage_mapping, file_name, file_type, expected_size, uploaded_size, status, created_at, updated_at, workspace_id, path, result_version_id FROM file_uploads\nWHERE id = $1\nORDER BY id\nLIMIT 1\n")).
		WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "owner_id", "storage_backend", "storage_upload_id", "storage_mapping", "file_name", "file_type", "expected_size", "uploaded_size", "status", "created_at", "updated_at", "workspace_id", "path", "result_version_id"}).
			AddRow(uploadID, ownerID, "s3", "storage-upload-1", storageMapping, "docs/report.pdf", "application/pdf", int64(8), int64(0), "uploading", createdAt, createdAt, nil, "/", nil))

	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, upload_id, part_number, storage_metadata, size, created_at FROM file_upload_parts\nWHERE upload_id = $1\nORDER BY part_number\n")).
		WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "upload_id", "part_number", "storage_metadata", "size", "created_at"}).
			AddRow(partOneID, uploadID, int32(1), partOneMetadata, int64(4), createdAt).
			AddRow(partTwoID, uploadID, int32(2), partTwoMetadata, int64(4), createdAt))

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow("fluxsend-internal-123"))

	stor.EXPECT().CompleteMultipartUpload(gomock.Any(), "fluxsend-internal-123", storageMapping.String(), "storage-upload-1", gomock.Any()).
		DoAndReturn(func(_ context.Context, bucket string, key string, uploadIDArg string, parts []storagetypes.CompletedPart) (*storagetypes.CompleteMultipartUploadResult, error) {
			require.Len(t, parts, 2)
			assert.Equal(t, int32(1), parts[0].PartNumber)
			assert.Equal(t, "etag-1", parts[0].StorageMetadata["etag"])
			assert.Equal(t, int32(2), parts[1].PartNumber)
			assert.Equal(t, "etag-2", parts[1].StorageMetadata["etag"])
			return &storagetypes.CompleteMultipartUploadResult{ETag: "multipart-etag-2"}, nil
		})

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WithArgs(ownerID, int64(8), "docs/report.pdf").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("LockFileByOwnerAndName|FROM files").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO files (owner_id, file_name, file_type, size, md5_checksum, private_download_token, storage_mapping)\nVALUES ($1, $2, $3, $4, $5, $6, $7)\nRETURNING id, file_name, file_type, size, md5_checksum, private_download_token, owner_id, storage_mapping, created_at, version_retention_seconds, retention_updated_by, retention_updated_at\n")).
		WithArgs(ownerID, "docs/report.pdf", sql.NullString{Valid: true, String: "application/pdf"}, sql.NullInt64{Valid: true, Int64: 8}, "multipart-etag-2", nonEmptyStringMatcher{}, storageMapping).
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "file_type", "size", "md5_checksum", "private_download_token", "owner_id", "storage_mapping", "created_at", "version_retention_seconds", "retention_updated_by", "retention_updated_at"}).
			AddRow(int32(1), "docs/report.pdf", "application/pdf", int64(8), "multipart-etag-2", "private-token", ownerID, storageMapping, createdAt, nil, nil, nil))
	mock.ExpectQuery("INSERT INTO file_versions").
		WillReturnRows(fileVersionSQLRows(storageMapping, 1, 1, storageMapping.String(), 8, "multipart-etag-2", true, createdAt))
	mock.ExpectQuery(regexp.QuoteMeta("UPDATE file_uploads\nSET\n  status = 'completed',\n  uploaded_size = $2,\n  result_version_id = $3,\n  updated_at = now()\nWHERE id = $1\n  AND status = 'uploading'\nRETURNING id\n")).
		WithArgs(uploadID, int64(8), uuid.NullUUID{UUID: storageMapping, Valid: true}).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uploadID))
	mock.ExpectCommit()

	result, err := svc.CompleteUpload(context.Background(), uploadID.String(), ownerID)
	require.NoError(t, err)
	assert.Equal(t, uploadID.String(), result.UploadId)
	assert.Equal(t, "docs/report.pdf", result.FileName)
	assert.Equal(t, "multipart-etag-2", result.Md5Checksum)
	assert.Equal(t, int64(8), result.Size)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileService_CompleteUpload_RejectsQuotaAtCompletion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvcWithRepository(db, stor)

	uploadID := uuid.New()
	ownerID := uuid.New()
	storageMapping := uuid.New()
	createdAt := time.Now()
	metadata, err := json.Marshal(map[string]any{"etag": "etag-1"})
	require.NoError(t, err)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, owner_id, storage_backend, storage_upload_id, storage_mapping, file_name, file_type, expected_size, uploaded_size, status, created_at, updated_at, workspace_id, path, result_version_id FROM file_uploads\nWHERE id = $1\nORDER BY id\nLIMIT 1\n")).
		WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "owner_id", "storage_backend", "storage_upload_id", "storage_mapping", "file_name", "file_type", "expected_size", "uploaded_size", "status", "created_at", "updated_at", "workspace_id", "path", "result_version_id"}).
			AddRow(uploadID, ownerID, "s3", "storage-upload-1", storageMapping, "report.pdf", "application/pdf", int64(4), int64(0), "uploading", createdAt, createdAt, nil, "/", nil))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, upload_id, part_number, storage_metadata, size, created_at FROM file_upload_parts\nWHERE upload_id = $1\nORDER BY part_number\n")).
		WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "upload_id", "part_number", "storage_metadata", "size", "created_at"}).
			AddRow(uuid.New(), uploadID, int32(1), metadata, int64(4), createdAt))

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow("fluxsend-internal-123"))
	stor.EXPECT().CompleteMultipartUpload(gomock.Any(), "fluxsend-internal-123", storageMapping.String(), "storage-upload-1", gomock.Any()).
		Return(&storagetypes.CompleteMultipartUploadResult{ETag: "etag"}, nil)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WithArgs(ownerID, int64(4), "report.pdf").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(true, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("UPDATE file_uploads").
		WillReturnError(errors.New("cleanup marker"))
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), storageMapping.String(), "fluxsend-internal-123").Return(nil)
	mock.ExpectRollback()

	_, err = svc.CompleteUpload(context.Background(), uploadID.String(), ownerID)
	require.ErrorIs(t, err, ErrFileQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileService_Upload_RejectsQuota(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvcWithRepository(db, stor)

	ownerID := uuid.New()
	storageMapping := gomock.Any()

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow("fluxsend-internal-123"))
	stor.EXPECT().PutObject(gomock.Any(), "fluxsend-internal-123", storageMapping, gomock.Any(), int64(5), gomock.Any()).
		Return(&storagetypes.PutObjectResult{MD5: "md5", Size: 5, ContentType: "text/plain"}, nil)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WithArgs(ownerID, int64(5), "doc.txt").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(false, true, false, int64(0), int64(0), int64(0), int64(100)))
	mock.ExpectQuery("GetOldestRemovablePersonalFileVersion").
		WillReturnError(sql.ErrNoRows)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), storageMapping, "fluxsend-internal-123").Return(nil)
	mock.ExpectRollback()

	err = svc.Upload(context.Background(), &filedata.FileData{
		MultipartFile:  memoryMultipartFile{bytes.NewReader([]byte("hello"))},
		RequestHeaders: &multipart.FileHeader{Filename: "doc.txt", Size: 5},
		OwnerUserID:    ownerID,
	})
	require.ErrorIs(t, err, ErrStorageQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileService_Upload_CommitErrorRetainsObject(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvcWithRepository(db, stor)

	ownerID := uuid.New()
	commitErr := errors.New("commit outcome unknown")

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow("fluxsend-internal-123"))
	stor.EXPECT().PutObject(gomock.Any(), "fluxsend-internal-123", gomock.Any(), gomock.Any(), int64(5), gomock.Any()).
		Return(&storagetypes.PutObjectResult{MD5: "md5", Size: 5, ContentType: "text/plain"}, nil)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WithArgs(ownerID, int64(5), "doc.txt").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("LockFileByOwnerAndName").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO files")).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "file_name", "file_type", "size", "md5_checksum", "private_download_token",
			"owner_id", "storage_mapping", "created_at",
			"version_retention_seconds", "retention_updated_by", "retention_updated_at",
		}).AddRow(
			int32(1), "doc.txt", sql.NullString{Valid: true, String: "text/plain"}, sql.NullInt64{Valid: true, Int64: 5},
			"md5", sql.NullString{Valid: true, String: "token"}, ownerID, uuid.New(), time.Now(), nil, nil, nil,
		))
	mock.ExpectQuery("INSERT INTO file_versions").
		WillReturnRows(fileVersionSQLRows(uuid.New(), 1, 1, uuid.NewString(), 5, "md5", true, time.Now()))
	mock.ExpectCommit().WillReturnError(commitErr)

	err = svc.Upload(context.Background(), &filedata.FileData{
		MultipartFile:  memoryMultipartFile{bytes.NewReader([]byte("hello"))},
		RequestHeaders: &multipart.FileHeader{Filename: "doc.txt", Size: 5},
		OwnerUserID:    ownerID,
	})
	require.ErrorIs(t, err, commitErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileService_Upload_CreatesFirstVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvcWithRepository(db, stor)

	ownerID := uuid.New()
	now := time.Now()
	var storageMapping uuid.UUID

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow("fluxsend-internal-123"))
	stor.EXPECT().PutObject(gomock.Any(), "fluxsend-internal-123", gomock.Any(), gomock.Any(), int64(5), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, key string, _ io.Reader, _ int64, _ string) (*storagetypes.PutObjectResult, error) {
			storageMapping = uuid.MustParse(key)
			return &storagetypes.PutObjectResult{MD5: "md5", Size: 5, ContentType: "text/plain"}, nil
		})

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WithArgs(ownerID, int64(5), "doc.txt").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("LockFileByOwnerAndName").WillReturnError(sql.ErrNoRows)
	fileMappingCapture := &uuidCaptureMatcher{}
	mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO files")).
		WithArgs(
			ownerID,
			"doc.txt",
			sql.NullString{Valid: true, String: "text/plain"},
			sql.NullInt64{Valid: true, Int64: 5},
			"md5",
			nonEmptyStringMatcher{},
			fileMappingCapture,
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "file_name", "file_type", "size", "md5_checksum", "private_download_token",
			"owner_id", "storage_mapping", "created_at",
			"version_retention_seconds", "retention_updated_by", "retention_updated_at",
		}).AddRow(
			int32(1), "doc.txt", sql.NullString{Valid: true, String: "text/plain"}, sql.NullInt64{Valid: true, Int64: 5},
			"md5", sql.NullString{Valid: true, String: "token"}, ownerID, uuid.New(), now, nil, nil, nil,
		))
	versionIDCapture := &uuidCaptureMatcher{}
	mock.ExpectQuery("INSERT INTO file_versions").
		WithArgs(versionIDCapture, sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(fileVersionSQLRows(uuid.New(), 1, 1, uuid.NewString(), 5, "md5", true, now))
	mock.ExpectCommit()

	err = svc.Upload(context.Background(), &filedata.FileData{
		MultipartFile:  memoryMultipartFile{bytes.NewReader([]byte("hello"))},
		RequestHeaders: &multipart.FileHeader{Filename: "doc.txt", Size: 5},
		OwnerUserID:    ownerID,
	})
	require.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, storageMapping)
	assert.Equal(t, storageMapping, fileMappingCapture.UUID(t))
	assert.Equal(t, storageMapping, versionIDCapture.UUID(t))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileService_Upload_AppendsVersionForExistingFile(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvcWithRepository(db, stor)

	ownerID := uuid.New()
	oldMapping := uuid.New()
	now := time.Now()
	file := sqlc.File{
		ID:             7,
		FileName:       "doc.txt",
		OwnerID:        ownerID,
		Md5Checksum:    "old-checksum",
		StorageMapping: oldMapping,
		CreatedAt:      now,
	}

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow("fluxsend-internal-123"))
	var newVersionID uuid.UUID
	stor.EXPECT().PutObject(gomock.Any(), "fluxsend-internal-123", gomock.Any(), gomock.Any(), int64(5), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, key string, _ io.Reader, _ int64, _ string) (*storagetypes.PutObjectResult, error) {
			newVersionID = uuid.MustParse(key)
			return &storagetypes.PutObjectResult{MD5: "new-checksum", Size: 5, ContentType: "text/plain"}, nil
		})

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WithArgs(ownerID, int64(5), "doc.txt").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(false, false, false, int64(5), int64(0), int64(5), int64(1000)))
	mock.ExpectQuery("LockFileByOwnerAndName").
		WillReturnRows(fileSQLRows(file))
	mock.ExpectQuery("GetCurrentPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(uuid.New(), 7, 1, oldMapping.String(), 5, "old-checksum", true, now))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE file_versions\nSET is_current = false\nWHERE personal_file_id = $1\n  AND is_current")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("INSERT INTO file_versions").
		WillReturnRows(fileVersionSQLRows(newVersionID, 7, 2, newVersionID.String(), 5, "new-checksum", true, now))
	mock.ExpectExec("UPDATE files").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = svc.Upload(context.Background(), &filedata.FileData{
		MultipartFile:  memoryMultipartFile{bytes.NewReader([]byte("hello"))},
		RequestHeaders: &multipart.FileHeader{Filename: "doc.txt", Size: 5},
		OwnerUserID:    ownerID,
	})
	require.NoError(t, err)
	assert.NotEqual(t, oldMapping, newVersionID)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileService_CompleteUpload_CompletedRetryReturnsPublishedVersion(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	uploadID := uuid.New()
	ownerID := uuid.New()
	versionID := uuid.New()
	q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
		ID:              uploadID,
		OwnerID:         ownerID,
		FileName:        "renamed-after-publish.txt",
		Status:          "completed",
		ResultVersionID: uuid.NullUUID{UUID: versionID, Valid: true},
	}, nil)
	q.EXPECT().GetPersonalFileVersionByID(gomock.Any(), versionID).Return(sqlc.FileVersion{
		ID:        versionID,
		Size:      17,
		Checksum:  sql.NullString{String: "published-checksum", Valid: true},
		IsCurrent: true,
	}, nil)

	result, err := svc.CompleteUpload(context.Background(), uploadID.String(), ownerID)
	require.NoError(t, err)
	assert.Equal(t, "renamed-after-publish.txt", result.FileName)
	assert.Equal(t, "published-checksum", result.Md5Checksum)
	assert.Equal(t, int64(17), result.Size)
}

func TestFileService_AbortUpload_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	uploadID := uuid.New()
	ownerID := uuid.New()
	storageMapping := uuid.New()
	const storageUploadID = "storage-upload-1"
	const bucket = "fluxsend-internal-123"

	q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
		ID:              uploadID,
		OwnerID:         ownerID,
		StorageBackend:  "s3",
		StorageUploadID: sql.NullString{Valid: true, String: storageUploadID},
		StorageMapping:  storageMapping,
		UploadedSize:    8,
		Status:          "uploading",
	}, nil)
	q.EXPECT().AbortFileUpload(gomock.Any(), uploadID).Return(sqlc.FileUpload{
		ID:              uploadID,
		OwnerID:         ownerID,
		StorageBackend:  "s3",
		StorageUploadID: sql.NullString{Valid: true, String: storageUploadID},
		StorageMapping:  storageMapping,
		UploadedSize:    8,
		Status:          "aborted",
	}, nil)
	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).Return(sql.NullString{Valid: true, String: bucket}, nil)
	stor.EXPECT().AbortMultipartUpload(gomock.Any(), bucket, storageMapping.String(), storageUploadID).Return(nil)
	q.EXPECT().DeleteFileUploadPartsByUploadID(gomock.Any(), uploadID).Return(nil)

	result, err := svc.AbortUpload(context.Background(), uploadID.String(), ownerID)
	require.NoError(t, err)
	assert.Equal(t, uploadID.String(), result.UploadId)
	assert.Equal(t, "aborted", result.Status)
	assert.Equal(t, int64(8), result.UploadedSize)
}

func TestBuildCompletedParts_RejectsIncompleteUpload(t *testing.T) {
	metadata, err := json.Marshal(map[string]any{"etag": "etag-1"})
	require.NoError(t, err)

	_, _, err = buildCompletedParts([]sqlc.FileUploadPart{
		{
			PartNumber:      1,
			Size:            4,
			StorageMetadata: metadata,
		},
	}, 8)
	require.ErrorIs(t, err, ErrMultipartUploadIncomplete)
}

// --- DeleteFile -----------------------------------------------------------

func TestFileService_DeleteFile_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	storageID := uuid.New()
	const bucketBase = "fluxsend"
	const internalID = "internal-123"

	stor.EXPECT().GetBucketBaseName().Return(bucketBase)
	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
		Return(sql.NullString{Valid: true, String: bucketBase + "-" + internalID}, nil)
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{
		OwnerID: ownerID, FileName: "doc.txt",
	}).Return(sqlc.GetFileByOwnerAndNameRow{StorageMapping: storageID}, nil)
	q.EXPECT().ListPersonalFileVersionStorageKeys(gomock.Any(), gomock.Any()).
		Return([]string{storageID.String()}, nil)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), storageID.String(), bucketBase+"-"+internalID).
		Return(nil)
	q.EXPECT().DeleteFileByNameAndId(gomock.Any(), sqlc.DeleteFileByNameAndIdParams{
		OwnerID: ownerID, FileName: "doc.txt",
	}).Return(nil)

	err := svc.DeleteFile(context.Background(), ownerID, "doc.txt")
	assert.NoError(t, err)
}

func TestFileService_DeleteFile_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	const internalID = "internal-123"

	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
		Return(sql.NullString{Valid: false}, nil)
	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), gomock.Any()).
		Return(sqlc.GetFileByOwnerAndNameRow{}, sql.ErrNoRows)

	err := svc.DeleteFile(context.Background(), ownerID, "missing.txt")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestFileService_DeleteFile_StorageErrorKeepsRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	storageID := uuid.New()
	const bucket = "fluxsend-internal-123"

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
		Return(sql.NullString{Valid: true, String: bucket}, nil)
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), gomock.Any()).
		Return(sqlc.GetFileByOwnerAndNameRow{StorageMapping: storageID}, nil)
	q.EXPECT().ListPersonalFileVersionStorageKeys(gomock.Any(), gomock.Any()).
		Return([]string{storageID.String()}, nil)
	storageErr := errors.New("storage error")
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), storageID.String(), bucket).Return(storageErr)
	// No DeleteFileByNameAndId expectation: the row must survive a failed object delete.

	err := svc.DeleteFile(context.Background(), ownerID, "doc.txt")
	assert.ErrorIs(t, err, storageErr)
}

// --- DeleteFiles ----------------------------------------------------------

func TestFileService_DeleteFiles_PartialSuccess(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	storageID := uuid.New()
	const bucket = "fluxsend-internal-456"

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
		Return(sql.NullString{Valid: true, String: bucket}, nil)

	// First file resolves OK
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{OwnerID: ownerID, FileName: "ok.txt"}).
		Return(sqlc.GetFileByOwnerAndNameRow{StorageMapping: storageID}, nil)
	q.EXPECT().ListPersonalFileVersionStorageKeys(gomock.Any(), gomock.Any()).
		Return([]string{storageID.String()}, nil)
	// Second file missing from DB
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{OwnerID: ownerID, FileName: "missing.txt"}).
		Return(sqlc.GetFileByOwnerAndNameRow{}, sql.ErrNoRows)

	stor.EXPECT().DeleteObjectsFromBucket(gomock.Any(), []string{storageID.String()}, bucket).Return(nil, nil)
	q.EXPECT().DeleteFileByNameAndId(gomock.Any(), sqlc.DeleteFileByNameAndIdParams{OwnerID: ownerID, FileName: "ok.txt"}).
		Return(nil)

	deleted, failed, err := svc.DeleteFiles(context.Background(), ownerID, []string{"ok.txt", "missing.txt"})
	require.NoError(t, err)
	assert.Equal(t, []string{"ok.txt"}, deleted)
	assert.Equal(t, []string{"missing.txt"}, failed)
}

func TestFileService_DeleteFiles_KeepsRowsForFailedStorageDeletes(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	okID := uuid.New()
	failedID := uuid.New()
	const bucket = "fluxsend-internal-789"
	storageErr := errors.New("access denied")

	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
		Return(sql.NullString{Valid: true, String: bucket}, nil)
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{OwnerID: ownerID, FileName: "ok.txt"}).
		Return(sqlc.GetFileByOwnerAndNameRow{StorageMapping: okID}, nil)
	q.EXPECT().ListPersonalFileVersionStorageKeys(gomock.Any(), gomock.Any()).
		Return([]string{okID.String()}, nil)
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{OwnerID: ownerID, FileName: "failed.txt"}).
		Return(sqlc.GetFileByOwnerAndNameRow{StorageMapping: failedID}, nil)
	q.EXPECT().ListPersonalFileVersionStorageKeys(gomock.Any(), gomock.Any()).
		Return([]string{failedID.String()}, nil)
	stor.EXPECT().DeleteObjectsFromBucket(gomock.Any(), []string{okID.String(), failedID.String()}, bucket).
		Return([]string{failedID.String()}, storageErr)

	q.EXPECT().DeleteFileByNameAndId(gomock.Any(), sqlc.DeleteFileByNameAndIdParams{OwnerID: ownerID, FileName: "ok.txt"}).
		Return(nil)

	deleted, failed, err := svc.DeleteFiles(context.Background(), ownerID, []string{"ok.txt", "failed.txt"})
	require.NoError(t, err)
	assert.Equal(t, []string{"ok.txt"}, deleted)
	assert.Equal(t, []string{"failed.txt"}, failed)
}

// --- MoveFile -------------------------------------------------------------

func TestFileService_MoveFile_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	fileID := int32(42)

	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{OwnerID: ownerID, FileName: "src.txt"}).
		Return(sqlc.GetFileByOwnerAndNameRow{ID: fileID}, nil)
	q.EXPECT().UpdateFileNameByID(gomock.Any(), sqlc.UpdateFileNameByIDParams{FileName: "dst/src.txt", ID: fileID}).
		Return(nil)

	err := svc.MoveFile(context.Background(), ownerID, "src.txt", "dst/src.txt")
	assert.NoError(t, err)
}

func TestFileService_MoveFile_SourceNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), gomock.Any()).
		Return(sqlc.GetFileByOwnerAndNameRow{}, sql.ErrNoRows)

	err := svc.MoveFile(context.Background(), uuid.New(), "ghost.txt", "dst/ghost.txt")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// --- MoveFolder -----------------------------------------------------------

func TestFileService_MoveFolder_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	files := []sqlc.File{
		{ID: 1, FileName: "old/a.txt"},
		{ID: 2, FileName: "old/b.txt"},
		{ID: 3, FileName: "other/x.txt"},
	}
	q.EXPECT().GetFilesByOwner(gomock.Any(), ownerID).Return(files, nil)
	q.EXPECT().UpdateFileNameByID(gomock.Any(), sqlc.UpdateFileNameByIDParams{FileName: "new/a.txt", ID: 1}).Return(nil)
	q.EXPECT().UpdateFileNameByID(gomock.Any(), sqlc.UpdateFileNameByIDParams{FileName: "new/b.txt", ID: 2}).Return(nil)

	moved, err := svc.MoveFolder(context.Background(), ownerID, "old", "new")
	require.NoError(t, err)
	assert.Equal(t, 2, moved)
}

func TestFileService_MoveFolder_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	q.EXPECT().GetFilesByOwner(gomock.Any(), gomock.Any()).
		Return([]sqlc.File{{FileName: "other/x.txt"}}, nil)

	_, err := svc.MoveFolder(context.Background(), uuid.New(), "nonexistent", "dst")
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// --- DeleteFolder ---------------------------------------------------------

func TestFileService_DeleteFolder_NonRecursiveFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	q.EXPECT().GetFilesByOwner(gomock.Any(), ownerID).
		Return([]sqlc.File{{OwnerID: ownerID, FileName: "folder/file.txt", StorageMapping: uuid.New()}}, nil)

	_, err := svc.DeleteFolder(context.Background(), ownerID, "folder", false)
	assert.ErrorIs(t, err, ErrRecursiveRequired)
}

func TestFileService_DeleteFolder_EmptyFolderSucceeds(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	ownerID := uuid.New()
	q.EXPECT().GetFilesByOwner(gomock.Any(), ownerID).
		Return([]sqlc.File{{FileName: "other/file.txt"}}, nil)
	stor.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
		Return(sql.NullString{Valid: true, String: "fluxsend-internal-1"}, nil)

	count, err := svc.DeleteFolder(context.Background(), ownerID, "emptydir", false)
	require.NoError(t, err)
	assert.Equal(t, 0, count)
}

// --- GetNote / UpsertNote -------------------------------------------------

func TestFileService_GetNote_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	userID := uuid.New()
	fileID := int32(7)
	const checksum = "abc123"
	const fileName = "docs/report.txt"
	const noteContent = "This is a note"

	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  userID,
		FileName: fileName,
	}).Return(sqlc.GetFileByOwnerAndNameRow{ID: fileID, FileName: fileName, Md5Checksum: checksum}, nil)
	q.EXPECT().GetNoteForFileById(gomock.Any(), sqlc.GetNoteForFileByIdParams{
		UserID: userID,
		FileID: sql.NullInt32{Valid: true, Int32: fileID},
	}).Return(sqlc.Note{Content: noteContent}, nil)

	content, err := svc.GetNote(context.Background(), userID, checksum, fileName)
	require.NoError(t, err)
	assert.Equal(t, noteContent, content)
}

func TestFileService_GetNote_FileNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)
	userID := uuid.New()
	const fileName = "docs/report.txt"

	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  userID,
		FileName: fileName,
	}).Return(sqlc.GetFileByOwnerAndNameRow{}, sql.ErrNoRows)

	_, err := svc.GetNote(context.Background(), userID, "bad-checksum", fileName)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestFileService_GetNote_ChecksumMismatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)
	userID := uuid.New()
	const fileName = "docs/report.txt"

	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  userID,
		FileName: fileName,
	}).Return(sqlc.GetFileByOwnerAndNameRow{ID: 7, FileName: fileName, Md5Checksum: "other-checksum"}, nil)

	_, err := svc.GetNote(context.Background(), userID, "bad-checksum", fileName)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestFileService_GetNote_EmptyWhenNoteMissing(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	userID := uuid.New()
	fileID := int32(7)
	const checksum = "abc123"
	const fileName = "docs/report.txt"

	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  userID,
		FileName: fileName,
	}).Return(sqlc.GetFileByOwnerAndNameRow{ID: fileID, FileName: fileName, Md5Checksum: checksum}, nil)
	q.EXPECT().GetNoteForFileById(gomock.Any(), sqlc.GetNoteForFileByIdParams{
		UserID: userID,
		FileID: sql.NullInt32{Valid: true, Int32: fileID},
	}).Return(sqlc.Note{}, sql.ErrNoRows)

	content, err := svc.GetNote(context.Background(), userID, checksum, fileName)
	require.NoError(t, err)
	assert.Equal(t, "", content)
}

func TestFileService_UpsertNote_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	userID := uuid.New()
	fileID := int32(7)
	const checksum = "abc123"
	const fileName = "docs/report.txt"
	const content = "My note"

	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{
		OwnerID:  userID,
		FileName: fileName,
	}).Return(sqlc.GetFileByOwnerAndNameRow{ID: fileID, FileName: fileName, Md5Checksum: checksum}, nil)
	q.EXPECT().UpdateNoteForFile(gomock.Any(), sqlc.UpdateNoteForFileParams{
		UserID:  userID,
		FileID:  sql.NullInt32{Valid: true, Int32: fileID},
		Content: content,
	}).Return(sqlc.Note{Content: content}, nil)

	saved, err := svc.UpsertNote(context.Background(), userID, checksum, fileName, content)
	require.NoError(t, err)
	assert.Equal(t, content, saved)
}

func TestFileService_UpsertNote_TooLong(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newFileTestSvc(q, stor)

	longContent := strings.Repeat("x", 501)

	_, err := svc.UpsertNote(context.Background(), uuid.New(), "checksum", "docs/report.txt", longContent)
	assert.ErrorIs(t, err, ErrNoteTooLong)
}

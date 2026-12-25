package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"mime/multipart"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func workspaceFileVersionRows(versionID, fileID uuid.UUID, versionNumber int32, storageKey string, size int64, checksum string, current bool, createdAt time.Time) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "personal_file_id", "workspace_file_id", "version_number", "storage_key",
		"size", "mime_type", "checksum", "created_by", "created_at", "source_version_id",
		"comment", "is_current",
	}).AddRow(
		versionID,
		sql.NullInt32{},
		uuid.NullUUID{UUID: fileID, Valid: true},
		versionNumber,
		storageKey,
		size,
		sql.NullString{String: "text/plain", Valid: true},
		sql.NullString{String: checksum, Valid: checksum != ""},
		uuid.NullUUID{},
		createdAt,
		uuid.NullUUID{},
		sql.NullString{},
		current,
	)
}

func workspaceFileRows(file sqlc.WorkspaceFile) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "workspace_id", "uploaded_by", "file_name", "file_type", "size",
		"md5_checksum", "path", "created_at",
		"version_retention_seconds", "retention_updated_by", "retention_updated_at",
	}).AddRow(
		file.ID,
		file.WorkspaceID,
		file.UploadedBy,
		file.FileName,
		file.FileType,
		file.Size,
		file.Md5Checksum,
		file.Path,
		file.CreatedAt,
		file.VersionRetentionSeconds,
		file.RetentionUpdatedBy,
		file.RetentionUpdatedAt,
	)
}

// --- GetWorkspaceFilesTree ------------------------------------------------

func TestWorkspaceFileService_GetWorkspaceFilesTree_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	uploader := uuid.New()
	now := time.Now()

	allFiles := []sqlc.WorkspaceFile{
		{
			ID:          fileID,
			WorkspaceID: wsID,
			UploadedBy:  uploader,
			FileName:    "report.pdf",
			FileType:    sql.NullString{Valid: true, String: "application/pdf"},
			Size:        1024,
			Path:        "/",
			CreatedAt:   now,
		},
	}

	q.EXPECT().GetWorkspaceFiles(gomock.Any(), wsID).Return(allFiles, nil)
	q.EXPECT().GetWorkspaceFoldersAtPathWithCreators(gomock.Any(),
		sqlc.GetWorkspaceFoldersAtPathWithCreatorsParams{WorkspaceID: wsID, Path: "/"}).
		Return([]sqlc.GetWorkspaceFoldersAtPathWithCreatorsRow{}, nil)
	q.EXPECT().GetWorkspaceFilesAtPathWithUploaders(gomock.Any(),
		sqlc.GetWorkspaceFilesAtPathWithUploadersParams{WorkspaceID: wsID, Path: "/"}).
		Return([]sqlc.GetWorkspaceFilesAtPathWithUploadersRow{
			{
				ID:                   fileID,
				FileName:             "report.pdf",
				FileType:             sql.NullString{Valid: true, String: "application/pdf"},
				Size:                 1024,
				Md5Checksum:          sql.NullString{Valid: true, String: "abc123"},
				UploadedBy:           uploader,
				UploaderEmail:        "alice@example.com",
				CreatedAt:            now,
				Path:                 "/",
				CurrentVersionNumber: 3,
			},
		}, nil)

	tree, err := svc.GetWorkspaceFilesTree(context.Background(), wsID, "/")
	require.NoError(t, err)
	assert.Equal(t, "/", tree.Path)
	require.Len(t, tree.Files, 1)
	assert.Equal(t, "report.pdf", tree.Files[0].Name)
	assert.Equal(t, "alice@example.com", tree.Files[0].UploadedByEmail)
	assert.Equal(t, int32(3), tree.Files[0].CurrentVersionNumber)
	assert.Empty(t, tree.Folders)
}

func TestWorkspaceFileService_GetWorkspaceFilesTree_DBError(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	dbErr := errors.New("connection refused")
	q.EXPECT().GetWorkspaceFiles(gomock.Any(), gomock.Any()).Return(nil, dbErr)

	_, err := svc.GetWorkspaceFilesTree(context.Background(), uuid.New(), "/")
	assert.ErrorIs(t, err, dbErr)
}

func TestWorkspaceFileService_GetWorkspaceFilesTree_VirtualFolder(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	uploader := uuid.New()
	now := time.Now()

	// File lives in /docs subfolder
	allFiles := []sqlc.WorkspaceFile{
		{
			ID:          fileID,
			WorkspaceID: wsID,
			UploadedBy:  uploader,
			FileName:    "notes.txt",
			FileType:    sql.NullString{Valid: true, String: "text/plain"},
			Size:        512,
			Path:        "/docs",
			CreatedAt:   now,
		},
	}

	q.EXPECT().GetWorkspaceFiles(gomock.Any(), wsID).Return(allFiles, nil)
	q.EXPECT().GetWorkspaceFoldersAtPathWithCreators(gomock.Any(),
		sqlc.GetWorkspaceFoldersAtPathWithCreatorsParams{WorkspaceID: wsID, Path: "/"}).
		Return([]sqlc.GetWorkspaceFoldersAtPathWithCreatorsRow{}, nil)
	q.EXPECT().GetWorkspaceFilesAtPathWithUploaders(gomock.Any(),
		sqlc.GetWorkspaceFilesAtPathWithUploadersParams{WorkspaceID: wsID, Path: "/"}).
		Return([]sqlc.GetWorkspaceFilesAtPathWithUploadersRow{}, nil)

	tree, err := svc.GetWorkspaceFilesTree(context.Background(), wsID, "/")
	require.NoError(t, err)
	assert.Empty(t, tree.Files)
	// "docs" virtual folder should appear
	require.Len(t, tree.Folders, 1)
	assert.Equal(t, "docs", tree.Folders[0].Name)
}

func TestWorkspaceFileService_GetWorkspaceFilesTree_ComputesRecursiveFolderSizes(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	uploader := uuid.New()
	now := time.Now()

	allFiles := []sqlc.WorkspaceFile{
		{ID: uuid.New(), WorkspaceID: wsID, UploadedBy: uploader, FileName: "one.txt", FileType: sql.NullString{Valid: true, String: "text/plain"}, Size: 100, Path: "/docs", CreatedAt: now},
		{ID: uuid.New(), WorkspaceID: wsID, UploadedBy: uploader, FileName: "two.txt", FileType: sql.NullString{Valid: true, String: "text/plain"}, Size: 200, Path: "/docs/sub", CreatedAt: now},
		{ID: uuid.New(), WorkspaceID: wsID, UploadedBy: uploader, FileName: "three.txt", FileType: sql.NullString{Valid: true, String: "text/plain"}, Size: 400, Path: "/docs_other", CreatedAt: now},
		{ID: uuid.New(), WorkspaceID: wsID, UploadedBy: uploader, FileName: "root.txt", FileType: sql.NullString{Valid: true, String: "text/plain"}, Size: 800, Path: "/", CreatedAt: now},
	}

	q.EXPECT().GetWorkspaceFiles(gomock.Any(), wsID).Return(allFiles, nil)
	q.EXPECT().GetWorkspaceFoldersAtPathWithCreators(gomock.Any(),
		sqlc.GetWorkspaceFoldersAtPathWithCreatorsParams{WorkspaceID: wsID, Path: "/"}).
		Return([]sqlc.GetWorkspaceFoldersAtPathWithCreatorsRow{}, nil)
	q.EXPECT().GetWorkspaceFilesAtPathWithUploaders(gomock.Any(),
		sqlc.GetWorkspaceFilesAtPathWithUploadersParams{WorkspaceID: wsID, Path: "/"}).
		Return([]sqlc.GetWorkspaceFilesAtPathWithUploadersRow{}, nil)

	tree, err := svc.GetWorkspaceFilesTree(context.Background(), wsID, "/")
	require.NoError(t, err)
	require.Len(t, tree.Folders, 2)
	assert.Equal(t, WorkspaceFolderTreeEntry{Name: "docs", Size: 300}, tree.Folders[0])
	assert.Equal(t, WorkspaceFolderTreeEntry{Name: "docs_other", Size: 400}, tree.Folders[1])
}

func TestWorkspaceFileService_CreateWorkspaceFiles_RejectsQuotaAndCleansObject(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	wsID := uuid.New()
	uploaderID := uuid.New()
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceFileServiceWithRepository(
		zap.NewNop().Sugar(),
		repository.Queries(),
		stor,
		repository,
	)

	stor.EXPECT().GetBucketBaseName().Return("ws-bucket")
	var objectKey string
	stor.EXPECT().PutObject(gomock.Any(), "ws-bucket", gomock.Any(), gomock.Any(), int64(5), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, key string, _ io.Reader, _ int64, _ string) (*storagetypes.PutObjectResult, error) {
			objectKey = key
			return &storagetypes.PutObjectResult{MD5: "md5", Size: 5, ContentType: "text/plain"}, nil
		})
	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(wsID))
	mock.ExpectQuery("LockWorkspaceFileByName").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("CheckWorkspaceResourceQuota").
		WithArgs(wsID, int64(1), int64(5), int64(0), int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "folders_exceeded", "users_exceeded", "api_keys_exceeded", "total_bytes", "current_bytes", "history_bytes", "max_total_storage_bytes_workspace"}).
			AddRow(true, false, false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), "ws-bucket").
		DoAndReturn(func(_ context.Context, key, _ string) error {
			assert.Equal(t, objectKey, key)
			return nil
		})
	mock.ExpectRollback()

	_, err = svc.CreateWorkspaceFiles(context.Background(), wsID, []filedata.WorkspaceFileData{{
		MultipartFile:  memoryMultipartFile{bytes.NewReader([]byte("hello"))},
		RequestHeaders: &multipart.FileHeader{Filename: "doc.txt", Size: 5},
		Folder:         "/",
		WorkspaceID:    wsID.String(),
		UploaderUserID: uploaderID.String(),
		FileName:       "doc.txt",
	}})
	require.ErrorIs(t, err, ErrWorkspaceFileQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceFileService_CreateWorkspaceFiles_CommitErrorRetainsObject(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	wsID := uuid.New()
	uploaderID := uuid.New()
	commitErr := errors.New("commit outcome unknown")
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceFileServiceWithRepository(
		zap.NewNop().Sugar(),
		repository.Queries(),
		stor,
		repository,
	)

	stor.EXPECT().GetBucketBaseName().Return("ws-bucket")
	stor.EXPECT().PutObject(gomock.Any(), "ws-bucket", gomock.Any(), gomock.Any(), int64(5), gomock.Any()).
		Return(&storagetypes.PutObjectResult{MD5: "md5", Size: 5, ContentType: "text/plain"}, nil)
	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(wsID))
	mock.ExpectQuery("LockWorkspaceFileByName").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("CheckWorkspaceResourceQuota").
		WithArgs(wsID, int64(1), int64(5), int64(0), int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "folders_exceeded", "users_exceeded", "api_keys_exceeded", "total_bytes", "current_bytes", "history_bytes", "max_total_storage_bytes_workspace"}).
			AddRow(false, false, false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO workspace_files")).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "uploaded_by", "file_name", "file_type", "size", "md5_checksum", "path", "created_at",
			"version_retention_seconds", "retention_updated_by", "retention_updated_at",
		}).AddRow(
			uuid.New(), wsID, uploaderID, "doc.txt", sql.NullString{Valid: true, String: "text/plain"},
			int64(5), sql.NullString{Valid: true, String: "md5"}, "/", time.Now(), nil, nil, nil,
		))
	mock.ExpectQuery("INSERT INTO file_versions").
		WillReturnRows(workspaceFileVersionRows(uuid.New(), uuid.New(), 1, uuid.NewString(), 5, "md5", true, time.Now()))
	mock.ExpectCommit().WillReturnError(commitErr)

	_, err = svc.CreateWorkspaceFiles(context.Background(), wsID, []filedata.WorkspaceFileData{{
		MultipartFile:  memoryMultipartFile{bytes.NewReader([]byte("hello"))},
		RequestHeaders: &multipart.FileHeader{Filename: "doc.txt", Size: 5},
		Folder:         "/",
		WorkspaceID:    wsID.String(),
		UploaderUserID: uploaderID.String(),
		FileName:       "doc.txt",
	}})
	require.ErrorIs(t, err, commitErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceFileService_CreateWorkspaceFiles_AppendsVersionToExistingFile(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	wsID := uuid.New()
	uploaderID := uuid.New()
	fileID := uuid.New()
	now := time.Now()
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceFileServiceWithRepository(
		zap.NewNop().Sugar(),
		repository.Queries(),
		stor,
		repository,
	)

	stor.EXPECT().GetBucketBaseName().Return("ws-bucket")
	var objectKey string
	stor.EXPECT().PutObject(gomock.Any(), "ws-bucket", gomock.Any(), gomock.Any(), int64(5), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, key string, _ io.Reader, _ int64, _ string) (*storagetypes.PutObjectResult, error) {
			objectKey = key
			return &storagetypes.PutObjectResult{MD5: "new-md5", Size: 5, ContentType: "text/plain"}, nil
		})

	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(wsID))
	mock.ExpectQuery("LockWorkspaceFileByName").
		WillReturnRows(workspaceFileRows(sqlc.WorkspaceFile{
			ID:          fileID,
			WorkspaceID: wsID,
			UploadedBy:  uploaderID,
			FileName:    "doc.txt",
			FileType:    sql.NullString{String: "text/plain", Valid: true},
			Size:        4,
			Md5Checksum: sql.NullString{String: "old-md5", Valid: true},
			Path:        "/",
			CreatedAt:   now,
		}))
	mock.ExpectQuery("CheckWorkspaceResourceQuota").
		WithArgs(wsID, int64(0), int64(5), int64(0), int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "folders_exceeded", "users_exceeded", "api_keys_exceeded", "total_bytes", "current_bytes", "history_bytes", "max_total_storage_bytes_workspace"}).
			AddRow(false, false, false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("GetCurrentWorkspaceFileVersion").
		WillReturnRows(workspaceFileVersionRows(uuid.New(), fileID, 1, wsID.String()+"/old", 4, "old-md5", true, now))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE file_versions\nSET is_current = false\nWHERE workspace_file_id = $1\n  AND is_current")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("INSERT INTO file_versions").
		WillReturnRows(workspaceFileVersionRows(uuid.New(), fileID, 2, objectKey, 5, "new-md5", true, now))
	mock.ExpectExec("UPDATE workspace_files").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	_, err = svc.CreateWorkspaceFiles(context.Background(), wsID, []filedata.WorkspaceFileData{{
		MultipartFile:  memoryMultipartFile{bytes.NewReader([]byte("hello"))},
		RequestHeaders: &multipart.FileHeader{Filename: "doc.txt", Size: 5},
		Folder:         "/",
		WorkspaceID:    wsID.String(),
		UploaderUserID: uploaderID.String(),
	}})
	require.NoError(t, err)
	assert.Contains(t, objectKey, wsID.String()+"/")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceFileService_CompleteWorkspaceUpload_RetryReturnsPublishedVersion(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	workspaceID := uuid.New()
	uploadID := uuid.New()
	versionID := uuid.New()
	fileID := uuid.New()
	q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
		ID:              uploadID,
		WorkspaceID:     uuid.NullUUID{UUID: workspaceID, Valid: true},
		Status:          "completed",
		ResultVersionID: uuid.NullUUID{UUID: versionID, Valid: true},
	}, nil)
	q.EXPECT().GetWorkspaceFileVersionByID(gomock.Any(), versionID).Return(sqlc.FileVersion{
		ID:              versionID,
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		Size:            19,
		Checksum:        sql.NullString{String: "published", Valid: true},
	}, nil)
	q.EXPECT().GetWorkspaceFileById(gomock.Any(), sqlc.GetWorkspaceFileByIdParams{
		ID: fileID, WorkspaceID: workspaceID,
	}).Return(sqlc.WorkspaceFile{ID: fileID, FileName: "renamed.txt"}, nil)

	result, err := svc.CompleteWorkspaceUpload(context.Background(), workspaceID, uploadID.String())
	require.NoError(t, err)
	assert.Equal(t, "renamed.txt", result.FileName)
	assert.Equal(t, "published", result.Md5Checksum)
	assert.Equal(t, int64(19), result.Size)
}

// --- CreateWorkspaceFolder ------------------------------------------------

func TestWorkspaceFileService_CreateWorkspaceFolder_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	creatorID := uuid.New()
	folderID := uuid.New()
	now := time.Now()

	q.EXPECT().CreateWorkspaceFolder(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, p sqlc.CreateWorkspaceFolderParams) (sqlc.WorkspaceFile, error) {
			assert.Equal(t, wsID, p.WorkspaceID)
			assert.Equal(t, creatorID, p.UploadedBy)
			assert.Equal(t, "docs", p.FileName)
			assert.Equal(t, "/", p.Path)
			return sqlc.WorkspaceFile{
				ID:          folderID,
				WorkspaceID: wsID,
				UploadedBy:  creatorID,
				FileName:    "docs",
				FileType:    sql.NullString{Valid: true, String: "inode/directory"},
				Path:        "/",
				CreatedAt:   now,
			}, nil
		})

	result, err := svc.CreateWorkspaceFolder(context.Background(), wsID, creatorID, "docs", "/")
	require.NoError(t, err)
	assert.Equal(t, "docs", result.Name)
	assert.Equal(t, "/", result.Path)
	assert.Equal(t, wsID, result.WorkspaceId)
}

func TestWorkspaceFileService_CreateWorkspaceFolder_DBError(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	dbErr := errors.New("constraint violation")
	q.EXPECT().CreateWorkspaceFolder(gomock.Any(), gomock.Any()).Return(sqlc.WorkspaceFile{}, dbErr)

	_, err := svc.CreateWorkspaceFolder(context.Background(), uuid.New(), uuid.New(), "folder", "/")
	assert.ErrorIs(t, err, dbErr)
}

// --- RemoveWorkspaceFile --------------------------------------------------

func TestWorkspaceFileService_RemoveWorkspaceFile_Owner(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	ownerID := uuid.New()
	const bucket = "workspace-bucket"

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), sqlc.GetWorkspaceFileByIdParams{
		ID: fileID, WorkspaceID: wsID,
	}).Return(sqlc.WorkspaceFile{ID: fileID, WorkspaceID: wsID, UploadedBy: ownerID}, nil)
	stor.EXPECT().GetBucketBaseName().Return(bucket)
	q.EXPECT().ListWorkspaceFileVersionStorageKeys(gomock.Any(), uuid.NullUUID{UUID: fileID, Valid: true}).
		Return([]string{wsID.String() + "/" + fileID.String()}, nil)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), wsID.String()+"/"+fileID.String(), bucket).Return(nil)
	q.EXPECT().DeleteWorkspaceFileById(gomock.Any(), sqlc.DeleteWorkspaceFileByIdParams{
		ID: fileID, WorkspaceID: wsID,
	}).Return(nil)

	err := svc.RemoveWorkspaceFile(context.Background(), wsID, fileID, ownerID, "owner")
	assert.NoError(t, err)
}

func TestWorkspaceFileService_RemoveWorkspaceFile_EditorOwnFile(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	editorID := uuid.New()
	const bucket = "ws-bucket"

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{ID: fileID, UploadedBy: editorID}, nil)
	stor.EXPECT().GetBucketBaseName().Return(bucket)
	q.EXPECT().ListWorkspaceFileVersionStorageKeys(gomock.Any(), gomock.Any()).
		Return([]string{wsID.String() + "/" + fileID.String()}, nil)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), bucket).Return(nil)
	q.EXPECT().DeleteWorkspaceFileById(gomock.Any(), gomock.Any()).Return(nil)

	err := svc.RemoveWorkspaceFile(context.Background(), wsID, fileID, editorID, "editor")
	assert.NoError(t, err)
}

func TestWorkspaceFileService_RemoveWorkspaceFile_EditorForbiddenOtherFile(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	uploaderID := uuid.New()
	editorID := uuid.New() // different from uploader

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{ID: fileID, UploadedBy: uploaderID}, nil)

	err := svc.RemoveWorkspaceFile(context.Background(), wsID, fileID, editorID, "editor")
	assert.ErrorIs(t, err, ErrWsForbidden)
}

func TestWorkspaceFileService_RemoveWorkspaceFile_ViewerForbidden(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	viewerID := uuid.New()

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{ID: fileID, UploadedBy: viewerID}, nil)

	// Viewers are forbidden even for their own files
	err := svc.RemoveWorkspaceFile(context.Background(), wsID, fileID, viewerID, "viewer")
	assert.ErrorIs(t, err, ErrWsForbidden)
}

func TestWorkspaceFileService_RemoveWorkspaceFile_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{}, sql.ErrNoRows)

	err := svc.RemoveWorkspaceFile(context.Background(), uuid.New(), uuid.New(), uuid.New(), "owner")
	assert.ErrorIs(t, err, ErrWsFileNotFound)
}

func TestWorkspaceFileService_RemoveWorkspaceFile_StorageErrorKeepsRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	ownerID := uuid.New()
	storageErr := errors.New("storage unavailable")

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{ID: fileID, UploadedBy: ownerID}, nil)
	stor.EXPECT().GetBucketBaseName().Return("ws-bucket")
	q.EXPECT().ListWorkspaceFileVersionStorageKeys(gomock.Any(), gomock.Any()).Return(nil, nil)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), "ws-bucket").Return(storageErr)
	// No DeleteWorkspaceFileById expectation: the row must survive a failed object delete.

	err := svc.RemoveWorkspaceFile(context.Background(), wsID, fileID, ownerID, "owner")
	assert.ErrorIs(t, err, storageErr)
}

// --- RemoveWorkspaceFolder ------------------------------------------------

func TestWorkspaceFileService_RemoveWorkspaceFolder_ScopesToExactPrefix(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	folderID := uuid.New()
	ownerID := uuid.New()
	insideID := uuid.New()
	nestedID := uuid.New()
	siblingID := uuid.New()
	const bucket = "ws-bucket"

	q.EXPECT().GetWorkspaceFolderByPathAndName(gomock.Any(), sqlc.GetWorkspaceFolderByPathAndNameParams{
		WorkspaceID: wsID, Path: "/", FileName: "a_b",
	}).Return(sqlc.WorkspaceFile{ID: folderID, UploadedBy: ownerID}, nil)
	q.EXPECT().GetWorkspaceFiles(gomock.Any(), wsID).Return([]sqlc.WorkspaceFile{
		{ID: insideID, Path: "/a_b", FileType: sql.NullString{Valid: true, String: "application/pdf"}, UploadedBy: ownerID},
		{ID: nestedID, Path: "/a_b/sub", FileType: sql.NullString{Valid: true, String: "application/pdf"}, UploadedBy: ownerID},
		{ID: siblingID, Path: "/axb", FileType: sql.NullString{Valid: true, String: "application/pdf"}, UploadedBy: ownerID},
	}, nil)
	stor.EXPECT().GetBucketBaseName().Return(bucket)
	q.EXPECT().ListWorkspaceFileVersionStorageKeys(gomock.Any(), gomock.Any()).Return(nil, nil).Times(2)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), wsID.String()+"/"+insideID.String(), bucket).Return(nil)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), wsID.String()+"/"+nestedID.String(), bucket).Return(nil)
	q.EXPECT().DeleteWorkspaceFilesByPath(gomock.Any(), sqlc.DeleteWorkspaceFilesByPathParams{
		WorkspaceID: wsID, Path: "/a_b",
	}).Return(nil)
	q.EXPECT().DeleteWorkspaceFilesByPathPrefix(gomock.Any(), sqlc.DeleteWorkspaceFilesByPathPrefixParams{
		WorkspaceID: wsID, Path: "/a_b/",
	}).Return(nil)
	q.EXPECT().DeleteWorkspaceFileById(gomock.Any(), sqlc.DeleteWorkspaceFileByIdParams{
		ID: folderID, WorkspaceID: wsID,
	}).Return(nil)

	err := svc.RemoveWorkspaceFolder(context.Background(), wsID, "/a_b", ownerID, "owner")
	assert.NoError(t, err)
}

func TestWorkspaceFileService_RemoveWorkspaceFolder_ScopesPercentPrefix(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	folderID := uuid.New()
	ownerID := uuid.New()
	insideID := uuid.New()
	nestedID := uuid.New()
	siblingID := uuid.New()
	const bucket = "ws-bucket"

	q.EXPECT().GetWorkspaceFolderByPathAndName(gomock.Any(), sqlc.GetWorkspaceFolderByPathAndNameParams{
		WorkspaceID: wsID, Path: "/", FileName: "a%b",
	}).Return(sqlc.WorkspaceFile{ID: folderID, UploadedBy: ownerID}, nil)
	q.EXPECT().GetWorkspaceFiles(gomock.Any(), wsID).Return([]sqlc.WorkspaceFile{
		{ID: insideID, Path: "/a%b", FileType: sql.NullString{Valid: true, String: "application/pdf"}, UploadedBy: ownerID},
		{ID: nestedID, Path: "/a%b/sub", FileType: sql.NullString{Valid: true, String: "application/pdf"}, UploadedBy: ownerID},
		{ID: siblingID, Path: "/axyb/sub", FileType: sql.NullString{Valid: true, String: "application/pdf"}, UploadedBy: ownerID},
	}, nil)
	stor.EXPECT().GetBucketBaseName().Return(bucket)
	q.EXPECT().ListWorkspaceFileVersionStorageKeys(gomock.Any(), gomock.Any()).Return(nil, nil).Times(2)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), wsID.String()+"/"+insideID.String(), bucket).Return(nil)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), wsID.String()+"/"+nestedID.String(), bucket).Return(nil)
	q.EXPECT().DeleteWorkspaceFilesByPath(gomock.Any(), sqlc.DeleteWorkspaceFilesByPathParams{
		WorkspaceID: wsID, Path: "/a%b",
	}).Return(nil)
	q.EXPECT().DeleteWorkspaceFilesByPathPrefix(gomock.Any(), sqlc.DeleteWorkspaceFilesByPathPrefixParams{
		WorkspaceID: wsID, Path: "/a%b/",
	}).Return(nil)
	q.EXPECT().DeleteWorkspaceFileById(gomock.Any(), sqlc.DeleteWorkspaceFileByIdParams{
		ID: folderID, WorkspaceID: wsID,
	}).Return(nil)

	err := svc.RemoveWorkspaceFolder(context.Background(), wsID, "/a%b", ownerID, "owner")
	assert.NoError(t, err)
}

func TestWorkspaceFileService_RemoveWorkspaceFolder_StorageErrorKeepsRows(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	ownerID := uuid.New()
	storageErr := errors.New("storage unavailable")

	q.EXPECT().GetWorkspaceFolderByPathAndName(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{ID: uuid.New(), UploadedBy: ownerID}, nil)
	q.EXPECT().GetWorkspaceFiles(gomock.Any(), wsID).Return([]sqlc.WorkspaceFile{
		{ID: uuid.New(), Path: "/a_b", FileType: sql.NullString{Valid: true, String: "application/pdf"}},
	}, nil)
	stor.EXPECT().GetBucketBaseName().Return("ws-bucket")
	q.EXPECT().ListWorkspaceFileVersionStorageKeys(gomock.Any(), gomock.Any()).Return(nil, nil)
	stor.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), "ws-bucket").Return(storageErr)
	// No DeleteWorkspaceFiles* expectations: rows must survive failed cleanup.

	err := svc.RemoveWorkspaceFolder(context.Background(), wsID, "/a_b", ownerID, "owner")
	assert.ErrorIs(t, err, storageErr)
}

// --- MoveWorkspaceFile ----------------------------------------------------

func TestWorkspaceFileService_MoveWorkspaceFile_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	ownerID := uuid.New()

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), sqlc.GetWorkspaceFileByIdParams{
		ID: fileID, WorkspaceID: wsID,
	}).Return(sqlc.WorkspaceFile{ID: fileID, WorkspaceID: wsID, UploadedBy: ownerID}, nil)
	q.EXPECT().MoveWorkspaceFile(gomock.Any(), sqlc.MoveWorkspaceFileParams{
		Path: "/archive", ID: fileID, WorkspaceID: wsID,
	}).Return(nil)

	err := svc.MoveWorkspaceFile(context.Background(), wsID, fileID, "/archive", ownerID, "owner")
	assert.NoError(t, err)
}

func TestWorkspaceFileService_MoveWorkspaceFile_EditorForbidden(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	editorID := uuid.New()
	realOwner := uuid.New()

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{ID: fileID, WorkspaceID: wsID, UploadedBy: realOwner}, nil)

	err := svc.MoveWorkspaceFile(context.Background(), wsID, fileID, "/archive", editorID, "editor")
	assert.ErrorIs(t, err, ErrWsForbidden)
}

func TestWorkspaceFileService_MoveWorkspaceFile_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{}, sql.ErrNoRows)

	err := svc.MoveWorkspaceFile(context.Background(), uuid.New(), uuid.New(), "/dst", uuid.New(), "owner")
	assert.ErrorIs(t, err, ErrWsFileNotFound)
}

// --- GetWorkspaceFileDownloadInfo ----------------------------------------

func TestWorkspaceFileService_GetWorkspaceFileDownloadInfo_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	wsID := uuid.New()
	fileID := uuid.New()
	const bucket = "workspace-store"

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), sqlc.GetWorkspaceFileByIdParams{
		ID: fileID, WorkspaceID: wsID,
	}).Return(sqlc.WorkspaceFile{
		ID:          fileID,
		WorkspaceID: wsID,
		FileName:    "design.fig",
		FileType:    sql.NullString{Valid: true, String: "application/octet-stream"},
	}, nil)
	q.EXPECT().GetCurrentWorkspaceFileVersion(gomock.Any(), uuid.NullUUID{UUID: fileID, Valid: true}).
		Return(sqlc.FileVersion{StorageKey: wsID.String() + "/" + fileID.String()}, nil)
	stor.EXPECT().GetBucketBaseName().Return(bucket)

	info, err := svc.GetWorkspaceFileDownloadInfo(context.Background(), wsID, fileID)
	require.NoError(t, err)
	assert.Equal(t, bucket, info.Bucket)
	assert.Equal(t, "design.fig", info.FileName)
	assert.Equal(t, wsID.String()+"/"+fileID.String(), info.ObjectKey)
}

func TestWorkspaceFileService_GetWorkspaceFileDownloadInfo_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := NewWorkspaceFileService(zap.NewNop().Sugar(), q, stor)

	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{}, sql.ErrNoRows)

	_, err := svc.GetWorkspaceFileDownloadInfo(context.Background(), uuid.New(), uuid.New())
	assert.ErrorIs(t, err, ErrWsFileNotFound)
}

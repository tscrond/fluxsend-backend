package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func personalSendMeLinkByTokenRow(ownerID uuid.UUID) sqlc.GetSendMeLinkByTokenRow {
	return sqlc.GetSendMeLinkByTokenRow{
		ID:                uuid.New(),
		WorkspaceID:       uuid.NullUUID{},
		CreatedBy:         ownerID,
		DestinationFolder: "/Inbox",
		SharingToken:      "token",
		WorkspaceName:     "",
		MaxFileSizeBytes:  1000,
	}
}

func newSendMeSQLServiceWithOperations(t *testing.T, storage *mocks.MockObjectStorage) (SendMeService, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewSendMeService(
		zap.NewNop().Sugar(), repository.Queries(), repository, storage,
		"https://api.example.test", "https://app.example.test",
		NewVersionOperationRecorder(repository.Queries()),
	)
	return svc, mock
}

func TestSendMeService_PersonalLinkManagement(t *testing.T) {
	t.Run("create defaults folder and uses no workspace", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		userID, linkID := uuid.New(), uuid.New()
		now := time.Now()
		q.EXPECT().CreateSendMeLink(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, params sqlc.CreateSendMeLinkParams) (sqlc.SendMeLink, error) {
				assert.Equal(t, uuid.NullUUID{}, params.WorkspaceID)
				assert.Equal(t, userID, params.CreatedBy)
				assert.Equal(t, "/", params.DestinationFolder)
				assert.False(t, params.ExpiresAt.Valid)
				return sqlc.SendMeLink{
					ID:                linkID,
					WorkspaceID:       uuid.NullUUID{},
					CreatedBy:         userID,
					DestinationFolder: "/",
					SharingToken:      params.SharingToken,
					CreatedAt:         now,
				}, nil
			})

		result, err := svc.CreatePersonalSendMeLink(context.Background(), userID, "me@example.test", "", "")
		require.NoError(t, err)
		assert.Equal(t, linkID, result.ID)
		assert.Equal(t, "personal", result.Scope)
		assert.Nil(t, result.WorkspaceID)
		assert.Equal(t, "me@example.test", result.CreatedByEmail)
		assert.Equal(t, "/", result.DestinationFolder)
		assert.Equal(t, "active", result.Status)
		assert.Nil(t, result.ExpiresAt)
		assert.Equal(t, int64(0), result.UploadCount)
		assert.Equal(t, "https://app.example.test/send/"+result.SharingToken, result.SharingLink)
	})

	t.Run("create validates folder and duration", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, _, _ := newSendMeMockService(ctrl)
		_, err := svc.CreatePersonalSendMeLink(context.Background(), uuid.New(), "me@example.test", "Inbox", "")
		assert.ErrorIs(t, err, ErrSendMeLinkInvalidDestinationFolder)
		_, err = svc.CreatePersonalSendMeLink(context.Background(), uuid.New(), "me@example.test", "/Inbox", "-1h")
		assert.ErrorIs(t, err, ErrSendMeLinkInvalidDuration)
	})

	t.Run("list returns only caller personal links with derived statuses", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		userID := uuid.New()
		now := time.Now()
		past := now.Add(-time.Hour)
		future := now.Add(time.Hour)
		lastUpload := now.Add(-time.Minute)
		q.EXPECT().ListPersonalSendMeLinks(gomock.Any(), userID).Return([]sqlc.ListPersonalSendMeLinksRow{
			{
				ID: uuid.New(), WorkspaceID: uuid.NullUUID{}, CreatedBy: userID,
				DestinationFolder: "/Inbox", SharingToken: "active",
				ExpiresAt: sql.NullTime{Time: future, Valid: true},
				CreatedAt: now, CreatorEmail: "me@example.test", UploadCount: 2, LastUploadedAt: lastUpload,
			},
			{
				ID: uuid.New(), WorkspaceID: uuid.NullUUID{}, CreatedBy: userID,
				DestinationFolder: "/", SharingToken: "expired",
				ExpiresAt: sql.NullTime{Time: past, Valid: true},
				CreatedAt: now.Add(-time.Hour), CreatorEmail: "me@example.test",
			},
			{
				ID: uuid.New(), WorkspaceID: uuid.NullUUID{}, CreatedBy: userID,
				DestinationFolder: "/", SharingToken: "revoked",
				CreatedAt: now.Add(-2 * time.Hour), CreatorEmail: "me@example.test",
				RevokedAt: sql.NullTime{Time: now, Valid: true},
			},
		}, nil)

		results, err := svc.ListPersonalSendMeLinks(context.Background(), userID)
		require.NoError(t, err)
		require.Len(t, results, 3)
		for _, result := range results {
			assert.Equal(t, "personal", result.Scope)
			assert.Nil(t, result.WorkspaceID)
			assert.Equal(t, userID, result.CreatedBy)
		}
		assert.Equal(t, "active", results[0].Status)
		assert.Equal(t, int64(2), results[0].UploadCount)
		require.NotNil(t, results[0].LastUploadedAt)
		assert.Equal(t, "expired", results[1].Status)
		assert.Equal(t, "revoked", results[2].Status)
		require.NotNil(t, results[2].RevokedAt)
	})

	t.Run("revoke owned link returns revoked result", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		userID, linkID := uuid.New(), uuid.New()
		now := time.Now()
		q.EXPECT().RevokePersonalSendMeLink(gomock.Any(), sqlc.RevokePersonalSendMeLinkParams{
			ActorID: uuid.NullUUID{UUID: userID, Valid: true},
			LinkID:  linkID,
		}).Return(sqlc.SendMeLink{ID: linkID}, nil)
		q.EXPECT().GetPersonalSendMeLinkByID(gomock.Any(), sqlc.GetPersonalSendMeLinkByIDParams{
			ID:        linkID,
			CreatedBy: userID,
		}).Return(sqlc.GetPersonalSendMeLinkByIDRow{
			ID: linkID, WorkspaceID: uuid.NullUUID{}, CreatedBy: userID,
			DestinationFolder: "/Inbox", SharingToken: "token",
			RevokedAt: sql.NullTime{Time: now, Valid: true},
			CreatedAt: now.Add(-time.Hour), CreatorEmail: "me@example.test", UploadCount: 1, LastUploadedAt: now,
		}, nil)

		result, err := svc.RevokePersonalSendMeLink(context.Background(), linkID, userID)
		require.NoError(t, err)
		assert.Equal(t, "personal", result.Scope)
		assert.Nil(t, result.WorkspaceID)
		assert.Equal(t, "revoked", result.Status)
		require.NotNil(t, result.RevokedAt)
	})

	t.Run("revoke other owner or missing is not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		userID, linkID := uuid.New(), uuid.New()
		q.EXPECT().RevokePersonalSendMeLink(gomock.Any(), sqlc.RevokePersonalSendMeLinkParams{
			ActorID: uuid.NullUUID{UUID: userID, Valid: true},
			LinkID:  linkID,
		}).Return(sqlc.SendMeLink{}, sql.ErrNoRows)
		_, err := svc.RevokePersonalSendMeLink(context.Background(), linkID, userID)
		assert.ErrorIs(t, err, ErrSendMeLinkNotFound)
	})

	t.Run("uploads history maps personal file id", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		userID, linkID := uuid.New(), uuid.New()
		uploadID, versionID := uuid.New(), uuid.New()
		now := time.Now()
		q.EXPECT().GetPersonalSendMeLinkByID(gomock.Any(), sqlc.GetPersonalSendMeLinkByIDParams{
			ID: linkID, CreatedBy: userID,
		}).Return(sqlc.GetPersonalSendMeLinkByIDRow{ID: linkID, WorkspaceID: uuid.NullUUID{}, CreatedBy: userID}, nil)
		q.EXPECT().ListSendMeLinkUploads(gomock.Any(), linkID).Return([]sqlc.ListSendMeLinkUploadsRow{
			{
				ID: uploadID, LinkID: linkID,
				PersonalFileID: sql.NullInt32{Int32: 7, Valid: true},
				FileVersionID:  uuid.NullUUID{UUID: versionID, Valid: true},
				FileName:       "report.pdf", Size: 42, UploadedAt: now,
			},
		}, nil)

		results, err := svc.ListPersonalSendMeLinkUploads(context.Background(), linkID, userID)
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, uploadID, results[0].ID)
		assert.Equal(t, "report.pdf", results[0].FileName)
		require.NotNil(t, results[0].PersonalFileID)
		assert.Equal(t, int32(7), *results[0].PersonalFileID)
		assert.Empty(t, results[0].WorkspaceFileID)
		assert.Equal(t, versionID.String(), results[0].FileVersionID)
	})

	t.Run("uploads history for other owner is not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		otherID, linkID := uuid.New(), uuid.New()
		q.EXPECT().GetPersonalSendMeLinkByID(gomock.Any(), sqlc.GetPersonalSendMeLinkByIDParams{
			ID: linkID, CreatedBy: otherID,
		}).Return(sqlc.GetPersonalSendMeLinkByIDRow{}, sql.ErrNoRows)
		_, err := svc.ListPersonalSendMeLinkUploads(context.Background(), linkID, otherID)
		assert.ErrorIs(t, err, ErrSendMeLinkNotFound)
	})
}

func TestSendMeService_PersonalPublicInfo(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, _ := newSendMeMockService(ctrl)
	ownerID := uuid.New()
	row := personalSendMeLinkByTokenRow(ownerID)
	row.MaxFileSizeBytes = 2048
	row.DestinationFolder = "/Inbox"
	q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(row, nil)

	info, err := svc.GetPublicSendMeInfo(context.Background(), "token")
	require.NoError(t, err)
	assert.Equal(t, "personal", info.Scope)
	assert.Equal(t, "active", info.Status)
	assert.Equal(t, "/Inbox", info.DestinationFolder)
	assert.Equal(t, "", info.WorkspaceName)
	assert.Equal(t, int64(2048), info.MaxFileSizeBytes)
}

func TestSendMeService_PersonalInitUpload(t *testing.T) {
	for _, tc := range []struct {
		name     string
		folder   string
		fileName string
		wantPath string
	}{
		{name: "folder path", folder: "/Inbox", fileName: "report.pdf", wantPath: "Inbox/report.pdf"},
		{name: "root path", folder: "/", fileName: "report.pdf", wantPath: "report.pdf"},
		{name: "nested folder path", folder: "/Projects/2026", fileName: "report.pdf", wantPath: "Projects/2026/report.pdf"},
	} {
		t.Run(tc.name+" stores personal bucket and full path", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			svc, q, storage := newSendMeMockService(ctrl)
			ownerID := uuid.New()
			link := personalSendMeLinkByTokenRow(ownerID)
			link.DestinationFolder = tc.folder
			link.MaxFileSizeBytes = 0
			uploadID := uuid.New()
			storageUploadID := "storage-upload-1"
			var storageMapping uuid.UUID

			q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
			q.EXPECT().CheckUploadQuotaIncoming(gomock.Any(), sqlc.CheckUploadQuotaIncomingParams{
				ID: ownerID, Size: 10, FileName: tc.wantPath,
			}).Return(sqlc.CheckUploadQuotaIncomingRow{}, nil)
			storage.EXPECT().GetBucketBaseName().Return("fluxsend")
			q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
				Return(sql.NullString{Valid: true, String: "personal-bucket"}, nil)
			storage.EXPECT().CreateMultipartUpload(gomock.Any(), "personal-bucket", gomock.Any(), "application/pdf").
				DoAndReturn(func(_ context.Context, _ string, key string, _ string) (*string, error) {
					parsed, err := uuid.Parse(key)
					require.NoError(t, err)
					storageMapping = parsed
					return &storageUploadID, nil
				})
			q.EXPECT().CreateFileUpload(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, params sqlc.CreateFileUploadParams) (sqlc.FileUpload, error) {
					assert.Equal(t, ownerID, params.OwnerID)
					assert.Equal(t, uuid.NullUUID{}, params.WorkspaceID)
					assert.Equal(t, "/", params.Path)
					assert.Equal(t, tc.wantPath, params.FileName)
					assert.Equal(t, storageMapping, params.StorageMapping)
					assert.Equal(t, "s3", params.StorageBackend)
					assert.Equal(t, storageUploadID, params.StorageUploadID.String)
					assert.Equal(t, "application/pdf", params.FileType.String)
					assert.Equal(t, int64(10), params.ExpectedSize)
					assert.Equal(t, "uploading", params.Status)
					return sqlc.FileUpload{
						ID: uploadID, OwnerID: params.OwnerID, WorkspaceID: params.WorkspaceID,
						Path: params.Path, FileName: params.FileName, StorageMapping: params.StorageMapping,
						StorageUploadID: params.StorageUploadID, FileType: params.FileType,
						ExpectedSize: params.ExpectedSize, Status: params.Status,
					}, nil
				})
			q.EXPECT().CreateSendMeUploadSession(gomock.Any(), sqlc.CreateSendMeUploadSessionParams{
				UploadID: uploadID, LinkID: link.ID,
			}).Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: link.ID}, nil)

			result, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{
				FileName: tc.fileName, ContentType: "application/pdf", Size: 10,
			})
			require.NoError(t, err)
			assert.Equal(t, uploadID.String(), result.UploadId)
			assert.Positive(t, result.ChunkSize)
		})
	}

	t.Run("enforces creator plan max file size", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		ownerID := uuid.New()
		link := personalSendMeLinkByTokenRow(ownerID)
		link.MaxFileSizeBytes = 100
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)

		_, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{FileName: "a.txt", Size: 101})
		assert.ErrorIs(t, err, ErrSendMeLinkFileTooLarge)
		var tooLarge *SendMeFileTooLargeError
		require.True(t, errors.As(err, &tooLarge))
		assert.Equal(t, int64(100), tooLarge.MaxFileSizeBytes)
	})

	for _, tc := range []struct {
		name    string
		row     sqlc.CheckUploadQuotaIncomingRow
		wantErr error
	}{
		{name: "files quota", row: sqlc.CheckUploadQuotaIncomingRow{FilesExceeded: true}, wantErr: ErrFileQuotaExceeded},
		{name: "daily quota", row: sqlc.CheckUploadQuotaIncomingRow{DailyExceeded: true}, wantErr: ErrDailyUploadQuotaExceeded},
		{name: "storage quota", row: sqlc.CheckUploadQuotaIncomingRow{StorageExceeded: true}, wantErr: ErrStorageQuotaExceeded},
	} {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			svc, q, _ := newSendMeMockService(ctrl)
			ownerID := uuid.New()
			link := personalSendMeLinkByTokenRow(ownerID)
			link.MaxFileSizeBytes = 0
			q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
			q.EXPECT().CheckUploadQuotaIncoming(gomock.Any(), sqlc.CheckUploadQuotaIncomingParams{
				ID: ownerID, Size: 10, FileName: "Inbox/a.txt",
			}).Return(tc.row, nil)

			_, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{
				FileName: "a.txt", ContentType: "text/plain", Size: 10,
			})
			assert.ErrorIs(t, err, tc.wantErr)
			if tc.wantErr == ErrStorageQuotaExceeded {
				var storageErr *StorageQuotaError
				assert.False(t, errors.As(err, &storageErr))
			}
		})
	}
}

func TestSendMeService_PersonalUploadPartAndIsolation(t *testing.T) {
	t.Run("part uses personal bucket and object key", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, storage := newSendMeMockService(ctrl)
		ownerID, uploadID, storageMapping := uuid.New(), uuid.New(), uuid.New()
		link := personalSendMeLinkByTokenRow(ownerID)
		link.MaxFileSizeBytes = 0
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).
			Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: link.ID}, nil)
		q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
			ID: uploadID, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{},
			StorageUploadID: sql.NullString{Valid: true, String: "storage-upload-1"},
			StorageMapping:  storageMapping, Status: "uploading",
		}, nil)
		storage.EXPECT().GetBucketBaseName().Return("fluxsend")
		q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
			Return(sql.NullString{Valid: true, String: "personal-bucket"}, nil)
		storage.EXPECT().UploadPart(
			gomock.Any(), "personal-bucket", storageMapping.String(),
			"storage-upload-1", int32(1), gomock.Any(), int64(4),
		).Return(&storagetypes.UploadPartResult{
			PartNumber: 1, Size: 4, StorageMetadata: map[string]any{"etag": "etag-1"},
		}, nil)
		q.EXPECT().SaveFileUploadPart(gomock.Any(), gomock.Any()).Return(int64(4), nil)

		result, err := svc.UploadSendMePart(
			context.Background(), "token", uploadID.String(), 1,
			io.NopCloser(strings.NewReader("part")), 4,
		)
		require.NoError(t, err)
		assert.Equal(t, int32(1), result.PartNumber)
		assert.Equal(t, int64(4), result.Size)
	})

	t.Run("part rejects upload owned by another user", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		ownerID, uploadID := uuid.New(), uuid.New()
		link := personalSendMeLinkByTokenRow(ownerID)
		link.MaxFileSizeBytes = 0
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).
			Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: link.ID}, nil)
		q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
			ID: uploadID, OwnerID: uuid.New(), WorkspaceID: uuid.NullUUID{}, Status: "uploading",
		}, nil)

		_, err := svc.UploadSendMePart(
			context.Background(), "token", uploadID.String(), 1,
			io.NopCloser(strings.NewReader("part")), 4,
		)
		assert.ErrorIs(t, err, ErrSendMeLinkUploadNotFound)
	})

	t.Run("part rejects upload session bound to another link", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		ownerID, uploadID := uuid.New(), uuid.New()
		link := personalSendMeLinkByTokenRow(ownerID)
		link.MaxFileSizeBytes = 0
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).
			Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: uuid.New()}, nil)

		_, err := svc.UploadSendMePart(
			context.Background(), "token", uploadID.String(), 1,
			io.NopCloser(strings.NewReader("part")), 4,
		)
		assert.ErrorIs(t, err, ErrSendMeLinkUploadNotFound)
	})
}

func TestSendMeService_PersonalCompleteUpload_PublishesVersionHistoryAndOperation(t *testing.T) {
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc, mock := newSendMeSQLServiceWithOperations(t, storage)
	linkID, ownerID, uploadID, storageMapping := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	fileID := int32(7)
	now := time.Now()
	metadata, err := json.Marshal(map[string]any{"etag": "etag-1"})
	require.NoError(t, err)

	mock.ExpectQuery("GetSendMeLinkByToken").WithArgs("token").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "created_by", "destination_folder", "sharing_token",
			"expires_at", "revoked_at", "revoked_by", "created_at", "workspace_name", "max_file_size_bytes",
		}).AddRow(linkID, nil, ownerID, "/Inbox", "token", nil, nil, nil, now, "", int64(1000)))
	mock.ExpectQuery("GetSendMeUploadSession").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"upload_id", "link_id", "created_at"}).AddRow(uploadID, linkID, now))
	mock.ExpectQuery("GetFileUploadById").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows(sendMeCompleteUploadColumns()).AddRow(
			uploadID, ownerID, "s3", "storage-upload-1", storageMapping,
			"Inbox/report.pdf", "application/pdf", int64(8), int64(0), "uploading",
			now, now, nil, "/", nil,
		))
	mock.ExpectQuery("ListFileUploadPartsByUploadID").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "upload_id", "part_number", "storage_metadata", "size", "created_at"}).
			AddRow(uuid.New(), uploadID, int32(1), metadata, int64(8), now))

	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery("GetUserBucketById").
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow("personal-bucket"))
	storage.EXPECT().CompleteMultipartUpload(
		gomock.Any(), "personal-bucket", storageMapping.String(), "storage-upload-1", gomock.Any(),
	).Return(&storagetypes.CompleteMultipartUploadResult{ETag: "multipart-etag"}, nil)

	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WithArgs(ownerID, int64(8), "Inbox/report.pdf").
		WillReturnRows(sqlmock.NewRows([]string{
			"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes",
			"history_bytes", "total_bytes", "max_total_storage_bytes",
		}).AddRow(false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("LockFileByOwnerAndName").
		WithArgs(ownerID, "Inbox/report.pdf").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("InsertFile").
		WithArgs(
			ownerID, "Inbox/report.pdf", sql.NullString{Valid: true, String: "application/pdf"},
			sql.NullInt64{Valid: true, Int64: 8}, "multipart-etag", nonEmptyStringMatcher{}, storageMapping,
		).
		WillReturnRows(fileSQLRows(sqlc.File{
			ID: fileID, FileName: "Inbox/report.pdf",
			FileType:    sql.NullString{Valid: true, String: "application/pdf"},
			Size:        sql.NullInt64{Valid: true, Int64: 8},
			Md5Checksum: "multipart-etag", OwnerID: ownerID,
			StorageMapping: storageMapping, CreatedAt: now,
		}))
	mock.ExpectQuery("InsertFileVersion").
		WillReturnRows(fileVersionSQLRows(storageMapping, fileID, 1, storageMapping.String(), 8, "multipart-etag", true, now))
	mock.ExpectQuery("CompleteFileUploadWithVersion").
		WithArgs(uploadID, int64(8), uuid.NullUUID{UUID: storageMapping, Valid: true}).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uploadID))
	mock.ExpectQuery("InsertSendMeLinkUpload").
		WithArgs(
			linkID,
			uuid.NullUUID{},
			sql.NullInt32{Int32: fileID, Valid: true},
			uuid.NullUUID{UUID: uploadID, Valid: true},
			uuid.NullUUID{UUID: storageMapping, Valid: true},
			"report.pdf", int64(8),
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "link_id", "workspace_file_id", "file_upload_id", "file_version_id",
			"file_name", "size", "uploaded_at", "personal_file_id",
		}).AddRow(
			uuid.New(), linkID, uuid.NullUUID{}, uuid.NullUUID{UUID: uploadID, Valid: true},
			uuid.NullUUID{UUID: storageMapping, Valid: true}, "report.pdf", int64(8), now,
			sql.NullInt32{Int32: fileID, Valid: true},
		))
	mock.ExpectQuery("GetPersonalFileVersionByID").WithArgs(storageMapping).
		WillReturnRows(fileVersionSQLRows(storageMapping, fileID, 1, storageMapping.String(), 8, "multipart-etag", true, now))
	mock.ExpectExec("InsertVersionOperation").
		WithArgs(
			sql.NullInt32{Int32: fileID, Valid: true},
			uuid.NullUUID{},
			uuid.NullUUID{},
			uuid.NullUUID{},
			"worker",
			"send_me_link",
			"",
			"upload_complete",
			uuid.NullUUID{},
			uuid.NullUUID{UUID: storageMapping, Valid: true},
			sql.NullInt32{},
			sql.NullInt32{Int32: 1, Valid: true},
			"succeeded",
			"upload_published",
			"send_me_link",
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
		).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	result, err := svc.CompleteSendMeUpload(context.Background(), "token", uploadID.String())
	require.NoError(t, err)
	assert.Equal(t, uploadID.String(), result.UploadId)
	assert.Equal(t, "Inbox/report.pdf", result.FileName)
	assert.Equal(t, "multipart-etag", result.Md5Checksum)
	assert.Equal(t, int64(8), result.Size)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSendMeService_PersonalCompleteUpload_CompletedRetry(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, _ := newSendMeMockService(ctrl)
	ownerID, uploadID, versionID, linkID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	fileID := int32(9)
	link := personalSendMeLinkByTokenRow(ownerID)
	link.ID = linkID
	upload := sqlc.FileUpload{
		ID: uploadID, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{},
		FileName: "Inbox/report.pdf", Status: "completed",
		ResultVersionID: uuid.NullUUID{UUID: versionID, Valid: true},
	}
	q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
	q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).
		Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: linkID}, nil)
	q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(upload, nil)
	q.EXPECT().GetPersonalFileVersionByID(gomock.Any(), versionID).Return(sqlc.FileVersion{
		ID: versionID, PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
		Size: 12, Checksum: sql.NullString{Valid: true, String: "published-checksum"},
	}, nil)
	q.EXPECT().GetFileByOwnerAndID(gomock.Any(), sqlc.GetFileByOwnerAndIDParams{
		OwnerID: ownerID, ID: fileID,
	}).Return(sqlc.File{ID: fileID, FileName: "Inbox/report.pdf", OwnerID: ownerID}, nil)

	result, err := svc.CompleteSendMeUpload(context.Background(), "token", uploadID.String())
	require.NoError(t, err)
	assert.Equal(t, "Inbox/report.pdf", result.FileName)
	assert.Equal(t, "published-checksum", result.Md5Checksum)
	assert.Equal(t, int64(12), result.Size)
}

func TestSendMeService_PersonalCompleteUpload_LegacyRetryFallback(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, _ := newSendMeMockService(ctrl)
	ownerID, uploadID, linkID, storageMapping := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	fileID := int32(11)
	link := personalSendMeLinkByTokenRow(ownerID)
	link.ID = linkID
	upload := sqlc.FileUpload{
		ID: uploadID, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{},
		FileName: "Inbox/legacy.pdf", UploadedSize: 7, Status: "completed",
	}
	q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
	q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).
		Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: linkID}, nil)
	q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(upload, nil)
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), sqlc.GetFileByOwnerAndNameParams{
		OwnerID: ownerID, FileName: "Inbox/legacy.pdf",
	}).Return(sqlc.GetFileByOwnerAndNameRow{
		ID: fileID, FileName: "Inbox/legacy.pdf", Md5Checksum: "legacy-md5", StorageMapping: storageMapping,
	}, nil)

	result, err := svc.CompleteSendMeUpload(context.Background(), "token", uploadID.String())
	require.NoError(t, err)
	assert.Equal(t, "Inbox/legacy.pdf", result.FileName)
	assert.Equal(t, "legacy-md5", result.Md5Checksum)
	assert.Equal(t, int64(7), result.Size)
}

func TestSendMeService_PersonalCompleteUpload_QuotaFailureCleansUpPersonalObject(t *testing.T) {
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc, mock := newSendMeSQLService(t, storage)
	linkID, ownerID, uploadID, storageMapping := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Now()
	metadata := json.RawMessage(`{"etag":"etag-1"}`)

	mock.ExpectQuery("GetSendMeLinkByToken").WithArgs("token").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "created_by", "destination_folder", "sharing_token",
			"expires_at", "revoked_at", "revoked_by", "created_at", "workspace_name", "max_file_size_bytes",
		}).AddRow(linkID, nil, ownerID, "/Inbox", "token", nil, nil, nil, now, "", int64(0)))
	mock.ExpectQuery("GetSendMeUploadSession").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"upload_id", "link_id", "created_at"}).AddRow(uploadID, linkID, now))
	mock.ExpectQuery("GetFileUploadById").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows(sendMeCompleteUploadColumns()).AddRow(
			uploadID, ownerID, "s3", "storage-upload-1", storageMapping,
			"Inbox/report.pdf", "application/pdf", int64(8), int64(0), "uploading",
			now, now, nil, "/", nil,
		))
	mock.ExpectQuery("ListFileUploadPartsByUploadID").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "upload_id", "part_number", "storage_metadata", "size", "created_at"}).
			AddRow(uuid.New(), uploadID, int32(1), metadata, int64(8), now))
	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery("GetUserBucketById").
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow("personal-bucket"))
	storage.EXPECT().CompleteMultipartUpload(
		gomock.Any(), "personal-bucket", storageMapping.String(), "storage-upload-1", gomock.Any(),
	).Return(&storagetypes.CompleteMultipartUploadResult{ETag: "multipart-etag"}, nil)
	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WithArgs(ownerID, int64(8), "Inbox/report.pdf").
		WillReturnRows(sqlmock.NewRows([]string{
			"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes",
			"history_bytes", "total_bytes", "max_total_storage_bytes",
		}).AddRow(true, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("FailFileUpload").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows(sendMeCompleteUploadColumns()).AddRow(
			uploadID, ownerID, "s3", "storage-upload-1", storageMapping,
			"Inbox/report.pdf", "application/pdf", int64(8), int64(0), "failed",
			now, now, nil, "/", nil,
		))
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), storageMapping.String(), "personal-bucket").
		Return(nil)
	mock.ExpectRollback()

	_, err := svc.CompleteSendMeUpload(context.Background(), "token", uploadID.String())
	assert.ErrorIs(t, err, ErrFileQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSendMeService_PersonalAbortUpload_CleansUpPersonalBucket(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, storage := newSendMeMockService(ctrl)
	ownerID, uploadID, storageMapping := uuid.New(), uuid.New(), uuid.New()
	link := personalSendMeLinkByTokenRow(ownerID)
	q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
	q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).
		Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: link.ID}, nil)
	q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
		ID: uploadID, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{},
		StorageUploadID: sql.NullString{Valid: true, String: "storage-upload-1"},
		StorageMapping:  storageMapping, Status: "uploading",
	}, nil)
	q.EXPECT().AbortFileUpload(gomock.Any(), uploadID).Return(sqlc.FileUpload{
		ID: uploadID, OwnerID: ownerID, WorkspaceID: uuid.NullUUID{},
		StorageUploadID: sql.NullString{Valid: true, String: "storage-upload-1"},
		StorageMapping:  storageMapping, Status: "aborted", UploadedSize: 4,
	}, nil)
	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
		Return(sql.NullString{Valid: true, String: "personal-bucket"}, nil)
	storage.EXPECT().AbortMultipartUpload(
		gomock.Any(), "personal-bucket", storageMapping.String(), "storage-upload-1",
	).Return(nil)
	q.EXPECT().DeleteFileUploadPartsByUploadID(gomock.Any(), uploadID).Return(nil)

	result, err := svc.AbortSendMeUpload(context.Background(), "token", uploadID.String())
	require.NoError(t, err)
	assert.Equal(t, "aborted", result.Status)
	assert.Equal(t, int64(4), result.UploadedSize)
}

func TestSendMeService_PersonalTokenStatusesRejectAllUploadSteps(t *testing.T) {
	now := time.Now()
	states := []struct {
		name  string
		apply func(*sqlc.GetSendMeLinkByTokenRow)
		want  error
	}{
		{
			name: "expired",
			apply: func(row *sqlc.GetSendMeLinkByTokenRow) {
				row.ExpiresAt = sql.NullTime{Time: now.Add(-time.Minute), Valid: true}
			},
			want: ErrSendMeLinkExpired,
		},
		{
			name: "revoked",
			apply: func(row *sqlc.GetSendMeLinkByTokenRow) {
				row.RevokedAt = sql.NullTime{Time: now, Valid: true}
			},
			want: ErrSendMeLinkRevoked,
		},
	}
	steps := []struct {
		name string
		call func(context.Context, SendMeService, string) error
	}{
		{
			name: "init",
			call: func(ctx context.Context, svc SendMeService, token string) error {
				_, err := svc.InitSendMeUpload(ctx, token, SendMeUploadInitInput{FileName: "a.txt", Size: 1})
				return err
			},
		},
		{
			name: "part",
			call: func(ctx context.Context, svc SendMeService, token string) error {
				_, err := svc.UploadSendMePart(
					ctx, token, uuid.NewString(), 1,
					io.NopCloser(strings.NewReader("part")), 4,
				)
				return err
			},
		},
		{
			name: "complete",
			call: func(ctx context.Context, svc SendMeService, token string) error {
				_, err := svc.CompleteSendMeUpload(ctx, token, uuid.NewString())
				return err
			},
		},
		{
			name: "abort",
			call: func(ctx context.Context, svc SendMeService, token string) error {
				_, err := svc.AbortSendMeUpload(ctx, token, uuid.NewString())
				return err
			},
		},
	}
	for _, state := range states {
		for _, step := range steps {
			t.Run(state.name+" rejects "+step.name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				svc, q, _ := newSendMeMockService(ctrl)
				row := personalSendMeLinkByTokenRow(uuid.New())
				state.apply(&row)
				q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(row, nil)
				err := step.call(context.Background(), svc, "token")
				assert.ErrorIs(t, err, state.want)
			})
		}
	}
}

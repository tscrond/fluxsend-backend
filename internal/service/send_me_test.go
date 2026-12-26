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

func newSendMeMockService(ctrl *gomock.Controller) (SendMeService, *mocks.MockQuerier, *mocks.MockObjectStorage) {
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc := NewSendMeService(
		zap.NewNop().Sugar(), q, nil, storage,
		"https://api.example.test", "https://app.example.test", nil,
	)
	return svc, q, storage
}

func newSendMeSQLService(t *testing.T, storage *mocks.MockObjectStorage) (SendMeService, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewSendMeService(
		zap.NewNop().Sugar(), repository.Queries(), repository, storage,
		"https://api.example.test", "https://app.example.test", nil,
	)
	return svc, mock
}

func sendMeNullWorkspace(id uuid.UUID) uuid.NullUUID {
	return uuid.NullUUID{UUID: id, Valid: true}
}

func sendMeLinkByTokenRow() sqlc.GetSendMeLinkByTokenRow {
	workspaceID := uuid.New()
	return sqlc.GetSendMeLinkByTokenRow{
		ID:                uuid.New(),
		WorkspaceID:       sendMeNullWorkspace(workspaceID),
		CreatedBy:         uuid.New(),
		DestinationFolder: "/Inbox",
		SharingToken:      "token",
		WorkspaceName:     "Team",
		MaxFileSizeBytes:  1000,
	}
}

func TestSendMeService_CreateLink_DefaultFolderAndNoExpiry(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, _ := newSendMeMockService(ctrl)
	workspaceID, actorID, linkID := uuid.New(), uuid.New(), uuid.New()
	now := time.Now()
	q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), sqlc.GetWorkspaceSharePermissionParams{
		WorkspaceID: workspaceID, UserID: actorID,
	}).Return(true, nil)
	q.EXPECT().CreateSendMeLink(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params sqlc.CreateSendMeLinkParams) (sqlc.SendMeLink, error) {
			assert.Equal(t, uuid.NullUUID{UUID: workspaceID, Valid: true}, params.WorkspaceID)
			assert.Equal(t, actorID, params.CreatedBy)
			assert.Equal(t, "/", params.DestinationFolder)
			assert.NotEmpty(t, params.SharingToken)
			assert.False(t, params.ExpiresAt.Valid)
			return sqlc.SendMeLink{
				ID:                linkID,
				WorkspaceID:       uuid.NullUUID{UUID: workspaceID, Valid: true},
				CreatedBy:         actorID,
				DestinationFolder: "/",
				SharingToken:      params.SharingToken,
				CreatedAt:         now,
			}, nil
		})

	result, err := svc.CreateSendMeLink(context.Background(), SendMeLinkCreateInput{
		WorkspaceID: workspaceID,
		ActorID:     actorID,
		ActorEmail:  "owner@example.test",
	})
	require.NoError(t, err)
	assert.Equal(t, "active", result.Status)
	assert.Equal(t, "workspace", result.Scope)
	require.NotNil(t, result.WorkspaceID)
	assert.Equal(t, workspaceID, *result.WorkspaceID)
	assert.Equal(t, "/", result.DestinationFolder)
	assert.Equal(t, "owner@example.test", result.CreatedByEmail)
	assert.Equal(t, 0, int(result.UploadCount))
	assert.Nil(t, result.ExpiresAt)
	assert.Nil(t, result.RevokedAt)
	assert.Nil(t, result.LastUploadedAt)
	assert.Equal(t, "https://app.example.test/send/"+result.SharingToken, result.SharingLink)
}

func TestSendMeService_CreateLink_WithExpiryAndFallbackEndpoint(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc := NewSendMeService(zap.NewNop().Sugar(), q, nil, storage, "https://api.example.test/", "", nil)
	workspaceID, actorID, linkID := uuid.New(), uuid.New(), uuid.New()
	q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), gomock.Any()).Return(true, nil)
	q.EXPECT().CreateSendMeLink(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params sqlc.CreateSendMeLinkParams) (sqlc.SendMeLink, error) {
			assert.Equal(t, "/Inbox", params.DestinationFolder)
			require.True(t, params.ExpiresAt.Valid)
			assert.True(t, params.ExpiresAt.Time.After(time.Now()))
			return sqlc.SendMeLink{
				ID:                linkID,
				WorkspaceID:       uuid.NullUUID{UUID: workspaceID, Valid: true},
				CreatedBy:         actorID,
				DestinationFolder: "/Inbox",
				SharingToken:      params.SharingToken,
				ExpiresAt:         params.ExpiresAt,
				CreatedAt:         time.Now(),
			}, nil
		})

	result, err := svc.CreateSendMeLink(context.Background(), SendMeLinkCreateInput{
		WorkspaceID: workspaceID, ActorID: actorID, ActorEmail: "a@example.test",
		DestinationFolder: "/Inbox", Duration: "24h",
	})
	require.NoError(t, err)
	assert.Equal(t, "active", result.Status)
	require.NotNil(t, result.ExpiresAt)
	assert.Equal(t, "https://api.example.test/send/"+result.SharingToken, result.SharingLink)
}

func TestSendMeService_CreateLink_ValidationAndPermission(t *testing.T) {
	invalidFolders := []string{
		"inbox", "/Inbox/", "//", "/a//b", "/a/./b", "/a/../b",
		string([]byte{'/', 0}), "/" + strings.Repeat("a", 1024),
		string([]byte{'/', 0xff}),
	}
	for _, folder := range invalidFolders {
		t.Run("folder "+folder, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			svc, _, _ := newSendMeMockService(ctrl)
			_, err := svc.CreateSendMeLink(context.Background(), SendMeLinkCreateInput{
				WorkspaceID: uuid.New(), ActorID: uuid.New(), DestinationFolder: folder,
			})
			assert.ErrorIs(t, err, ErrSendMeLinkInvalidDestinationFolder)
		})
	}

	for _, duration := range []string{"0h", "-1h", "24x", "abc"} {
		t.Run("duration "+duration, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			svc, _, _ := newSendMeMockService(ctrl)
			_, err := svc.CreateSendMeLink(context.Background(), SendMeLinkCreateInput{
				WorkspaceID: uuid.New(), ActorID: uuid.New(), Duration: duration,
			})
			assert.ErrorIs(t, err, ErrSendMeLinkInvalidDuration)
		})
	}

	t.Run("permission denied", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		workspaceID, actorID := uuid.New(), uuid.New()
		q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), sqlc.GetWorkspaceSharePermissionParams{
			WorkspaceID: workspaceID, UserID: actorID,
		}).Return(false, nil)
		_, err := svc.CreateSendMeLink(context.Background(), SendMeLinkCreateInput{
			WorkspaceID: workspaceID, ActorID: actorID,
		})
		assert.ErrorIs(t, err, ErrWsForbidden)
	})

	t.Run("missing membership denied", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), gomock.Any()).Return(false, sql.ErrNoRows)
		_, err := svc.CreateSendMeLink(context.Background(), SendMeLinkCreateInput{
			WorkspaceID: uuid.New(), ActorID: uuid.New(),
		})
		assert.ErrorIs(t, err, ErrWsForbidden)
	})
}

func TestSendMeService_ListLinks_StatusesAndPermission(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, _ := newSendMeMockService(ctrl)
	workspaceID, actorID := uuid.New(), uuid.New()
	now := time.Now()
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)
	lastUpload := now.Add(-2 * time.Minute)

	q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), sqlc.GetWorkspaceSharePermissionParams{
		WorkspaceID: workspaceID, UserID: actorID,
	}).Return(true, nil)
	q.EXPECT().ListSendMeLinks(gomock.Any(), sqlc.ListSendMeLinksParams{
		WorkspaceID: sendMeNullWorkspace(workspaceID), ActorID: actorID,
	}).Return([]sqlc.ListSendMeLinksRow{
		{
			ID: uuid.New(), WorkspaceID: sendMeNullWorkspace(workspaceID), CreatedBy: uuid.New(),
			DestinationFolder: "/", SharingToken: "active", ExpiresAt: sql.NullTime{Time: future, Valid: true},
			CreatedAt: now, CreatorEmail: "creator@test", UploadCount: 2, LastUploadedAt: lastUpload,
		},
		{
			ID: uuid.New(), WorkspaceID: sendMeNullWorkspace(workspaceID), CreatedBy: uuid.New(),
			DestinationFolder: "/docs", SharingToken: "expired", ExpiresAt: sql.NullTime{Time: past, Valid: true},
			CreatedAt: now.Add(-time.Hour), CreatorEmail: "creator@test",
		},
		{
			ID: uuid.New(), WorkspaceID: sendMeNullWorkspace(workspaceID), CreatedBy: uuid.New(),
			DestinationFolder: "/docs", SharingToken: "revoked",
			ExpiresAt: sql.NullTime{Time: past, Valid: true}, RevokedAt: sql.NullTime{Time: now, Valid: true},
			CreatedAt: now.Add(-2 * time.Hour), CreatorEmail: "creator@test", UploadCount: 1, LastUploadedAt: lastUpload,
		},
	}, nil)

	result, err := svc.ListSendMeLinks(context.Background(), workspaceID, actorID)
	require.NoError(t, err)
	require.Len(t, result, 3)
	assert.Equal(t, "workspace", result[0].Scope)
	require.NotNil(t, result[0].WorkspaceID)
	assert.Equal(t, workspaceID, *result[0].WorkspaceID)
	assert.Equal(t, "active", result[0].Status)
	assert.Equal(t, int64(2), result[0].UploadCount)
	require.NotNil(t, result[0].LastUploadedAt)
	assert.Equal(t, "expired", result[1].Status)
	assert.Nil(t, result[1].LastUploadedAt)
	assert.Equal(t, "revoked", result[2].Status)
	require.NotNil(t, result[2].RevokedAt)

	t.Run("permission denied", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), gomock.Any()).Return(false, nil)
		_, err := svc.ListSendMeLinks(context.Background(), workspaceID, actorID)
		assert.ErrorIs(t, err, ErrWsForbidden)
	})
}

func TestSendMeService_RevokeLink(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, _ := newSendMeMockService(ctrl)
	workspaceID, actorID, linkID := uuid.New(), uuid.New(), uuid.New()
	now := time.Now()
	q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), sqlc.GetWorkspaceSharePermissionParams{
		WorkspaceID: workspaceID, UserID: actorID,
	}).Return(true, nil)
	q.EXPECT().RevokeSendMeLink(gomock.Any(), sqlc.RevokeSendMeLinkParams{
		ActorID:     uuid.NullUUID{UUID: actorID, Valid: true},
		LinkID:      linkID,
		WorkspaceID: sendMeNullWorkspace(workspaceID),
	}).Return(sqlc.SendMeLink{ID: linkID}, nil)
	q.EXPECT().GetSendMeLinkByID(gomock.Any(), sqlc.GetSendMeLinkByIDParams{
		ID: linkID, WorkspaceID: sendMeNullWorkspace(workspaceID),
	}).Return(sqlc.GetSendMeLinkByIDRow{
		ID: linkID, WorkspaceID: sendMeNullWorkspace(workspaceID), CreatedBy: uuid.New(),
		DestinationFolder: "/", SharingToken: "token", RevokedAt: sql.NullTime{Time: now, Valid: true},
		CreatedAt: now.Add(-time.Hour), CreatorEmail: "creator@test", UploadCount: 1, LastUploadedAt: now,
	}, nil)

	result, err := svc.RevokeSendMeLink(context.Background(), workspaceID, linkID, actorID)
	require.NoError(t, err)
	assert.Equal(t, "workspace", result.Scope)
	require.NotNil(t, result.WorkspaceID)
	assert.Equal(t, workspaceID, *result.WorkspaceID)
	assert.Equal(t, "revoked", result.Status)
	require.NotNil(t, result.RevokedAt)
	assert.Equal(t, "creator@test", result.CreatedByEmail)
	assert.Equal(t, int64(1), result.UploadCount)

	t.Run("already revoked or missing", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), gomock.Any()).Return(true, nil)
		q.EXPECT().RevokeSendMeLink(gomock.Any(), gomock.Any()).Return(sqlc.SendMeLink{}, sql.ErrNoRows)
		_, err := svc.RevokeSendMeLink(context.Background(), workspaceID, linkID, actorID)
		assert.ErrorIs(t, err, ErrSendMeLinkNotFound)
	})

	t.Run("permission denied", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), gomock.Any()).Return(false, nil)
		_, err := svc.RevokeSendMeLink(context.Background(), workspaceID, linkID, actorID)
		assert.ErrorIs(t, err, ErrWsForbidden)
	})
}

func TestSendMeService_ListLinkUploads(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, _ := newSendMeMockService(ctrl)
	workspaceID, linkID, actorID, uploadID, fileID, versionID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Now()
	q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), gomock.Any()).Return(true, nil)
	q.EXPECT().GetSendMeLinkByID(gomock.Any(), sqlc.GetSendMeLinkByIDParams{
		ID: linkID, WorkspaceID: sendMeNullWorkspace(workspaceID),
	}).Return(sqlc.GetSendMeLinkByIDRow{ID: linkID, WorkspaceID: sendMeNullWorkspace(workspaceID)}, nil)
	q.EXPECT().ListSendMeLinkUploads(gomock.Any(), linkID).Return([]sqlc.ListSendMeLinkUploadsRow{
		{
			ID: uploadID, LinkID: linkID,
			WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
			FileVersionID:   uuid.NullUUID{UUID: versionID, Valid: true},
			FileName:        "report.pdf", Size: 42, UploadedAt: now,
		},
	}, nil)

	result, err := svc.ListSendMeLinkUploads(context.Background(), workspaceID, linkID, actorID)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, uploadID, result[0].ID)
	assert.Equal(t, "report.pdf", result[0].FileName)
	assert.Equal(t, fileID.String(), result[0].WorkspaceFileID)
	assert.Equal(t, versionID.String(), result[0].FileVersionID)

	t.Run("unknown workspace link", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), gomock.Any()).Return(true, nil)
		q.EXPECT().GetSendMeLinkByID(gomock.Any(), gomock.Any()).Return(sqlc.GetSendMeLinkByIDRow{}, sql.ErrNoRows)
		_, err := svc.ListSendMeLinkUploads(context.Background(), workspaceID, linkID, actorID)
		assert.ErrorIs(t, err, ErrSendMeLinkNotFound)
	})
}

func TestSendMeService_PublicInfoAndTokenStatuses(t *testing.T) {
	expired := time.Now().Add(-time.Minute)
	now := time.Now()

	t.Run("unknown token", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "missing").Return(sqlc.GetSendMeLinkByTokenRow{}, sql.ErrNoRows)
		_, err := svc.GetPublicSendMeInfo(context.Background(), "missing")
		assert.ErrorIs(t, err, ErrSendMeLinkNotFound)
	})

	t.Run("expired info still returns status and metadata", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(sqlc.GetSendMeLinkByTokenRow{
			ID: uuid.New(), WorkspaceID: sendMeNullWorkspace(uuid.New()), DestinationFolder: "/Inbox",
			SharingToken: "token", ExpiresAt: sql.NullTime{Time: expired, Valid: true},
			CreatedAt: now, WorkspaceName: "Team", MaxFileSizeBytes: 1234,
		}, nil)
		info, err := svc.GetPublicSendMeInfo(context.Background(), "token")
		require.NoError(t, err)
		assert.Equal(t, "expired", info.Status)
		assert.Equal(t, "workspace", info.Scope)
		assert.Equal(t, "/Inbox", info.DestinationFolder)
		assert.Equal(t, "Team", info.WorkspaceName)
		assert.Equal(t, int64(1234), info.MaxFileSizeBytes)
		require.NotNil(t, info.ExpiresAt)
	})

	t.Run("revoked status takes precedence", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(sqlc.GetSendMeLinkByTokenRow{
			ID: uuid.New(), WorkspaceID: sendMeNullWorkspace(uuid.New()), DestinationFolder: "/",
			SharingToken: "token", ExpiresAt: sql.NullTime{Time: expired, Valid: true},
			RevokedAt: sql.NullTime{Time: now, Valid: true}, CreatedAt: now,
		}, nil)
		info, err := svc.GetPublicSendMeInfo(context.Background(), "token")
		require.NoError(t, err)
		assert.Equal(t, "revoked", info.Status)
	})

	t.Run("active upload rejects expired and revoked tokens", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			row  sqlc.GetSendMeLinkByTokenRow
			want error
		}{
			{name: "expired", row: sqlc.GetSendMeLinkByTokenRow{ExpiresAt: sql.NullTime{Time: expired, Valid: true}}, want: ErrSendMeLinkExpired},
			{name: "revoked", row: sqlc.GetSendMeLinkByTokenRow{RevokedAt: sql.NullTime{Time: now, Valid: true}}, want: ErrSendMeLinkRevoked},
			{name: "missing", row: sqlc.GetSendMeLinkByTokenRow{}, want: ErrSendMeLinkNotFound},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				svc, q, _ := newSendMeMockService(ctrl)
				if tc.name == "missing" {
					q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(sqlc.GetSendMeLinkByTokenRow{}, sql.ErrNoRows)
				} else {
					q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(tc.row, nil)
				}
				_, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{FileName: "a.txt", Size: 1})
				assert.ErrorIs(t, err, tc.want)
			})
		}
	})
}

func TestSendMeService_InitUpload_Validation(t *testing.T) {
	t.Run("invalid size", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(sendMeLinkByTokenRow(), nil)
		_, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{FileName: "a.txt", Size: 0})
		assert.ErrorIs(t, err, ErrSendMeLinkInvalidFileSize)
	})

	invalidNames := []string{
		"", ".", "..", "a/b.txt", `a\b.txt`, "a\x00b.txt",
		strings.Repeat("a", 256), string([]byte{0xff}),
	}
	for _, name := range invalidNames {
		t.Run("invalid filename "+name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			svc, q, _ := newSendMeMockService(ctrl)
			q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(sendMeLinkByTokenRow(), nil)
			_, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{FileName: name, Size: 1})
			assert.ErrorIs(t, err, ErrSendMeLinkInvalidFileName)
		})
	}

	t.Run("plan file size limit", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		row := sendMeLinkByTokenRow()
		row.MaxFileSizeBytes = 100
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(row, nil)
		_, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{FileName: "a.txt", Size: 101})
		assert.ErrorIs(t, err, ErrSendMeLinkFileTooLarge)
		var tooLarge *SendMeFileTooLargeError
		require.True(t, errors.As(err, &tooLarge))
		assert.Equal(t, int64(100), tooLarge.MaxFileSizeBytes)
	})

	t.Run("workspace file quota uses existing path check", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		row := sendMeLinkByTokenRow()
		row.MaxFileSizeBytes = 0
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(row, nil)
		q.EXPECT().GetWorkspaceFileByName(gomock.Any(), sqlc.GetWorkspaceFileByNameParams{
			WorkspaceID: row.WorkspaceID.UUID, Path: row.DestinationFolder, FileName: "a.txt",
		}).Return(sqlc.GetWorkspaceFileByNameRow{ID: uuid.New()}, nil)
		q.EXPECT().CheckWorkspaceResourceQuota(gomock.Any(), sqlc.CheckWorkspaceResourceQuotaParams{
			ID: row.WorkspaceID.UUID, IncomingFiles: 0, IncomingBytes: 10,
		}).Return(sqlc.CheckWorkspaceResourceQuotaRow{FilesExceeded: true}, nil)
		_, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{FileName: "a.txt", Size: 10})
		assert.ErrorIs(t, err, ErrWorkspaceFileQuotaExceeded)
	})

	t.Run("workspace storage quota new file", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		row := sendMeLinkByTokenRow()
		row.MaxFileSizeBytes = 0
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(row, nil)
		q.EXPECT().GetWorkspaceFileByName(gomock.Any(), gomock.Any()).Return(sqlc.GetWorkspaceFileByNameRow{}, sql.ErrNoRows)
		q.EXPECT().CheckWorkspaceResourceQuota(gomock.Any(), sqlc.CheckWorkspaceResourceQuotaParams{
			ID: row.WorkspaceID.UUID, IncomingFiles: 1, IncomingBytes: 10,
		}).Return(sqlc.CheckWorkspaceResourceQuotaRow{StorageExceeded: true}, nil)
		_, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{FileName: "a.txt", Size: 10})
		assert.ErrorIs(t, err, ErrWorkspaceStorageQuotaExceeded)
	})
}

func TestSendMeService_InitUpload_HappyPathAndSessionBinding(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, storage := newSendMeMockService(ctrl)
	link := sendMeLinkByTokenRow()
	link.MaxFileSizeBytes = 0
	uploadID := uuid.New()
	linkID := link.ID

	q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
	q.EXPECT().GetWorkspaceFileByName(gomock.Any(), sqlc.GetWorkspaceFileByNameParams{
		WorkspaceID: link.WorkspaceID.UUID, Path: "/Inbox", FileName: "photo.png",
	}).Return(sqlc.GetWorkspaceFileByNameRow{}, sql.ErrNoRows)
	q.EXPECT().CheckWorkspaceResourceQuota(gomock.Any(), sqlc.CheckWorkspaceResourceQuotaParams{
		ID: link.WorkspaceID.UUID, IncomingFiles: 1, IncomingBytes: 10,
	}).Return(sqlc.CheckWorkspaceResourceQuotaRow{}, nil)
	storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
	storageUploadID := "storage-upload-1"
	storage.EXPECT().CreateMultipartUpload(gomock.Any(), "workspace-bucket", gomock.Any(), "image/png").
		Return(&storageUploadID, nil)
	q.EXPECT().CreateFileUpload(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params sqlc.CreateFileUploadParams) (sqlc.FileUpload, error) {
			assert.Equal(t, link.CreatedBy, params.OwnerID)
			assert.Equal(t, link.WorkspaceID, params.WorkspaceID)
			assert.Equal(t, "/Inbox", params.Path)
			assert.Equal(t, "s3", params.StorageBackend)
			assert.Equal(t, "storage-upload-1", params.StorageUploadID.String)
			assert.Equal(t, "photo.png", params.FileName)
			assert.Equal(t, "image/png", params.FileType.String)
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
		UploadID: uploadID, LinkID: linkID,
	}).Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: linkID}, nil)

	result, err := svc.InitSendMeUpload(context.Background(), "token", SendMeUploadInitInput{
		FileName: "photo.png", ContentType: "image/png", Size: 10,
	})
	require.NoError(t, err)
	assert.Equal(t, uploadID.String(), result.UploadId)
	assert.Positive(t, result.ChunkSize)
}

func TestSendMeService_UploadPartAndLinkScopedSession(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, q, storage := newSendMeMockService(ctrl)
	link := sendMeLinkByTokenRow()
	link.MaxFileSizeBytes = 0
	uploadID := uuid.New()
	otherLinkID := uuid.New()
	storageMapping := uuid.New()

	t.Run("part number and size validation after active link", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		_, err := svc.UploadSendMePart(context.Background(), "token", uploadID.String(), 0, io.NopCloser(strings.NewReader("x")), 1)
		assert.ErrorIs(t, err, ErrSendMeLinkInvalidPartNumber)
	})

	t.Run("part size validation", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		_, err := svc.UploadSendMePart(context.Background(), "token", uploadID.String(), 1, io.NopCloser(strings.NewReader("")), 0)
		assert.ErrorIs(t, err, ErrSendMeLinkInvalidPartSize)
	})

	t.Run("upload bound to another link rejected", func(t *testing.T) {
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).Return(sqlc.SendMeUploadSession{
			UploadID: uploadID, LinkID: otherLinkID,
		}, nil)
		_, err := svc.UploadSendMePart(context.Background(), "token", uploadID.String(), 1, io.NopCloser(strings.NewReader("part")), 4)
		assert.ErrorIs(t, err, ErrSendMeLinkUploadNotFound)
	})

	t.Run("invalid upload id rejected", func(t *testing.T) {
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		_, err := svc.UploadSendMePart(context.Background(), "token", "not-a-uuid", 1, io.NopCloser(strings.NewReader("part")), 4)
		assert.ErrorIs(t, err, ErrSendMeLinkUploadNotFound)
	})

	t.Run("happy path", func(t *testing.T) {
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).Return(sqlc.SendMeUploadSession{UploadID: uploadID, LinkID: link.ID}, nil)
		q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
			ID: uploadID, OwnerID: link.CreatedBy,
			WorkspaceID:     link.WorkspaceID,
			StorageUploadID: sql.NullString{Valid: true, String: "storage-upload-1"},
			StorageMapping:  storageMapping, Status: "uploading",
			FileName: "a.txt", Path: "/Inbox",
		}, nil)
		storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
		storage.EXPECT().UploadPart(
			gomock.Any(), "workspace-bucket",
			workspaceUploadObjectKey(link.WorkspaceID.UUID, storageMapping),
			"storage-upload-1", int32(1), gomock.Any(), int64(4),
		).Return(&storagetypes.UploadPartResult{
			PartNumber: 1, Size: 4, StorageMetadata: map[string]any{"etag": "etag-1"},
		}, nil)
		q.EXPECT().SaveFileUploadPart(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, params sqlc.SaveFileUploadPartParams) (int64, error) {
				assert.Equal(t, uploadID, params.ID)
				assert.Equal(t, int32(1), params.PartNumber)
				assert.Equal(t, int64(4), params.Size)
				var metadata map[string]any
				require.NoError(t, json.Unmarshal(params.StorageMetadata, &metadata))
				assert.Equal(t, "etag-1", metadata["etag"])
				return 4, nil
			})
		result, err := svc.UploadSendMePart(context.Background(), "token", uploadID.String(), 1, io.NopCloser(strings.NewReader("part")), 4)
		require.NoError(t, err)
		assert.Equal(t, int32(1), result.PartNumber)
		assert.Equal(t, int64(4), result.Size)
		assert.Equal(t, "etag-1", result.StorageMetadata["etag"])
	})
}

func sendMeCompleteUploadColumns() []string {
	return []string{
		"id", "owner_id", "storage_backend", "storage_upload_id", "storage_mapping",
		"file_name", "file_type", "expected_size", "uploaded_size", "status",
		"created_at", "updated_at", "workspace_id", "path", "result_version_id",
	}
}

func TestSendMeService_CompleteUpload_PublishesVersionAndHistory(t *testing.T) {
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc, mock := newSendMeSQLService(t, storage)
	linkID, workspaceID, creatorID := uuid.New(), uuid.New(), uuid.New()
	uploadID := uuid.New()
	storageMapping := uuid.New()
	partID := uuid.New()
	fileID := uuid.New()
	now := time.Now()
	metadata, err := json.Marshal(map[string]any{"etag": "etag-1"})
	require.NoError(t, err)

	mock.ExpectQuery("GetSendMeLinkByToken").WithArgs("token").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "created_by", "destination_folder", "sharing_token",
			"expires_at", "revoked_at", "revoked_by", "created_at", "workspace_name", "max_file_size_bytes",
		}).AddRow(linkID, workspaceID, creatorID, "/Inbox", "token", nil, nil, nil, now, "Team", int64(0)))
	mock.ExpectQuery("GetSendMeUploadSession").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"upload_id", "link_id", "created_at"}).AddRow(uploadID, linkID, now))
	mock.ExpectQuery("GetFileUploadById").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows(sendMeCompleteUploadColumns()).AddRow(
			uploadID, creatorID, "s3", "storage-upload-1", storageMapping,
			"report.pdf", "application/pdf", int64(8), int64(0), "uploading",
			now, now, workspaceID, "/Inbox", nil,
		))
	mock.ExpectQuery("ListFileUploadPartsByUploadID").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "upload_id", "part_number", "storage_metadata", "size", "created_at"}).
			AddRow(partID, uploadID, int32(1), metadata, int64(8), now))

	storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
	storage.EXPECT().CompleteMultipartUpload(
		gomock.Any(), "workspace-bucket",
		workspaceUploadObjectKey(workspaceID, storageMapping),
		"storage-upload-1", gomock.Any(),
	).DoAndReturn(func(_ context.Context, _ string, _ string, _ string, parts []storagetypes.CompletedPart) (*storagetypes.CompleteMultipartUploadResult, error) {
		require.Len(t, parts, 1)
		assert.Equal(t, int32(1), parts[0].PartNumber)
		assert.Equal(t, int64(8), parts[0].Size)
		return &storagetypes.CompleteMultipartUploadResult{ETag: "multipart-etag"}, nil
	})

	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").WithArgs(workspaceID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	mock.ExpectQuery("LockWorkspaceFileByName").
		WithArgs(workspaceID, "/Inbox", "report.pdf").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("CheckWorkspaceResourceQuota").
		WithArgs(workspaceID, int64(1), int64(8), int64(0), int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{
			"files_exceeded", "storage_exceeded", "folders_exceeded", "users_exceeded",
			"api_keys_exceeded", "total_bytes", "current_bytes", "history_bytes", "max_total_storage_bytes_workspace",
		}).AddRow(false, false, false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("CreateWorkspaceFile").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "uploaded_by", "file_name", "file_type", "size",
			"md5_checksum", "path", "created_at", "version_retention_seconds",
			"retention_updated_by", "retention_updated_at",
		}).AddRow(
			fileID, workspaceID, creatorID, "report.pdf", "application/pdf", int64(8),
			"multipart-etag", "/Inbox", now, nil, nil, nil,
		))
	mock.ExpectQuery("InsertFileVersion").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "personal_file_id", "workspace_file_id", "version_number", "storage_key",
			"size", "mime_type", "checksum", "created_by", "created_at", "source_version_id",
			"comment", "is_current",
		}).AddRow(
			storageMapping, nil, uuid.NullUUID{UUID: fileID, Valid: true}, int32(1),
			workspaceUploadObjectKey(workspaceID, storageMapping), int64(8), "application/pdf",
			"multipart-etag", uuid.NullUUID{UUID: creatorID, Valid: true}, now, nil, nil, true,
		))
	mock.ExpectQuery("CompleteFileUploadWithVersion").
		WithArgs(uploadID, int64(8), uuid.NullUUID{UUID: storageMapping, Valid: true}).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uploadID))
	mock.ExpectQuery("InsertSendMeLinkUpload").
		WithArgs(
			linkID,
			uuid.NullUUID{UUID: fileID, Valid: true},
			sql.NullInt32{},
			uuid.NullUUID{UUID: uploadID, Valid: true},
			uuid.NullUUID{UUID: storageMapping, Valid: true},
			"report.pdf", int64(8),
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "link_id", "workspace_file_id", "file_upload_id", "file_version_id",
			"file_name", "size", "uploaded_at", "personal_file_id",
		}).AddRow(
			uuid.New(), linkID, uuid.NullUUID{UUID: fileID, Valid: true},
			uuid.NullUUID{UUID: uploadID, Valid: true}, uuid.NullUUID{UUID: storageMapping, Valid: true},
			"report.pdf", int64(8), now, sql.NullInt32{},
		))
	mock.ExpectCommit()

	result, err := svc.CompleteSendMeUpload(context.Background(), "token", uploadID.String())
	require.NoError(t, err)
	assert.Equal(t, uploadID.String(), result.UploadId)
	assert.Equal(t, "report.pdf", result.FileName)
	assert.Equal(t, "multipart-etag", result.Md5Checksum)
	assert.Equal(t, int64(8), result.Size)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSendMeService_CompleteUpload_IncompleteAndQuota(t *testing.T) {
	t.Run("incomplete parts", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc, mock := newSendMeSQLService(t, storage)
		linkID, workspaceID, creatorID, uploadID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		now := time.Now()

		mock.ExpectQuery("GetSendMeLinkByToken").WithArgs("token").
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "workspace_id", "created_by", "destination_folder", "sharing_token",
				"expires_at", "revoked_at", "revoked_by", "created_at", "workspace_name", "max_file_size_bytes",
			}).AddRow(linkID, workspaceID, creatorID, "/", "token", nil, nil, nil, now, "Team", int64(0)))
		mock.ExpectQuery("GetSendMeUploadSession").WithArgs(uploadID).
			WillReturnRows(sqlmock.NewRows([]string{"upload_id", "link_id", "created_at"}).AddRow(uploadID, linkID, now))
		mock.ExpectQuery("GetFileUploadById").WithArgs(uploadID).
			WillReturnRows(sqlmock.NewRows(sendMeCompleteUploadColumns()).AddRow(
				uploadID, creatorID, "s3", "storage-upload-1", uuid.New(),
				"report.pdf", "application/pdf", int64(8), int64(0), "uploading",
				now, now, workspaceID, "/", nil,
			))
		mock.ExpectQuery("ListFileUploadPartsByUploadID").WithArgs(uploadID).
			WillReturnRows(sqlmock.NewRows([]string{"id", "upload_id", "part_number", "storage_metadata", "size", "created_at"}).
				AddRow(uuid.New(), uploadID, int32(1), json.RawMessage(`{"etag":"etag-1"}`), int64(4), now))

		_, err := svc.CompleteSendMeUpload(context.Background(), "token", uploadID.String())
		assert.ErrorIs(t, err, ErrMultipartUploadIncomplete)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("quota exceeded cleans up completed upload", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc, mock := newSendMeSQLService(t, storage)
		linkID, workspaceID, creatorID, uploadID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		storageMapping := uuid.New()
		now := time.Now()

		mock.ExpectQuery("GetSendMeLinkByToken").WithArgs("token").
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "workspace_id", "created_by", "destination_folder", "sharing_token",
				"expires_at", "revoked_at", "revoked_by", "created_at", "workspace_name", "max_file_size_bytes",
			}).AddRow(linkID, workspaceID, creatorID, "/", "token", nil, nil, nil, now, "Team", int64(0)))
		mock.ExpectQuery("GetSendMeUploadSession").WithArgs(uploadID).
			WillReturnRows(sqlmock.NewRows([]string{"upload_id", "link_id", "created_at"}).AddRow(uploadID, linkID, now))
		mock.ExpectQuery("GetFileUploadById").WithArgs(uploadID).
			WillReturnRows(sqlmock.NewRows(sendMeCompleteUploadColumns()).AddRow(
				uploadID, creatorID, "s3", "storage-upload-1", storageMapping,
				"report.pdf", "application/pdf", int64(4), int64(0), "uploading",
				now, now, workspaceID, "/", nil,
			))
		mock.ExpectQuery("ListFileUploadPartsByUploadID").WithArgs(uploadID).
			WillReturnRows(sqlmock.NewRows([]string{"id", "upload_id", "part_number", "storage_metadata", "size", "created_at"}).
				AddRow(uuid.New(), uploadID, int32(1), json.RawMessage(`{"etag":"etag-1"}`), int64(4), now))
		storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
		storage.EXPECT().CompleteMultipartUpload(gomock.Any(), "workspace-bucket", gomock.Any(), "storage-upload-1", gomock.Any()).
			Return(&storagetypes.CompleteMultipartUploadResult{ETag: "etag"}, nil)
		mock.ExpectBegin()
		mock.ExpectQuery("LockWorkspace").WithArgs(workspaceID).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
		mock.ExpectQuery("LockWorkspaceFileByName").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery("CheckWorkspaceResourceQuota").
			WithArgs(workspaceID, int64(1), int64(4), int64(0), int64(0)).
			WillReturnRows(sqlmock.NewRows([]string{
				"files_exceeded", "storage_exceeded", "folders_exceeded", "users_exceeded",
				"api_keys_exceeded", "total_bytes", "current_bytes", "history_bytes", "max_total_storage_bytes_workspace",
			}).AddRow(true, false, false, false, false, int64(0), int64(0), int64(0), int64(1000)))
		mock.ExpectQuery("FailFileUpload").
			WithArgs(uploadID).
			WillReturnRows(sqlmock.NewRows(sendMeCompleteUploadColumns()).AddRow(
				uploadID, creatorID, "s3", "storage-upload-1", storageMapping,
				"report.pdf", "application/pdf", int64(4), int64(0), "failed",
				now, now, workspaceID, "/", nil,
			))
		storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), workspaceUploadObjectKey(workspaceID, storageMapping), "workspace-bucket").
			Return(nil)
		mock.ExpectRollback()

		_, err := svc.CompleteSendMeUpload(context.Background(), "token", uploadID.String())
		assert.ErrorIs(t, err, ErrWorkspaceFileQuotaExceeded)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSendMeService_AbortUpload_LinkErrorsAndCleanup(t *testing.T) {
	t.Run("expired link rejected", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, _ := newSendMeMockService(ctrl)
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(sqlc.GetSendMeLinkByTokenRow{
			ExpiresAt: sql.NullTime{Time: time.Now().Add(-time.Minute), Valid: true},
		}, nil)
		_, err := svc.AbortSendMeUpload(context.Background(), "token", uuid.NewString())
		assert.ErrorIs(t, err, ErrSendMeLinkExpired)
	})

	t.Run("abort releases storage and parts", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		svc, q, storage := newSendMeMockService(ctrl)
		link := sendMeLinkByTokenRow()
		uploadID, storageMapping := uuid.New(), uuid.New()
		q.EXPECT().GetSendMeLinkByToken(gomock.Any(), "token").Return(link, nil)
		q.EXPECT().GetSendMeUploadSession(gomock.Any(), uploadID).Return(sqlc.SendMeUploadSession{
			UploadID: uploadID, LinkID: link.ID,
		}, nil)
		q.EXPECT().GetFileUploadById(gomock.Any(), uploadID).Return(sqlc.FileUpload{
			ID: uploadID, WorkspaceID: link.WorkspaceID,
			StorageUploadID: sql.NullString{Valid: true, String: "storage-upload-1"},
			StorageMapping:  storageMapping, Status: "uploading",
		}, nil)
		q.EXPECT().AbortFileUpload(gomock.Any(), uploadID).Return(sqlc.FileUpload{
			ID: uploadID, WorkspaceID: link.WorkspaceID,
			StorageUploadID: sql.NullString{Valid: true, String: "storage-upload-1"},
			StorageMapping:  storageMapping, Status: "aborted", UploadedSize: 4,
		}, nil)
		storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
		storage.EXPECT().AbortMultipartUpload(
			gomock.Any(), "workspace-bucket",
			workspaceUploadObjectKey(link.WorkspaceID.UUID, storageMapping), "storage-upload-1",
		).Return(nil)
		q.EXPECT().DeleteFileUploadPartsByUploadID(gomock.Any(), uploadID).Return(nil)

		result, err := svc.AbortSendMeUpload(context.Background(), "token", uploadID.String())
		require.NoError(t, err)
		assert.Equal(t, "aborted", result.Status)
		assert.Equal(t, int64(4), result.UploadedSize)
	})
}

func TestSendMeService_CompleteUpload_ExistingFileCreatesNewVersion(t *testing.T) {
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc, mock := newSendMeSQLService(t, storage)
	linkID, workspaceID, creatorID := uuid.New(), uuid.New(), uuid.New()
	uploadID := uuid.New()
	storageMapping := uuid.New()
	fileID := uuid.New()
	now := time.Now()
	oldTime := now.Add(-time.Hour)
	metadata := json.RawMessage(`{"etag":"etag-1"}`)
	existingFile := sqlc.WorkspaceFile{
		ID: fileID, WorkspaceID: workspaceID, UploadedBy: creatorID,
		FileName: "report.pdf", FileType: sql.NullString{String: "application/pdf", Valid: true},
		Size: 4, Md5Checksum: sql.NullString{String: "old-md5", Valid: true},
		Path: "/Inbox", CreatedAt: oldTime,
	}

	mock.ExpectQuery("GetSendMeLinkByToken").WithArgs("token").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "created_by", "destination_folder", "sharing_token",
			"expires_at", "revoked_at", "revoked_by", "created_at", "workspace_name", "max_file_size_bytes",
		}).AddRow(linkID, workspaceID, creatorID, "/Inbox", "token", nil, nil, nil, now, "Team", int64(0)))
	mock.ExpectQuery("GetSendMeUploadSession").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"upload_id", "link_id", "created_at"}).AddRow(uploadID, linkID, now))
	mock.ExpectQuery("GetFileUploadById").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows(sendMeCompleteUploadColumns()).AddRow(
			uploadID, creatorID, "s3", "storage-upload-1", storageMapping,
			"report.pdf", "application/pdf", int64(8), int64(0), "uploading",
			now, now, workspaceID, "/Inbox", nil,
		))
	mock.ExpectQuery("ListFileUploadPartsByUploadID").WithArgs(uploadID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "upload_id", "part_number", "storage_metadata", "size", "created_at"}).
			AddRow(uuid.New(), uploadID, int32(1), metadata, int64(8), now))
	storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
	storage.EXPECT().CompleteMultipartUpload(
		gomock.Any(), "workspace-bucket",
		workspaceUploadObjectKey(workspaceID, storageMapping), "storage-upload-1", gomock.Any(),
	).Return(&storagetypes.CompleteMultipartUploadResult{ETag: "new-etag"}, nil)

	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").WithArgs(workspaceID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	mock.ExpectQuery("LockWorkspaceFileByName").
		WithArgs(workspaceID, "/Inbox", "report.pdf").
		WillReturnRows(workspaceFileRows(existingFile))
	mock.ExpectQuery("CheckWorkspaceResourceQuota").
		WithArgs(workspaceID, int64(0), int64(8), int64(0), int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{
			"files_exceeded", "storage_exceeded", "folders_exceeded", "users_exceeded",
			"api_keys_exceeded", "total_bytes", "current_bytes", "history_bytes", "max_total_storage_bytes_workspace",
		}).AddRow(false, false, false, false, false, int64(4), int64(4), int64(0), int64(1000)))
	mock.ExpectQuery("GetCurrentWorkspaceFileVersion").
		WithArgs(uuid.NullUUID{UUID: fileID, Valid: true}).
		WillReturnRows(workspaceFileVersionRows(uuid.New(), fileID, 1, workspaceUploadObjectKey(workspaceID, fileID), 4, "old-md5", true, oldTime))
	mock.ExpectExec("ClearCurrentWorkspaceFileVersion").
		WithArgs(uuid.NullUUID{UUID: fileID, Valid: true}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("InsertFileVersion").
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "personal_file_id", "workspace_file_id", "version_number", "storage_key",
			"size", "mime_type", "checksum", "created_by", "created_at", "source_version_id",
			"comment", "is_current",
		}).AddRow(
			storageMapping, nil, uuid.NullUUID{UUID: fileID, Valid: true}, int32(2),
			workspaceUploadObjectKey(workspaceID, storageMapping), int64(8), "application/pdf",
			"new-etag", uuid.NullUUID{UUID: creatorID, Valid: true}, now, nil, nil, true,
		))
	mock.ExpectExec("UpdateWorkspaceFileCurrentContent").
		WithArgs(fileID, workspaceID, sql.NullString{String: "application/pdf", Valid: true}, int64(8), sql.NullString{String: "new-etag", Valid: true}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("CompleteFileUploadWithVersion").
		WithArgs(uploadID, int64(8), uuid.NullUUID{UUID: storageMapping, Valid: true}).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(uploadID))
	mock.ExpectQuery("InsertSendMeLinkUpload").
		WithArgs(
			linkID,
			uuid.NullUUID{UUID: fileID, Valid: true},
			sql.NullInt32{},
			uuid.NullUUID{UUID: uploadID, Valid: true},
			uuid.NullUUID{UUID: storageMapping, Valid: true},
			"report.pdf", int64(8),
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "link_id", "workspace_file_id", "file_upload_id", "file_version_id",
			"file_name", "size", "uploaded_at", "personal_file_id",
		}).AddRow(
			uuid.New(), linkID, uuid.NullUUID{UUID: fileID, Valid: true},
			uuid.NullUUID{UUID: uploadID, Valid: true}, uuid.NullUUID{UUID: storageMapping, Valid: true},
			"report.pdf", int64(8), now, sql.NullInt32{},
		))
	mock.ExpectCommit()

	result, err := svc.CompleteSendMeUpload(context.Background(), "token", uploadID.String())
	require.NoError(t, err)
	assert.Equal(t, uploadID.String(), result.UploadId)
	assert.Equal(t, "report.pdf", result.FileName)
	assert.Equal(t, "new-etag", result.Md5Checksum)
	assert.Equal(t, int64(8), result.Size)
	require.NoError(t, mock.ExpectationsWereMet())
}

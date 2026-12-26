package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func newWorkspaceShareSQLService(t *testing.T, storage *mocks.MockObjectStorage) (WorkspaceShareService, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceShareService(
		zap.NewNop().Sugar(),
		repository.Queries(),
		repository,
		storage,
		nil,
		"https://api.example.test",
		"https://app.example.test",
		NewVersionOperationRecorder(repository.Queries()),
	)
	return svc, mock
}

func workspaceShareInsertColumns() []string {
	return []string{
		"id", "workspace_id", "workspace_file_id", "created_by", "recipient_user_id",
		"sharing_token", "expires_at", "password_hash", "failed_attempts", "received_seen_at",
		"revoked_at", "revoked_by", "is_version_pinned", "pinned_version_id", "created_at",
	}
}

func workspaceShareFileColumns() []string {
	return []string{"id", "workspace_id", "uploaded_by", "file_name", "file_type", "size", "md5_checksum", "path", "created_at"}
}

func versionColumns() []string {
	return []string{
		"id", "personal_file_id", "workspace_file_id", "version_number", "storage_key", "size",
		"mime_type", "checksum", "created_by", "created_at", "source_version_id", "comment", "is_current",
	}
}

func TestWorkspaceShareService_CreateCurrentShare_UsesOwnerLockAndQuota(t *testing.T) {
	storage := mocks.NewMockObjectStorage(gomock.NewController(t))
	svc, mock := newWorkspaceShareSQLService(t, storage)
	workspaceID, fileID, actorID, ownerID, shareID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Now()

	mock.ExpectQuery("GetWorkspaceSharePermission").WithArgs(workspaceID, actorID).
		WillReturnRows(sqlmock.NewRows([]string{"can_share"}).AddRow(true))
	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspaceForShareMutation").WithArgs(workspaceID).
		WillReturnRows(sqlmock.NewRows([]string{"owner_id"}).AddRow(ownerID))
	mock.ExpectQuery("LockWorkspaceOwner").WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("GetWorkspaceSharePermission").WithArgs(workspaceID, actorID).
		WillReturnRows(sqlmock.NewRows([]string{"can_share"}).AddRow(true))
	mock.ExpectQuery("CheckWorkspaceShareQuotaIncoming").WithArgs(ownerID, int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	mock.ExpectQuery("GetWorkspaceShareFile").WithArgs(fileID, workspaceID).
		WillReturnRows(sqlmock.NewRows(workspaceShareFileColumns()).AddRow(
			fileID, workspaceID, actorID, "report.pdf", "application/pdf", int64(42), "checksum", "/reports", now,
		))
	mock.ExpectQuery("InsertWorkspaceShare").WithArgs(
		workspaceID, fileID, actorID, nil, sqlmock.AnyArg(), sqlmock.AnyArg(), nil, false, nil,
	).WillReturnRows(sqlmock.NewRows(workspaceShareInsertColumns()).AddRow(
		shareID, workspaceID, fileID, actorID, nil, "opaque-token", now.Add(time.Hour), nil, int32(0),
		nil, nil, nil, false, nil, now,
	))
	mock.ExpectCommit()
	mock.ExpectExec("InsertVersionOperation").WillReturnResult(sqlmock.NewResult(0, 1))

	result, err := svc.CreateWorkspaceShare(context.Background(), WorkspaceShareCreateInput{
		WorkspaceID: workspaceID,
		FileID:      fileID,
		ActorID:     actorID,
		Duration:    "1h",
	})
	require.NoError(t, err)
	assert.Equal(t, shareID, result.ID)
	assert.Equal(t, "current", result.Target)
	assert.Equal(t, "https://app.example.test/workspace-share/opaque-token", result.SharingLink)
	assert.Equal(t, "https://app.example.test/embed/opaque-token", result.EmbedLink)
	assert.Empty(t, result.RecipientEmail)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceShareService_CreatePinnedShare_ChecksVersionOwnership(t *testing.T) {
	storage := mocks.NewMockObjectStorage(gomock.NewController(t))
	svc, mock := newWorkspaceShareSQLService(t, storage)
	workspaceID, fileID, actorID, ownerID, versionID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Now()

	mock.ExpectQuery("GetWorkspaceSharePermission").WillReturnRows(sqlmock.NewRows([]string{"can_share"}).AddRow(true))
	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspaceForShareMutation").WillReturnRows(sqlmock.NewRows([]string{"owner_id"}).AddRow(ownerID))
	mock.ExpectQuery("LockWorkspaceOwner").WithArgs(ownerID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("GetWorkspaceSharePermission").WillReturnRows(sqlmock.NewRows([]string{"can_share"}).AddRow(true))
	mock.ExpectQuery("CheckWorkspaceShareQuotaIncoming").WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	mock.ExpectQuery("GetWorkspaceShareFile").WillReturnRows(sqlmock.NewRows(workspaceShareFileColumns()).AddRow(
		fileID, workspaceID, actorID, "report.pdf", "application/pdf", int64(42), "checksum", "/reports", now,
	))
	mock.ExpectQuery("GetWorkspaceShareVersion").WithArgs(versionID, fileID).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()

	_, err := svc.CreateWorkspaceShare(context.Background(), WorkspaceShareCreateInput{
		WorkspaceID:     workspaceID,
		FileID:          fileID,
		ActorID:         actorID,
		Duration:        "1h",
		PinnedVersionID: &versionID,
	})
	assert.ErrorIs(t, err, ErrFileVersionNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceShareService_CreateShare_DeniesViewerAndQuota(t *testing.T) {
	t.Run("viewer denied before hashing or opening a transaction", func(t *testing.T) {
		storage := mocks.NewMockObjectStorage(gomock.NewController(t))
		svc, mock := newWorkspaceShareSQLService(t, storage)
		workspaceID, actorID := uuid.New(), uuid.New()
		mock.ExpectQuery("GetWorkspaceSharePermission").WithArgs(workspaceID, actorID).
			WillReturnRows(sqlmock.NewRows([]string{"can_share"}).AddRow(false))
		_, err := svc.CreateWorkspaceShare(context.Background(), WorkspaceShareCreateInput{
			WorkspaceID: workspaceID, FileID: uuid.New(), ActorID: actorID, Duration: "1h", Password: "secret",
		})
		assert.ErrorIs(t, err, ErrWsForbidden)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("daily quota exceeded", func(t *testing.T) {
		storage := mocks.NewMockObjectStorage(gomock.NewController(t))
		svc, mock := newWorkspaceShareSQLService(t, storage)
		workspaceID, actorID, ownerID := uuid.New(), uuid.New(), uuid.New()
		mock.ExpectQuery("GetWorkspaceSharePermission").WillReturnRows(sqlmock.NewRows([]string{"can_share"}).AddRow(true))
		mock.ExpectBegin()
		mock.ExpectQuery("LockWorkspaceForShareMutation").WillReturnRows(sqlmock.NewRows([]string{"owner_id"}).AddRow(ownerID))
		mock.ExpectQuery("LockWorkspaceOwner").WithArgs(ownerID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
		mock.ExpectQuery("GetWorkspaceSharePermission").WillReturnRows(sqlmock.NewRows([]string{"can_share"}).AddRow(true))
		mock.ExpectQuery("CheckWorkspaceShareQuotaIncoming").WithArgs(ownerID, int64(1)).
			WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(true))
		mock.ExpectRollback()
		_, err := svc.CreateWorkspaceShare(context.Background(), WorkspaceShareCreateInput{
			WorkspaceID: workspaceID, FileID: uuid.New(), ActorID: actorID, Duration: "1h",
		})
		assert.ErrorIs(t, err, ErrShareQuotaExceeded)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestWorkspaceShareService_RevokeShare_IsWorkspaceAndCapabilityScoped(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	svc := NewWorkspaceShareService(
		zap.NewNop().Sugar(), q, nil, mocks.NewMockObjectStorage(ctrl), nil,
		"https://api.example.test", "", nil,
	)
	workspaceID, shareID, actorID, fileID, now := uuid.New(), uuid.New(), uuid.New(), uuid.New(), time.Now()
	q.EXPECT().RevokeWorkspaceShare(gomock.Any(), sqlc.RevokeWorkspaceShareParams{
		ActorID:     uuid.NullUUID{UUID: actorID, Valid: true},
		ShareID:     shareID,
		WorkspaceID: workspaceID,
	}).Return(sqlc.WorkspaceShare{
		ID:              shareID,
		WorkspaceID:     workspaceID,
		WorkspaceFileID: fileID,
		SharingToken:    "opaque-token",
		ExpiresAt:       now.Add(time.Hour),
		RevokedAt:       sql.NullTime{Time: now, Valid: true},
		CreatedAt:       now,
	}, nil)
	result, err := svc.RevokeWorkspaceShare(context.Background(), workspaceID, shareID, actorID)
	require.NoError(t, err)
	assert.Equal(t, shareID, result.ID)
	require.NotNil(t, result.RevokedAt)

	q.EXPECT().RevokeWorkspaceShare(gomock.Any(), gomock.Any()).Return(sqlc.WorkspaceShare{}, sql.ErrNoRows)
	_, err = svc.RevokeWorkspaceShare(context.Background(), workspaceID, uuid.New(), actorID)
	assert.ErrorIs(t, err, ErrWorkspaceShareNotFound)
}

func workspacePublicTargetColumns() []string {
	return []string{
		"id", "workspace_id", "workspace_file_id", "sharing_token", "expires_at", "password_hash",
		"failed_attempts", "is_version_pinned", "file_name", "version_id", "storage_key",
		"version_number", "size", "checksum",
	}
}

func TestWorkspaceShareService_ResolvePublic_CurrentAndPinnedUseSelectedStorageKey(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		name := "current"
		if pinned {
			name = "pinned"
		}
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			q := mocks.NewMockQuerier(ctrl)
			storage := mocks.NewMockObjectStorage(ctrl)
			svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, storage, nil, "https://api.example.test", "", nil)
			now := time.Now()
			token := "opaque-token"
			key := "workspace/file/current-key"
			if pinned {
				key = "workspace/file/pinned-key"
			}
			q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), token).
				Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{ExpiresAt: now.Add(time.Hour)}, nil)
			q.EXPECT().GetPublicWorkspaceShareTarget(gomock.Any(), token).
				Return(sqlc.GetPublicWorkspaceShareTargetRow{
					FileName: "report.pdf", StorageKey: key, IsVersionPinned: pinned,
				}, nil)
			storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
			storage.EXPECT().GenerateSignedURL(gomock.Any(), "workspace-bucket", key, gomock.Any(), "").
				Return("https://storage.example/signed", nil)

			result, err := svc.ResolvePublicWorkspaceShare(context.Background(), token, "inline", "")
			require.NoError(t, err)
			assert.Equal(t, "https://storage.example/signed", result.URL)
			assert.Equal(t, "report.pdf", result.FileName)
		})
	}
}

func TestWorkspaceShareService_Resolve_PasswordExpiryAndRecipientBoundaries(t *testing.T) {
	t.Run("expired before target lookup", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, mocks.NewMockObjectStorage(ctrl), nil, "", "", nil)
		q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), "token").
			Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{ExpiresAt: time.Now().Add(-time.Minute)}, nil)
		_, err := svc.ResolvePublicWorkspaceShare(context.Background(), "token", "", "")
		assert.ErrorIs(t, err, ErrTokenExpired)
	})

	t.Run("public endpoint never resolves targeted share", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, mocks.NewMockObjectStorage(ctrl), nil, "", "", nil)
		q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), "token").
			Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{
				ExpiresAt:       time.Now().Add(time.Hour),
				RecipientUserID: uuid.NullUUID{UUID: uuid.New(), Valid: true},
			}, nil)
		_, err := svc.ResolvePublicWorkspaceShare(context.Background(), "token", "", "")
		assert.ErrorIs(t, err, ErrWorkspaceShareNotFound)
	})

	t.Run("wrong recipient cannot resolve", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, mocks.NewMockObjectStorage(ctrl), nil, "", "", nil)
		q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), "token").
			Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{
				ExpiresAt:       time.Now().Add(time.Hour),
				RecipientUserID: uuid.NullUUID{UUID: uuid.New(), Valid: true},
			}, nil)
		_, err := svc.ResolveTargetedWorkspaceShare(context.Background(), uuid.New(), "token", "", "")
		assert.ErrorIs(t, err, ErrWorkspaceShareNotFound)
	})

	t.Run("failed password is counted and fifth failure blocks", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, mocks.NewMockObjectStorage(ctrl), nil, "", "", nil)
		hash, err := bcrypt.GenerateFromPassword([]byte("correct"), bcrypt.MinCost)
		require.NoError(t, err)
		q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), "token").
			Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{ExpiresAt: time.Now().Add(time.Hour)}, nil)
		q.EXPECT().GetPublicWorkspaceShareTarget(gomock.Any(), "token").
			Return(sqlc.GetPublicWorkspaceShareTargetRow{
				PasswordHash:   sql.NullString{String: string(hash), Valid: true},
				FailedAttempts: 4,
			}, nil)
		q.EXPECT().IncrementWorkspaceShareFailedAttempts(gomock.Any(), "token").Return(int32(5), nil)
		_, err = svc.ResolvePublicWorkspaceShare(context.Background(), "token", "", "wrong")
		assert.ErrorIs(t, err, ErrShareBlocked)
	})

	t.Run("correct password resolves", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, storage, nil, "", "", nil)
		hash, err := bcrypt.GenerateFromPassword([]byte("correct"), bcrypt.MinCost)
		require.NoError(t, err)
		q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), "token").
			Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{ExpiresAt: time.Now().Add(time.Hour)}, nil)
		q.EXPECT().GetPublicWorkspaceShareTarget(gomock.Any(), "token").
			Return(sqlc.GetPublicWorkspaceShareTargetRow{
				FileName: "protected.pdf", StorageKey: "protected/key",
				PasswordHash: sql.NullString{String: string(hash), Valid: true},
			}, nil)
		storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
		storage.EXPECT().GenerateSignedURL(gomock.Any(), "workspace-bucket", "protected/key", gomock.Any(), "").
			Return("https://storage.example/protected", nil)
		result, err := svc.ResolvePublicWorkspaceShare(context.Background(), "token", "", "correct")
		require.NoError(t, err)
		assert.Equal(t, "protected.pdf", result.FileName)
	})
}

func TestWorkspaceShareService_ResolveTargeted_MarksReceivedAndFailsClosedWithoutTarget(t *testing.T) {
	t.Run("successful recipient resolution marks received", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, storage, nil, "", "", nil)
		recipientID := uuid.New()
		q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), "token").
			Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{
				ExpiresAt:       time.Now().Add(time.Hour),
				RecipientUserID: uuid.NullUUID{UUID: recipientID, Valid: true},
			}, nil)
		q.EXPECT().GetTargetedWorkspaceShareTarget(gomock.Any(), sqlc.GetTargetedWorkspaceShareTargetParams{
			SharingToken:    "token",
			RecipientUserID: uuid.NullUUID{UUID: recipientID, Valid: true},
		}).Return(sqlc.GetTargetedWorkspaceShareTargetRow{FileName: "secret.pdf", StorageKey: "pinned/key"}, nil)
		storage.EXPECT().GetBucketBaseName().Return("workspace-bucket")
		storage.EXPECT().GenerateSignedURL(gomock.Any(), "workspace-bucket", "pinned/key", gomock.Any(), "").
			Return("https://storage.example/private", nil)
		q.EXPECT().MarkWorkspaceShareReceived(gomock.Any(), sqlc.MarkWorkspaceShareReceivedParams{
			SharingToken:    "token",
			RecipientUserID: uuid.NullUUID{UUID: recipientID, Valid: true},
		}).Return(nil)
		result, err := svc.ResolveTargetedWorkspaceShare(context.Background(), recipientID, "token", "", "")
		require.NoError(t, err)
		assert.Equal(t, "secret.pdf", result.FileName)
	})

	t.Run("deleted pinned target returns not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, mocks.NewMockObjectStorage(ctrl), nil, "", "", nil)
		q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), "token").
			Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{ExpiresAt: time.Now().Add(time.Hour)}, nil)
		q.EXPECT().GetPublicWorkspaceShareTarget(gomock.Any(), "token").Return(sqlc.GetPublicWorkspaceShareTargetRow{}, sql.ErrNoRows)
		_, err := svc.ResolvePublicWorkspaceShare(context.Background(), "token", "", "")
		assert.Error(t, err)
		assert.True(t, errors.Is(err, sql.ErrNoRows))
	})
}

func TestWorkspaceShareService_ListAndPublicInfo(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	svc := NewWorkspaceShareService(zap.NewNop().Sugar(), q, nil, mocks.NewMockObjectStorage(ctrl), nil, "", "https://app.example.test", nil)
	workspaceID, actorID, shareID, fileID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Now()
	q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), sqlc.GetWorkspaceSharePermissionParams{WorkspaceID: workspaceID, UserID: actorID}).Return(true, nil)
	q.EXPECT().ListWorkspaceShares(gomock.Any(), sqlc.ListWorkspaceSharesParams{WorkspaceID: workspaceID, ActorID: actorID}).
		Return([]sqlc.ListWorkspaceSharesRow{{
			ID: shareID, WorkspaceID: workspaceID, WorkspaceFileID: fileID, SharingToken: "token",
			ExpiresAt: now.Add(time.Hour), PasswordProtected: true, IsVersionPinned: true,
			PinnedVersionID:     uuid.NullUUID{UUID: uuid.New(), Valid: true},
			PinnedVersionNumber: sql.NullInt32{Int32: 2, Valid: true}, FileName: "report.pdf",
			Path: "/reports", CreatorEmail: "editor@test", RecipientEmail: "recipient@test",
			ReceivedSeenAt: sql.NullTime{Time: now, Valid: true}, CreatedAt: now,
		}}, nil)
	shares, err := svc.ListWorkspaceShares(context.Background(), workspaceID, actorID)
	require.NoError(t, err)
	require.Len(t, shares, 1)
	assert.Equal(t, "pinned", shares[0].Target)
	require.NotNil(t, shares[0].PinnedVersionNumber)
	assert.Equal(t, int32(2), *shares[0].PinnedVersionNumber)
	assert.True(t, shares[0].Received)
	assert.Equal(t, "https://app.example.test/embed/token", shares[0].EmbedLink)

	q.EXPECT().GetWorkspaceSharePermission(gomock.Any(), gomock.Any()).Return(false, nil)
	_, err = svc.ListWorkspaceShares(context.Background(), workspaceID, actorID)
	assert.ErrorIs(t, err, ErrWsForbidden)

	q.EXPECT().GetWorkspaceShareExpirationAndRecipient(gomock.Any(), "token").
		Return(sqlc.GetWorkspaceShareExpirationAndRecipientRow{ExpiresAt: now.Add(time.Hour)}, nil)
	q.EXPECT().GetPublicWorkspaceShareTarget(gomock.Any(), "token").
		Return(sqlc.GetPublicWorkspaceShareTargetRow{
			FileName: "report.pdf", FileType: "application/pdf", ExpiresAt: now.Add(time.Hour), IsVersionPinned: true,
			VersionNumber: 3, PasswordHash: sql.NullString{String: "hash", Valid: true},
		}, nil)
	info, err := svc.GetPublicWorkspaceShareInfo(context.Background(), "token")
	require.NoError(t, err)
	assert.Equal(t, "pinned", info.Target)
	assert.Equal(t, "application/pdf", info.FileType)
	assert.Equal(t, int32(3), *info.PinnedVersionNumber)
	assert.True(t, info.PasswordProtected)
}

func TestWorkspaceShareService_InvalidDurationRejected(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc := NewWorkspaceShareService(zap.NewNop().Sugar(), mocks.NewMockQuerier(ctrl), nil, mocks.NewMockObjectStorage(ctrl), nil, "", "", nil)
	for _, duration := range []string{"", "0h", "-1h", "tomorrow"} {
		_, err := svc.CreateWorkspaceShare(context.Background(), WorkspaceShareCreateInput{Duration: duration})
		assert.ErrorContains(t, err, "invalid duration")
	}
}

func TestWorkspaceShareTargetLabels(t *testing.T) {
	assert.Equal(t, "current", workspaceShareTarget(false))
	assert.Equal(t, "pinned", workspaceShareTarget(true))
}

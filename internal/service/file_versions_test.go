package service

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestFileVersionService_ListPersonalVersions(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

	userID := uuid.New()
	now := time.Now().UTC()
	firstID := uuid.New()
	secondID := uuid.New()

	q.EXPECT().GetFileByOwnerAndID(gomock.Any(), sqlc.GetFileByOwnerAndIDParams{
		OwnerID: userID,
		ID:      42,
	}).Return(sqlc.File{ID: 42}, nil)
	q.EXPECT().ListPersonalFileVersions(gomock.Any(), sqlc.ListPersonalFileVersionsParams{
		PersonalFileID:      sql.NullInt32{Int32: 42, Valid: true},
		BeforeVersionNumber: 0,
		RowLimit:            3,
	}).Return([]sqlc.ListPersonalFileVersionsRow{
		{ID: firstID, VersionNumber: 3, Size: 30, IsCurrent: true, CreatedAt: now, UploaderEmail: "author@example.com"},
		{ID: secondID, VersionNumber: 2, Size: 20, CreatedAt: now.Add(-time.Hour)},
		{ID: uuid.New(), VersionNumber: 1, Size: 10, CreatedAt: now.Add(-2 * time.Hour)},
	}, nil)

	page, err := svc.ListPersonalVersions(context.Background(), userID, 42, "", 2)
	require.NoError(t, err)
	require.Len(t, page.Versions, 2)
	assert.Equal(t, firstID, page.Versions[0].ID)
	assert.Equal(t, "42", page.Versions[0].FileID)
	assert.True(t, page.Versions[0].IsCurrent)
	assert.Equal(t, "2", page.NextCursor)
}

func TestFileVersionService_ListPersonalVersionsRejectsInvalidCursor(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

	userID := uuid.New()
	q.EXPECT().GetFileByOwnerAndID(gomock.Any(), gomock.Any()).Return(sqlc.File{ID: 42}, nil)

	_, err := svc.ListPersonalVersions(context.Background(), userID, 42, "not-a-number", 50)
	assert.ErrorIs(t, err, ErrInvalidVersionCursor)
}

func TestFileVersionService_GetPersonalVersionDownloadInfoUsesVersionKey(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

	userID := uuid.New()
	versionID := uuid.New()
	versionKey := "version-specific-key"
	q.EXPECT().GetFileByOwnerAndID(gomock.Any(), sqlc.GetFileByOwnerAndIDParams{
		OwnerID: userID,
		ID:      7,
	}).Return(sqlc.File{ID: 7, FileName: "report.txt"}, nil)
	q.EXPECT().GetPersonalFileVersion(gomock.Any(), sqlc.GetPersonalFileVersionParams{
		PersonalFileID: sql.NullInt32{Int32: 7, Valid: true},
		ID:             versionID,
	}).Return(sqlc.FileVersion{
		ID:         versionID,
		StorageKey: versionKey,
		Size:       123,
		MimeType:   sql.NullString{String: "text/plain", Valid: true},
	}, nil)
	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	q.EXPECT().GetUserBucketById(gomock.Any(), userID).Return(sql.NullString{String: "fluxsend-user", Valid: true}, nil)

	info, err := svc.GetPersonalVersionDownloadInfo(context.Background(), userID, 7, versionID)
	require.NoError(t, err)
	assert.Equal(t, "fluxsend-user", info.Bucket)
	assert.Equal(t, versionKey, info.ObjectKey)
	assert.Equal(t, "report.txt", info.FileName)
}

func TestFileVersionService_ListWorkspaceVersionsRequiresMembership(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

	workspaceID := uuid.New()
	fileID := uuid.New()
	callerID := uuid.New()
	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	}).Return("", sql.ErrNoRows)

	_, err := svc.ListWorkspaceVersions(context.Background(), workspaceID, fileID, callerID, "", 50)
	assert.ErrorIs(t, err, ErrWsForbidden)
}

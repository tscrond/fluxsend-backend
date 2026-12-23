package service

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestFileVersionService_WorkspaceViewerCanReadHistoryButCannotRestore(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	repository := mocks.NewMockRepository(ctrl)
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), q, storage, repository)

	workspaceID := uuid.New()
	fileID := uuid.New()
	callerID := uuid.New()
	versionID := uuid.New()

	role := q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	}).Return("viewer", nil)
	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
		Return(sqlc.WorkspaceFile{ID: fileID, WorkspaceID: workspaceID, UploadedBy: uuid.New()}, nil).After(role)
	q.EXPECT().GetWorkspaceFileVersion(gomock.Any(), sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              versionID,
	}).Return(sqlc.FileVersion{ID: versionID, StorageKey: "workspace/version"}, nil)
	storage.EXPECT().GetBucketBaseName().Return("bucket")

	info, err := svc.GetWorkspaceVersionDownloadInfo(context.Background(), workspaceID, fileID, versionID, callerID)
	require.NoError(t, err)
	assert.Equal(t, "workspace/version", info.ObjectKey)

	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), gomock.Any()).Return("viewer", nil)
	_, err = svc.RestoreWorkspaceVersion(context.Background(), workspaceID, fileID, versionID, callerID, nil)
	assert.ErrorIs(t, err, ErrWsForbidden)
}

func TestFileVersionService_EditorCannotManageAnotherUploadersVersions(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	repository := mocks.NewMockRepository(ctrl)
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), q, storage, repository)

	workspaceID := uuid.New()
	fileID := uuid.New()
	callerID := uuid.New()
	versionID := uuid.New()
	uploaderID := uuid.New()

	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), gomock.Any()).Return("editor", nil)
	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).Return(sqlc.WorkspaceFile{
		ID:          fileID,
		WorkspaceID: workspaceID,
		UploadedBy:  uploaderID,
	}, nil)

	_, err := svc.RestoreWorkspaceVersion(context.Background(), workspaceID, fileID, versionID, callerID, nil)
	assert.ErrorIs(t, err, ErrWsForbidden)
}

func TestFileVersionService_RejectsVersionFromAnotherFile(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

	workspaceID := uuid.New()
	fileID := uuid.New()
	callerID := uuid.New()
	versionID := uuid.New()
	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), gomock.Any()).Return("viewer", nil)
	q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).Return(sqlc.WorkspaceFile{ID: fileID}, nil)
	q.EXPECT().GetWorkspaceFileVersion(gomock.Any(), sqlc.GetWorkspaceFileVersionParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		ID:              versionID,
	}).Return(sqlc.FileVersion{}, sql.ErrNoRows)

	_, err := svc.GetWorkspaceVersion(context.Background(), workspaceID, fileID, versionID, callerID)
	assert.ErrorIs(t, err, ErrFileVersionNotFound)
}

func TestFileVersionService_PersonalVersionDoesNotLeakAcrossOwners(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	storage := mocks.NewMockObjectStorage(ctrl)
	svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

	ownerID := uuid.New()
	q.EXPECT().GetFileByOwnerAndID(gomock.Any(), sqlc.GetFileByOwnerAndIDParams{
		OwnerID: ownerID,
		ID:      42,
	}).Return(sqlc.File{}, sql.ErrNoRows)

	_, err := svc.GetPersonalVersion(context.Background(), ownerID, 42, uuid.New())
	assert.ErrorIs(t, err, ErrFileVersionNotFound)
}

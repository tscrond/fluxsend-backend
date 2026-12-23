package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestFileVersionService_DeletePersonalVersion(t *testing.T) {
	ownerID := uuid.New()
	fileID := int32(17)
	versionID := uuid.New()
	storageKey := uuid.NewString()
	const bucket = "personal-bucket"

	t.Run("deletes non-current metadata and object", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

		q.EXPECT().GetFileByOwnerAndID(gomock.Any(), sqlc.GetFileByOwnerAndIDParams{OwnerID: ownerID, ID: fileID}).
			Return(sqlc.File{ID: fileID, OwnerID: ownerID}, nil)
		q.EXPECT().GetPersonalFileVersion(gomock.Any(), sqlc.GetPersonalFileVersionParams{
			PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
			ID:             versionID,
		}).Return(sqlc.FileVersion{
			ID:             versionID,
			PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
			StorageKey:     storageKey,
		}, nil)
		q.EXPECT().DeletePersonalFileVersion(gomock.Any(), sqlc.DeletePersonalFileVersionParams{
			PersonalFileID: sql.NullInt32{Int32: fileID, Valid: true},
			ID:             versionID,
		}).Return(int64(1), nil)
		q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
			Return(sql.NullString{String: bucket, Valid: true}, nil)
		storage.EXPECT().GetBucketBaseName().Return("base-bucket")
		storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), storageKey, bucket).Return(nil)

		require.NoError(t, svc.DeletePersonalVersion(context.Background(), ownerID, fileID, versionID))
	})

	t.Run("rejects current version", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

		q.EXPECT().GetFileByOwnerAndID(gomock.Any(), gomock.Any()).
			Return(sqlc.File{ID: fileID, OwnerID: ownerID}, nil)
		q.EXPECT().GetPersonalFileVersion(gomock.Any(), gomock.Any()).
			Return(sqlc.FileVersion{ID: versionID, IsCurrent: true}, nil)

		err := svc.DeletePersonalVersion(context.Background(), ownerID, fileID, versionID)
		assert.ErrorIs(t, err, ErrFileVersionIsCurrent)
	})

	t.Run("cross-owner file is not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

		q.EXPECT().GetFileByOwnerAndID(gomock.Any(), gomock.Any()).Return(sqlc.File{}, sql.ErrNoRows)

		err := svc.DeletePersonalVersion(context.Background(), ownerID, fileID, versionID)
		assert.ErrorIs(t, err, ErrFileVersionNotFound)
	})

	t.Run("repeated delete returns not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

		q.EXPECT().GetFileByOwnerAndID(gomock.Any(), gomock.Any()).
			Return(sqlc.File{ID: fileID, OwnerID: ownerID}, nil)
		q.EXPECT().GetPersonalFileVersion(gomock.Any(), gomock.Any()).Return(sqlc.FileVersion{}, sql.ErrNoRows)

		err := svc.DeletePersonalVersion(context.Background(), ownerID, fileID, versionID)
		assert.ErrorIs(t, err, ErrFileVersionNotFound)
	})

	t.Run("storage cleanup failure keeps metadata delete authoritative", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

		q.EXPECT().GetFileByOwnerAndID(gomock.Any(), gomock.Any()).
			Return(sqlc.File{ID: fileID, OwnerID: ownerID}, nil)
		q.EXPECT().GetPersonalFileVersion(gomock.Any(), gomock.Any()).
			Return(sqlc.FileVersion{ID: versionID, StorageKey: storageKey}, nil)
		q.EXPECT().DeletePersonalFileVersion(gomock.Any(), gomock.Any()).Return(int64(1), nil)
		q.EXPECT().GetUserBucketById(gomock.Any(), ownerID).
			Return(sql.NullString{String: bucket, Valid: true}, nil)
		storage.EXPECT().GetBucketBaseName().Return("base-bucket")
		storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), storageKey, bucket).Return(errors.New("storage unavailable"))

		require.NoError(t, svc.DeletePersonalVersion(context.Background(), ownerID, fileID, versionID))
	})
}

func TestFileVersionService_DeleteWorkspaceVersion(t *testing.T) {
	workspaceID := uuid.New()
	fileID := uuid.New()
	versionID := uuid.New()
	ownerID := uuid.New()
	editorID := uuid.New()
	storageKey := workspaceID.String() + "/" + versionID.String()
	const baseBucket = "workspace-bucket"

	tests := []struct {
		name         string
		callerID     uuid.UUID
		callerRole   string
		uploadedBy   uuid.UUID
		wantErr      error
		expectDelete bool
	}{
		{
			name:         "admin deletes another member's non-current version",
			callerID:     ownerID,
			callerRole:   "admin",
			uploadedBy:   editorID,
			expectDelete: true,
		},
		{
			name:         "editor deletes own logical file version",
			callerID:     editorID,
			callerRole:   "editor",
			uploadedBy:   editorID,
			expectDelete: true,
		},
		{
			name:       "editor cannot delete another member's file version",
			callerID:   editorID,
			callerRole: "editor",
			uploadedBy: ownerID,
			wantErr:    ErrWsForbidden,
		},
		{
			name:       "viewer is forbidden",
			callerID:   ownerID,
			callerRole: "viewer",
			uploadedBy: editorID,
			wantErr:    ErrWsForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			q := mocks.NewMockQuerier(ctrl)
			storage := mocks.NewMockObjectStorage(ctrl)
			svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

			q.EXPECT().GetWorkspaceFileById(gomock.Any(), sqlc.GetWorkspaceFileByIdParams{
				ID:          fileID,
				WorkspaceID: workspaceID,
			}).Return(sqlc.WorkspaceFile{
				ID:          fileID,
				WorkspaceID: workspaceID,
				UploadedBy:  tt.uploadedBy,
			}, nil)

			if tt.expectDelete {
				q.EXPECT().GetWorkspaceFileVersion(gomock.Any(), sqlc.GetWorkspaceFileVersionParams{
					WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
					ID:              versionID,
				}).Return(sqlc.FileVersion{
					ID:              versionID,
					WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
					StorageKey:      storageKey,
				}, nil)
				q.EXPECT().DeleteWorkspaceFileVersion(gomock.Any(), sqlc.DeleteWorkspaceFileVersionParams{
					WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
					ID:              versionID,
				}).Return(int64(1), nil)
				storage.EXPECT().GetBucketBaseName().Return(baseBucket)
				storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), storageKey, baseBucket).Return(nil)
			}

			err := svc.DeleteWorkspaceVersion(context.Background(), workspaceID, fileID, versionID, tt.callerID, tt.callerRole)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}

	t.Run("current workspace version is rejected", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

		q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
			Return(sqlc.WorkspaceFile{ID: fileID, UploadedBy: ownerID}, nil)
		q.EXPECT().GetWorkspaceFileVersion(gomock.Any(), gomock.Any()).
			Return(sqlc.FileVersion{ID: versionID, IsCurrent: true}, nil)

		err := svc.DeleteWorkspaceVersion(context.Background(), workspaceID, fileID, versionID, ownerID, "owner")
		assert.ErrorIs(t, err, ErrFileVersionIsCurrent)
	})

	t.Run("cross-file version is not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		storage := mocks.NewMockObjectStorage(ctrl)
		svc := NewFileVersionService(zap.NewNop().Sugar(), q, storage)

		q.EXPECT().GetWorkspaceFileById(gomock.Any(), gomock.Any()).
			Return(sqlc.WorkspaceFile{ID: fileID, UploadedBy: ownerID}, nil)
		q.EXPECT().GetWorkspaceFileVersion(gomock.Any(), gomock.Any()).Return(sqlc.FileVersion{}, sql.ErrNoRows)

		err := svc.DeleteWorkspaceVersion(context.Background(), workspaceID, fileID, versionID, ownerID, "owner")
		assert.ErrorIs(t, err, ErrFileVersionNotFound)
	})
}

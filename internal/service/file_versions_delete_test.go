package service

import (
	"errors"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestFileVersionService_DeletePersonalVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	repo := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), repo.Queries(), storage, repo)

	userID := uuid.New()
	versionID := uuid.New()
	now := time.Now()
	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow(nil))

	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	mock.ExpectQuery("GetFileByOwnerAndID").WillReturnRows(fileSQLRows(sqlc.File{ID: 7, OwnerID: userID}))
	mock.ExpectQuery("GetPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(versionID, 7, 1, "old-key", 10, "checksum", false, now))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM file_versions\nWHERE personal_file_id = $1\n  AND id = $2\n  AND NOT is_current")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), "old-key", "fluxsend-"+userID.String()).Return(nil)
	mock.ExpectCommit()

	err = svc.DeletePersonalVersion(t.Context(), userID, 7, versionID)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileVersionService_DeletePersonalVersionRejectsCurrent(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	repo := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), repo.Queries(), storage, repo)

	userID := uuid.New()
	versionID := uuid.New()
	now := time.Now()
	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow(nil))
	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	mock.ExpectQuery("GetFileByOwnerAndID").WillReturnRows(fileSQLRows(sqlc.File{ID: 7, OwnerID: userID}))
	mock.ExpectQuery("GetPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(versionID, 7, 2, "current-key", 10, "checksum", true, now))
	mock.ExpectRollback()

	err = svc.DeletePersonalVersion(t.Context(), userID, 7, versionID)
	assert.ErrorIs(t, err, ErrFileVersionIsCurrent)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileVersionService_DeletePersonalVersionStorageFailureRollsBack(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	repo := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), repo.Queries(), storage, repo)

	userID := uuid.New()
	versionID := uuid.New()
	now := time.Now()
	storageErr := errors.New("storage unavailable")
	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow(nil))
	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	mock.ExpectQuery("GetFileByOwnerAndID").WillReturnRows(fileSQLRows(sqlc.File{ID: 7, OwnerID: userID}))
	mock.ExpectQuery("GetPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(versionID, 7, 1, "old-key", 10, "checksum", false, now))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM file_versions\nWHERE personal_file_id = $1\n  AND id = $2\n  AND NOT is_current")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), "old-key", "fluxsend-"+userID.String()).Return(storageErr)
	mock.ExpectRollback()

	err = svc.DeletePersonalVersion(t.Context(), userID, 7, versionID)
	assert.ErrorIs(t, err, storageErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileVersionService_DeleteWorkspaceVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	repo := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), repo.Queries(), storage, repo)

	workspaceID := uuid.New()
	fileID := uuid.New()
	callerID := uuid.New()
	versionID := uuid.New()
	now := time.Now()
	storage.EXPECT().GetBucketBaseName().Return("ws-bucket")
	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	mock.ExpectQuery("GetUserWorkspaceRole").WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("editor"))
	mock.ExpectQuery("GetWorkspaceFileById").WillReturnRows(workspaceFileRows(sqlc.WorkspaceFile{
		ID: fileID, WorkspaceID: workspaceID, UploadedBy: callerID, CreatedAt: now,
	}))
	mock.ExpectQuery("GetWorkspaceFileVersion").
		WillReturnRows(workspaceFileVersionRows(versionID, fileID, 1, "old-workspace-key", 10, "checksum", false, now))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM file_versions\nWHERE workspace_file_id = $1\n  AND id = $2\n  AND NOT is_current")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), "old-workspace-key", "ws-bucket").Return(nil)
	mock.ExpectCommit()

	err = svc.DeleteWorkspaceVersion(t.Context(), workspaceID, fileID, versionID, callerID)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

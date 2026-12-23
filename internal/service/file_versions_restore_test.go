package service

import (
	"context"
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

func TestFileVersionService_RestorePersonalVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	repo := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), repo.Queries(), storage, repo)

	userID := uuid.New()
	sourceID := uuid.New()
	currentID := uuid.New()
	now := time.Now()
	file := sqlc.File{
		ID:             42,
		FileName:       "report.txt",
		OwnerID:        userID,
		Md5Checksum:    "current-checksum",
		StorageMapping: currentID,
		CreatedAt:      now,
	}

	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery("GetFileByOwnerAndID").WillReturnRows(fileSQLRows(file))
	mock.ExpectQuery("GetPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(sourceID, 42, 1, "source-key", 10, "source-checksum", false, now))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow(nil))

	storage.EXPECT().CopyObject(
		gomock.Any(),
		"source-key",
		gomock.Any(),
		"fluxsend-"+userID.String(),
	).Return(nil)

	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	mock.ExpectQuery("GetFileByOwnerAndID").WillReturnRows(fileSQLRows(file))
	mock.ExpectQuery("GetPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(sourceID, 42, 1, "source-key", 10, "source-checksum", false, now))
	mock.ExpectQuery("GetCurrentPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(currentID, 42, 2, currentID.String(), 12, "current-checksum", true, now))
	mock.ExpectQuery("CheckUploadQuotaIncoming").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(false, false, false, int64(12), int64(10), int64(22), int64(1000)))
	mock.ExpectQuery("GetLatestPersonalFileVersionNumber").
		WillReturnRows(sqlmock.NewRows([]string{"latest"}).AddRow(int32(2)))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE file_versions\nSET is_current = false\nWHERE personal_file_id = $1\n  AND is_current")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("INSERT INTO file_versions").
		WillReturnRows(fileVersionSQLRows(uuid.New(), 42, 3, "restored-key", 10, "source-checksum", true, now))
	mock.ExpectExec("UPDATE files").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	result, err := svc.RestorePersonalVersion(context.Background(), userID, 42, sourceID, &currentID)
	require.NoError(t, err)
	assert.Equal(t, int32(3), result.VersionNumber)
	assert.True(t, result.IsCurrent)
	assert.Equal(t, "source-checksum", result.Checksum)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestFileVersionService_RestorePersonalVersionConflictCleansCopy(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	repo := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), repo.Queries(), storage, repo)

	userID := uuid.New()
	sourceID := uuid.New()
	currentID := uuid.New()
	expectedID := uuid.New()
	now := time.Now()
	file := sqlc.File{ID: 42, FileName: "report.txt", OwnerID: userID}

	storage.EXPECT().GetBucketBaseName().Return("fluxsend")
	mock.ExpectQuery("GetFileByOwnerAndID").WillReturnRows(fileSQLRows(file))
	mock.ExpectQuery("GetPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(sourceID, 42, 1, "source-key", 10, "source-checksum", false, now))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT user_bucket FROM users WHERE id = $1\n")).
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"user_bucket"}).AddRow(nil))

	var destinationKey string
	storage.EXPECT().CopyObject(gomock.Any(), "source-key", gomock.Any(), "fluxsend-"+userID.String()).
		DoAndReturn(func(_ context.Context, _, destination, _ string) error {
			destinationKey = destination
			return nil
		})
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), "fluxsend-"+userID.String()).
		DoAndReturn(func(_ context.Context, key, _ string) error {
			assert.Equal(t, destinationKey, key)
			return nil
		})

	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	mock.ExpectQuery("GetFileByOwnerAndID").WillReturnRows(fileSQLRows(file))
	mock.ExpectQuery("GetPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(sourceID, 42, 1, "source-key", 10, "source-checksum", false, now))
	mock.ExpectQuery("GetCurrentPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(currentID, 42, 2, currentID.String(), 12, "current-checksum", true, now))
	mock.ExpectRollback()

	_, err = svc.RestorePersonalVersion(context.Background(), userID, 42, sourceID, &expectedID)
	assert.ErrorIs(t, err, ErrVersionConflict)
	require.NoError(t, mock.ExpectationsWereMet())
}

package service

import (
	"database/sql"
	"regexp"
	"strings"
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

func TestValidateVersionComment(t *testing.T) {
	require.NoError(t, validateVersionComment(""))
	require.NoError(t, validateVersionComment(strings.Repeat("é", 500)))
	assert.ErrorIs(t, validateVersionComment(strings.Repeat("é", 501)), ErrVersionCommentTooLong)
	assert.ErrorIs(t, validateVersionComment("line one\nline two"), ErrVersionCommentInvalid)
	assert.ErrorIs(t, validateVersionComment("safe\x00hidden"), ErrVersionCommentInvalid)
}

func TestFileVersionService_UpdatePersonalVersionComment(t *testing.T) {
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	repo := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), repo.Queries(), storage, repo)

	userID := uuid.New()
	versionID := uuid.New()
	currentID := uuid.New()
	now := time.Now()
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("LockUserForUpdate").
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	dbMock.ExpectQuery("GetFileByOwnerAndID").
		WithArgs(userID, int32(7)).
		WillReturnRows(fileSQLRows(sqlc.File{ID: 7, OwnerID: userID}))
	dbMock.ExpectQuery("GetPersonalFileVersion").
		WithArgs(sql.NullInt32{Int32: 7, Valid: true}, versionID).
		WillReturnRows(fileVersionSQLRows(versionID, 7, 1, "version-key", 10, "checksum", false, now))
	dbMock.ExpectQuery("GetCurrentPersonalFileVersion").
		WithArgs(sql.NullInt32{Int32: 7, Valid: true}).
		WillReturnRows(fileVersionSQLRows(currentID, 7, 2, "current-key", 10, "checksum", true, now))
	dbMock.ExpectQuery(regexp.QuoteMeta("SET comment = NULLIF($3, '')")).
		WithArgs(sql.NullInt32{Int32: 7, Valid: true}, versionID, "approved").
		WillReturnRows(fileVersionCommentSQLRows(versionID, 7, 1, "version-key", 10, "checksum", "approved", false, now))
	dbMock.ExpectCommit()

	result, err := svc.UpdatePersonalVersionComment(t.Context(), userID, 7, versionID, "approved", &currentID)
	require.NoError(t, err)
	assert.Equal(t, "approved", result.Comment)
	assert.Equal(t, int32(1), result.VersionNumber)
	assert.False(t, result.IsCurrent)
	assert.Equal(t, int64(10), result.Size)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func TestFileVersionService_UpdatePersonalVersionCommentConflictRollsBack(t *testing.T) {
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	repo := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileVersionServiceWithRepository(zap.NewNop().Sugar(), repo.Queries(), storage, repo)

	userID := uuid.New()
	versionID := uuid.New()
	expectedID := uuid.New()
	currentID := uuid.New()
	now := time.Now()
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("LockUserForUpdate").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	dbMock.ExpectQuery("GetFileByOwnerAndID").WillReturnRows(fileSQLRows(sqlc.File{ID: 7, OwnerID: userID}))
	dbMock.ExpectQuery("GetPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(versionID, 7, 1, "version-key", 10, "checksum", false, now))
	dbMock.ExpectQuery("GetCurrentPersonalFileVersion").
		WillReturnRows(fileVersionSQLRows(currentID, 7, 2, "current-key", 10, "checksum", true, now))
	dbMock.ExpectRollback()

	_, err = svc.UpdatePersonalVersionComment(t.Context(), userID, 7, versionID, "approved", &expectedID)
	assert.ErrorIs(t, err, ErrVersionConflict)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func TestFileVersionService_UpdateWorkspaceVersionCommentRequiresWriter(t *testing.T) {
	db, dbMock, err := sqlmock.New()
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
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("LockWorkspace").
		WithArgs(workspaceID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	dbMock.ExpectQuery("GetUserWorkspaceRole").
		WithArgs(workspaceID, callerID).
		WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("viewer"))
	dbMock.ExpectRollback()

	_, err = svc.UpdateWorkspaceVersionComment(t.Context(), workspaceID, fileID, versionID, callerID, "line\nnot allowed", nil)
	assert.ErrorIs(t, err, ErrWsForbidden)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func TestFileVersionService_UpdateWorkspaceVersionCommentAllowsEditor(t *testing.T) {
	db, dbMock, err := sqlmock.New()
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
	currentID := uuid.New()
	now := time.Now()
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("LockWorkspace").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	dbMock.ExpectQuery("GetUserWorkspaceRole").WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("editor"))
	dbMock.ExpectQuery("GetWorkspaceFileById").
		WithArgs(fileID, workspaceID).
		WillReturnRows(workspaceFileRows(sqlc.WorkspaceFile{ID: fileID, WorkspaceID: workspaceID}))
	dbMock.ExpectQuery("GetWorkspaceFileVersion").
		WithArgs(uuid.NullUUID{UUID: fileID, Valid: true}, versionID).
		WillReturnRows(workspaceFileVersionRows(versionID, fileID, 1, "version-key", 10, "checksum", false, now))
	dbMock.ExpectQuery("GetCurrentWorkspaceFileVersion").
		WillReturnRows(workspaceFileVersionRows(currentID, fileID, 2, "current-key", 10, "checksum", true, now))
	dbMock.ExpectQuery(regexp.QuoteMeta("SET comment = NULLIF($3, '')")).
		WithArgs(uuid.NullUUID{UUID: fileID, Valid: true}, versionID, "").
		WillReturnRows(workspaceFileVersionCommentSQLRows(versionID, fileID, 1, "", "version-key", 10, "checksum", false, now))
	dbMock.ExpectCommit()

	result, err := svc.UpdateWorkspaceVersionComment(t.Context(), workspaceID, fileID, versionID, callerID, "", nil)
	require.NoError(t, err)
	assert.Empty(t, result.Comment)
	assert.Equal(t, fileID.String(), result.FileID)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func fileVersionCommentSQLRows(versionID uuid.UUID, fileID int32, versionNumber int32, storageKey string, size int64, checksum, comment string, current bool, createdAt time.Time) *sqlmock.Rows {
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
		sql.NullString{String: comment, Valid: comment != ""},
		current,
	)
}

func workspaceFileVersionCommentSQLRows(versionID, fileID uuid.UUID, versionNumber int32, comment, storageKey string, size int64, checksum string, current bool, createdAt time.Time) *sqlmock.Rows {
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
		sql.NullString{String: "application/pdf", Valid: true},
		sql.NullString{String: checksum, Valid: checksum != ""},
		uuid.NullUUID{},
		createdAt,
		uuid.NullUUID{},
		sql.NullString{String: comment, Valid: comment != ""},
		current,
	)
}

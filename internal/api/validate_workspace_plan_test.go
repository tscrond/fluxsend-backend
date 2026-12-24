package api

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func workspaceQuotaRows(fileCount, maxFiles int64) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"file_count", "total_bytes", "current_bytes", "history_bytes", "folder_count",
		"member_count", "api_key_count", "max_files_workspace",
		"max_total_storage_bytes_workspace", "max_users_workspace",
		"max_workspace_folders", "max_workspace_api_keys",
	}).AddRow(fileCount, int64(10), int64(10), int64(0), int64(0), int64(1), int64(0), maxFiles, int64(1000), int64(10), int64(10), int64(10))
}

func TestValidateWorkspaceUploadLimits_AllowsNewVersionAtFileLimit(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	deps.repo.EXPECT().Queries().Return(sqlc.New(db)).Times(2)

	workspaceID := uuid.New()
	callerID := uuid.New()
	mock.ExpectQuery(regexp.QuoteMeta("GetWorkspaceFileByName")).
		WithArgs(workspaceID, "/docs", "report.pdf").
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "md5_checksum", "path"}).
			AddRow(uuid.New(), "report.pdf", "checksum", "/docs"))
	mock.ExpectQuery("GetWorkspaceQuotaDetails").
		WillReturnRows(workspaceQuotaRows(1, 1))

	exceeded, err := srv.validateWorkspaceUploadLimits(context.Background(), workspaceID, "docs/", "report.pdf", 10, callerID, false)
	require.NoError(t, err)
	require.Nil(t, exceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestValidateWorkspaceUploadLimits_RejectsNewFileAtFileLimit(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	deps.repo.EXPECT().Queries().Return(sqlc.New(db)).Times(2)

	workspaceID := uuid.New()
	callerID := uuid.New()
	mock.ExpectQuery("GetWorkspaceFileByName").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("GetWorkspaceQuotaDetails").
		WillReturnRows(workspaceQuotaRows(1, 1))

	_, err = srv.validateWorkspaceUploadLimits(context.Background(), workspaceID, "/", "new.pdf", 10, callerID, false)
	require.True(t, errors.Is(err, ErrWorkspaceFilesLimitExceeded))
	require.NoError(t, mock.ExpectationsWereMet())
}

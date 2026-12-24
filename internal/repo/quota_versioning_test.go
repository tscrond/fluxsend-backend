package repo_test

import (
	"database/sql"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestVersionAwareQuotaQueries(t *testing.T) {
	dsn := os.Getenv("FLUXSEND_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("FLUXSEND_TEST_DATABASE_URL is required for PostgreSQL query tests")
	}

	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	tx, err := db.Begin()
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	planID := uuid.New()
	userID := uuid.New()
	workspaceID := uuid.New()
	_, err = tx.Exec(`
		INSERT INTO plans (
			id, name, max_total_storage_bytes, max_file_size_bytes, max_files,
			max_files_sent_per_day, max_shares_per_day, max_files_workspace,
			max_user_workspaces, max_total_storage_bytes_workspace, max_users_workspace,
			max_workspace_folders, max_private_api_keys, max_workspace_api_keys
		) VALUES ($1, $2, 500, 1000, 2, 1, 10, 2, 10, 500, 10, 10, 10, 10)`,
		planID, "quota-test-"+planID.String(),
	)
	require.NoError(t, err)
	_, err = tx.Exec(
		`INSERT INTO users (id, user_email, plan_id) VALUES ($1, $2, $3)`,
		userID, "quota-"+userID.String()+"@example.com", planID,
	)
	require.NoError(t, err)

	var currentFileID, historicalFileID int32
	err = tx.QueryRow(`
		INSERT INTO files (owner_id, file_name, size, md5_checksum, storage_mapping)
		VALUES ($1, 'current.txt', 100, 'current', $2) RETURNING id`,
		userID, uuid.New(),
	).Scan(&currentFileID)
	require.NoError(t, err)
	err = tx.QueryRow(`
		INSERT INTO files (owner_id, file_name, size, md5_checksum, storage_mapping)
		VALUES ($1, 'historical.txt', 300, 'current-v2', $2) RETURNING id`,
		userID, uuid.New(),
	).Scan(&historicalFileID)
	require.NoError(t, err)

	_, err = tx.Exec(`
		INSERT INTO file_versions
			(personal_file_id, version_number, storage_key, size, checksum, created_by, is_current)
		VALUES
			($1, 1, $2, 100, 'current', $3, true),
			($4, 1, $5, 50, 'history', $3, false),
			($4, 2, $6, 300, 'current-v2', $3, true)`,
		currentFileID, uuid.NewString(), userID,
		historicalFileID, uuid.NewString(), uuid.NewString(),
	)
	require.NoError(t, err)

	queries := sqlc.New(tx)
	personalQuota, err := queries.CheckUploadQuotaIncoming(t.Context(), sqlc.CheckUploadQuotaIncomingParams{
		ID: userID, Size: 60, FileName: "current.txt",
	})
	require.NoError(t, err)
	require.False(t, personalQuota.FilesExceeded)
	require.True(t, personalQuota.DailyExceeded)
	require.True(t, personalQuota.StorageExceeded)
	require.Equal(t, int64(400), personalQuota.CurrentBytes)
	require.Equal(t, int64(50), personalQuota.HistoryBytes)
	require.Equal(t, int64(450), personalQuota.TotalBytes)

	_, err = tx.Exec(
		`INSERT INTO workspaces (id, slug, name, owner_id) VALUES ($1, $2, 'Quota', $3)`,
		workspaceID, "quota-"+workspaceID.String(), userID,
	)
	require.NoError(t, err)
	workspaceFileID := uuid.New()
	folderID := uuid.New()
	_, err = tx.Exec(`
		INSERT INTO workspace_files
			(id, workspace_id, uploaded_by, file_name, file_type, size, md5_checksum, path)
		VALUES
			($1, $2, $3, 'current.txt', 'text/plain', 300, 'current-v2', '/'),
			($4, $2, $3, 'docs', 'inode/directory', 0, NULL, '/')`,
		workspaceFileID, workspaceID, userID, folderID,
	)
	require.NoError(t, err)
	_, err = tx.Exec(`
		INSERT INTO file_versions
			(workspace_file_id, version_number, storage_key, size, checksum, created_by, is_current)
		VALUES
			($1, 1, $2, 50, 'history', $3, false),
			($1, 2, $4, 300, 'current-v2', $3, true)`,
		workspaceFileID, uuid.NewString(), userID, uuid.NewString(),
	)
	require.NoError(t, err)

	workspaceQuota, err := queries.GetWorkspaceQuotaDetails(t.Context(), workspaceID)
	require.NoError(t, err)
	require.Equal(t, int64(1), workspaceQuota.FileCount)
	require.Equal(t, int64(1), workspaceQuota.FolderCount)
	require.Equal(t, int64(300), workspaceQuota.CurrentBytes)
	require.Equal(t, int64(50), workspaceQuota.HistoryBytes)
	require.Equal(t, int64(350), workspaceQuota.TotalBytes)

	candidate, err := queries.GetOldestRemovableWorkspaceFileVersion(
		t.Context(),
		sqlc.GetOldestRemovableWorkspaceFileVersionParams{
			WorkspaceID:  workspaceID,
			CallerID:     userID,
			CanDeleteAny: true,
		},
	)
	require.NoError(t, err)
	require.Equal(t, int32(1), candidate.VersionNumber)

	_, err = queries.GetOldestRemovableWorkspaceFileVersion(
		t.Context(),
		sqlc.GetOldestRemovableWorkspaceFileVersionParams{
			WorkspaceID: workspaceID,
			CallerID:    uuid.New(),
		},
	)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

package repo_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestVersionRetentionMigrations(t *testing.T) {
	databaseURL := os.Getenv("FLUXSEND_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("FLUXSEND_TEST_DATABASE_URL is required for PostgreSQL migration tests")
	}

	adminDB, err := sql.Open("postgres", databaseURL)
	require.NoError(t, err)
	require.NoError(t, adminDB.Ping())

	schema := "plan_retention_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = adminDB.Exec("CREATE EXTENSION IF NOT EXISTS pgcrypto")
	require.NoError(t, err)
	_, err = adminDB.Exec("CREATE SCHEMA " + pq.QuoteIdentifier(schema))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = adminDB.Exec("DROP SCHEMA IF EXISTS " + pq.QuoteIdentifier(schema) + " CASCADE")
		_ = adminDB.Close()
	})

	scopedURL := databaseURLWithSearchPath(t, databaseURL, schema)
	db, err := sql.Open("postgres", scopedURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	migrations, err := migrate.New("file://"+filepath.ToSlash(migrationsDir(t)), scopedURL)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = migrations.Close()
	})
	require.NoError(t, migrations.Migrate(32))

	_, err = db.Exec(`
		INSERT INTO plans (
			name, max_total_storage_bytes, max_file_size_bytes, max_files,
			max_files_sent_per_day, max_shares_per_day, max_files_workspace,
			max_user_workspaces, max_total_storage_bytes_workspace,
			max_users_workspace, max_workspace_folders,
			max_private_api_keys, max_workspace_api_keys
		) VALUES ('existing', 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1)`)
	require.NoError(t, err)

	ownerID := uuid.New()
	workspaceID := uuid.New()
	_, err = db.Exec(`INSERT INTO users (id, user_email) VALUES ($1, $2)`, ownerID, "retention-owner@example.test")
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE users SET plan_id = (SELECT id FROM plans WHERE name = 'existing') WHERE id = $1`, ownerID)
	require.NoError(t, err)
	_, err = db.Exec(
		`INSERT INTO workspaces (id, slug, name, owner_id) VALUES ($1, $2, 'Retention', $3)`,
		workspaceID, "retention-"+workspaceID.String(), ownerID,
	)
	require.NoError(t, err)

	require.NoError(t, migrations.Up())
	rows, err := db.Query(`SELECT max_file_versions, version_retention_seconds FROM plans`)
	require.NoError(t, err)
	defer rows.Close()
	count := 0
	for rows.Next() {
		var versions, seconds int64
		require.NoError(t, rows.Scan(&versions, &seconds))
		require.Equal(t, int64(50), versions)
		require.Equal(t, int64(604800), seconds)
		count++
	}
	require.GreaterOrEqual(t, count, 4)

	var omittedVersions, omittedSeconds, nullVersions, nullSeconds sql.NullInt64
	err = db.QueryRow(`
		INSERT INTO plans (
			name, max_total_storage_bytes, max_file_size_bytes, max_files,
			max_files_sent_per_day, max_shares_per_day, max_files_workspace,
			max_user_workspaces, max_total_storage_bytes_workspace,
			max_users_workspace, max_workspace_folders,
			max_private_api_keys, max_workspace_api_keys
		) VALUES ('omitted', 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1)
		RETURNING max_file_versions, version_retention_seconds`,
	).Scan(&omittedVersions, &omittedSeconds)
	require.NoError(t, err)
	require.Equal(t, int64(50), omittedVersions.Int64)
	require.Equal(t, int64(604800), omittedSeconds.Int64)

	err = db.QueryRow(`
		INSERT INTO plans (
			name, max_total_storage_bytes, max_file_size_bytes, max_files,
			max_files_sent_per_day, max_shares_per_day, max_files_workspace,
			max_user_workspaces, max_total_storage_bytes_workspace,
			max_users_workspace, max_workspace_folders,
			max_private_api_keys, max_workspace_api_keys,
			max_file_versions, version_retention_seconds
		) VALUES ('unlimited', 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, NULL, 3600)
		RETURNING max_file_versions, version_retention_seconds`,
	).Scan(&nullVersions, &nullSeconds)
	require.NoError(t, err)
	require.False(t, nullVersions.Valid)
	require.Equal(t, int64(3600), nullSeconds.Int64)

	var inheritedVersions, inheritedSeconds sql.NullInt64
	var updatedBy uuid.NullUUID
	var updatedAt sql.NullTime
	err = db.QueryRow(`
		SELECT max_file_versions, version_retention_seconds, retention_updated_by, retention_updated_at
		FROM workspaces WHERE id = $1`,
		workspaceID,
	).Scan(&inheritedVersions, &inheritedSeconds, &updatedBy, &updatedAt)
	require.NoError(t, err)
	require.False(t, inheritedVersions.Valid, "existing workspaces must inherit their plan")
	require.False(t, inheritedSeconds.Valid, "existing workspaces must inherit their plan")
	require.False(t, updatedBy.Valid)
	require.False(t, updatedAt.Valid)

	_, err = db.Exec(`
		INSERT INTO plans (
			name, max_total_storage_bytes, max_file_size_bytes, max_files,
			max_files_sent_per_day, max_shares_per_day, version_retention_seconds
		) VALUES ('null-age', 1, 1, 1, 1, 1, NULL)`)
	require.Error(t, err, "plan age retention is always finite")

	var fileID int32
	var fileSeconds sql.NullInt64
	var fileUpdatedBy uuid.NullUUID
	var fileUpdatedAt sql.NullTime
	err = db.QueryRow(`
		INSERT INTO files (owner_id, file_name, md5_checksum)
		VALUES ($1, 'migration.txt', 'checksum')
		RETURNING id, version_retention_seconds, retention_updated_by, retention_updated_at`,
		ownerID,
	).Scan(&fileID, &fileSeconds, &fileUpdatedBy, &fileUpdatedAt)
	require.NoError(t, err)
	require.False(t, fileSeconds.Valid, "existing and new files inherit until given an override")
	require.False(t, fileUpdatedBy.Valid)
	require.False(t, fileUpdatedAt.Valid)

	workspaceFileID := uuid.New()
	var workspaceFileSeconds sql.NullInt64
	var workspaceFileUpdatedBy uuid.NullUUID
	var workspaceFileUpdatedAt sql.NullTime
	err = db.QueryRow(`
		INSERT INTO workspace_files (id, workspace_id, uploaded_by, file_name)
		VALUES ($1, $2, $3, 'migration.txt')
		RETURNING version_retention_seconds, retention_updated_by, retention_updated_at`,
		workspaceFileID, workspaceID, ownerID,
	).Scan(&workspaceFileSeconds, &workspaceFileUpdatedBy, &workspaceFileUpdatedAt)
	require.NoError(t, err)
	require.False(t, workspaceFileSeconds.Valid, "workspace files inherit until given an override")
	require.False(t, workspaceFileUpdatedBy.Valid)
	require.False(t, workspaceFileUpdatedAt.Valid)

	_, err = db.Exec(`UPDATE files SET version_retention_seconds = 3599 WHERE id = $1`, fileID)
	require.Error(t, err)
	_, err = db.Exec(`UPDATE workspace_files SET version_retention_seconds = 31536001 WHERE id = $1`, workspaceFileID)
	require.Error(t, err)

	operationID := uuid.New()
	uploadID := uuid.New()
	_, err = db.Exec(`
		INSERT INTO file_version_operations (
			id, workspace_id, target_upload_id, actor_kind, actor_id,
			action, outcome, correlation_id, attempt_key
		) VALUES ($1, $2, $3, 'session', $4, 'upload_complete', 'failed', $5, $6)`,
		operationID, workspaceID, uploadID, ownerID.String(),
		"correlation-"+operationID.String(), "attempt-"+operationID.String(),
	)
	require.NoError(t, err, "failed workspace upload history can retain its workspace association")

	require.NoError(t, migrations.Migrate(36), "file retention must roll back after the later workspace-share migration")
	var rolledBackWorkspaceID uuid.NullUUID
	require.NoError(t, db.QueryRow(`
		SELECT workspace_id FROM file_version_operations WHERE id = $1`, operationID).
		Scan(&rolledBackWorkspaceID))
	require.False(t, rolledBackWorkspaceID.Valid)
}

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

func TestPlanVersionRetentionMigration(t *testing.T) {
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

	require.NoError(t, migrations.Up())
	rows, err := db.Query(`SELECT max_file_versions, version_retention_days FROM plans`)
	require.NoError(t, err)
	defer rows.Close()
	count := 0
	for rows.Next() {
		var versions, days int64
		require.NoError(t, rows.Scan(&versions, &days))
		require.Equal(t, int64(50), versions)
		require.Equal(t, int64(365), days)
		count++
	}
	require.GreaterOrEqual(t, count, 4)

	var omittedVersions, omittedDays, nullVersions, nullDays sql.NullInt64
	err = db.QueryRow(`
		INSERT INTO plans (
			name, max_total_storage_bytes, max_file_size_bytes, max_files,
			max_files_sent_per_day, max_shares_per_day, max_files_workspace,
			max_user_workspaces, max_total_storage_bytes_workspace,
			max_users_workspace, max_workspace_folders,
			max_private_api_keys, max_workspace_api_keys
		) VALUES ('omitted', 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1)
		RETURNING max_file_versions, version_retention_days`,
	).Scan(&omittedVersions, &omittedDays)
	require.NoError(t, err)
	require.Equal(t, int64(50), omittedVersions.Int64)
	require.Equal(t, int64(365), omittedDays.Int64)

	err = db.QueryRow(`
		INSERT INTO plans (
			name, max_total_storage_bytes, max_file_size_bytes, max_files,
			max_files_sent_per_day, max_shares_per_day, max_files_workspace,
			max_user_workspaces, max_total_storage_bytes_workspace,
			max_users_workspace, max_workspace_folders,
			max_private_api_keys, max_workspace_api_keys,
			max_file_versions, version_retention_days
		) VALUES ('unlimited', 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, NULL, NULL)
		RETURNING max_file_versions, version_retention_days`,
	).Scan(&nullVersions, &nullDays)
	require.NoError(t, err)
	require.False(t, nullVersions.Valid)
	require.False(t, nullDays.Valid)
}

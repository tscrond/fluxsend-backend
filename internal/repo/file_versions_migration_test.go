package repo_test

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type fileVersionRecord struct {
	id         uuid.UUID
	version    int32
	storageKey string
	size       int64
	mimeType   sql.NullString
	checksum   sql.NullString
	createdBy  uuid.NullUUID
	createdAt  time.Time
	isCurrent  bool
	sourceID   uuid.NullUUID
	comment    sql.NullString
}

func TestFileVersionsMigration_BackfillAndInvariants(t *testing.T) {
	databaseURL := os.Getenv("FLUXSEND_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("FLUXSEND_TEST_DATABASE_URL is required for PostgreSQL migration tests")
	}

	adminDB, err := sql.Open("postgres", databaseURL)
	require.NoError(t, err)
	require.NoError(t, adminDB.Ping())

	schema := "file_versions_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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

	migrationsDir := migrationsDir(t)
	m, err := migrate.New("file://"+filepath.ToSlash(migrationsDir), scopedURL)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = m.Close()
	})

	require.NoError(t, m.Migrate(30))

	ownerID := uuid.MustParse("00000000-0000-0000-0000-000000000101")
	workspaceID := uuid.MustParse("00000000-0000-0000-0000-000000000102")
	workspaceFileID := uuid.MustParse("00000000-0000-0000-0000-000000000103")
	workspaceFileOtherPathID := uuid.MustParse("00000000-0000-0000-0000-000000000104")
	workspaceFolderID := uuid.MustParse("00000000-0000-0000-0000-000000000105")
	personalMapping := uuid.MustParse("00000000-0000-0000-0000-000000000106")
	personalNullSizeMapping := uuid.MustParse("00000000-0000-0000-0000-000000000107")
	personalCreatedAt := time.Date(2025, 2, 3, 4, 5, 6, 7000, time.UTC)
	personalNullSizeCreatedAt := time.Date(2025, 2, 4, 5, 6, 7, 8000, time.UTC)
	workspaceCreatedAt := time.Date(2025, 2, 5, 6, 7, 8, 9000, time.UTC)
	workspaceOtherPathCreatedAt := time.Date(2025, 2, 6, 7, 8, 9, 10000, time.UTC)
	folderCreatedAt := time.Date(2025, 2, 7, 8, 9, 10, 11000, time.UTC)

	_, err = db.Exec(
		`INSERT INTO users (id, user_email) VALUES ($1, $2)`,
		ownerID,
		"file-version-migration@example.test",
	)
	require.NoError(t, err)

	var personalFileID int32
	err = db.QueryRow(
		`INSERT INTO files
			(owner_id, file_name, file_type, size, md5_checksum, storage_mapping, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)
		 RETURNING id`,
		ownerID,
		"docs/report.pdf",
		"application/pdf",
		int64(100),
		"checksum-1",
		personalMapping,
		personalCreatedAt,
	).Scan(&personalFileID)
	require.NoError(t, err)

	var personalNullSizeFileID int32
	err = db.QueryRow(
		`INSERT INTO files
			(owner_id, file_name, file_type, size, md5_checksum, storage_mapping, created_at)
		 VALUES ($1, $2, NULL, NULL, $3, $4, $5)
		 RETURNING id`,
		ownerID,
		"legacy/no-size.bin",
		"checksum-2",
		personalNullSizeMapping,
		personalNullSizeCreatedAt,
	).Scan(&personalNullSizeFileID)
	require.NoError(t, err)

	_, err = db.Exec(
		`INSERT INTO workspaces (id, slug, name, owner_id) VALUES ($1, $2, $3, $4)`,
		workspaceID,
		"file-version-migration",
		"File Version Migration",
		ownerID,
	)
	require.NoError(t, err)

	_, err = db.Exec(
		`INSERT INTO workspace_files
			(id, workspace_id, uploaded_by, file_name, file_type, size, md5_checksum, path, created_at)
		 VALUES
			($1, $2, $3, 'report.pdf', 'application/pdf', 50, 'workspace-checksum-1', '/contracts', $4),
			($5, $2, $3, 'report.pdf', 'application/octet-stream', 25, NULL, '/archive', $6),
			($7, $2, $3, 'contracts', 'inode/directory', 0, NULL, '/', $8)`,
		workspaceFileID,
		workspaceID,
		ownerID,
		workspaceCreatedAt,
		workspaceFileOtherPathID,
		workspaceOtherPathCreatedAt,
		workspaceFolderID,
		folderCreatedAt,
	)
	require.NoError(t, err)

	require.NoError(t, m.Steps(1))

	personalVersion := loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE personal_file_id = $1`,
		personalFileID,
	)
	require.Equal(t, int32(1), personalVersion.version)
	require.Equal(t, personalMapping.String(), personalVersion.storageKey)
	require.Equal(t, int64(100), personalVersion.size)
	require.Equal(t, sql.NullString{String: "application/pdf", Valid: true}, personalVersion.mimeType)
	require.Equal(t, sql.NullString{String: "checksum-1", Valid: true}, personalVersion.checksum)
	require.True(t, personalVersion.createdBy.Valid)
	require.Equal(t, ownerID, personalVersion.createdBy.UUID)
	require.True(t, personalVersion.createdAt.Equal(personalCreatedAt))
	require.True(t, personalVersion.isCurrent)
	require.False(t, personalVersion.sourceID.Valid)
	require.False(t, personalVersion.comment.Valid)

	personalNullSizeVersion := loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE personal_file_id = $1`,
		personalNullSizeFileID,
	)
	require.Equal(t, int32(1), personalNullSizeVersion.version)
	require.Equal(t, personalNullSizeMapping.String(), personalNullSizeVersion.storageKey)
	require.Equal(t, int64(0), personalNullSizeVersion.size)
	require.False(t, personalNullSizeVersion.mimeType.Valid)
	require.Equal(t, sql.NullString{String: "checksum-2", Valid: true}, personalNullSizeVersion.checksum)
	require.True(t, personalNullSizeVersion.createdAt.Equal(personalNullSizeCreatedAt))
	require.True(t, personalNullSizeVersion.isCurrent)

	workspaceVersion := loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE workspace_file_id = $1`,
		workspaceFileID,
	)
	require.Equal(t, int32(1), workspaceVersion.version)
	require.Equal(t, workspaceID.String()+"/"+workspaceFileID.String(), workspaceVersion.storageKey)
	require.Equal(t, int64(50), workspaceVersion.size)
	require.Equal(t, sql.NullString{String: "application/pdf", Valid: true}, workspaceVersion.mimeType)
	require.Equal(t, sql.NullString{String: "workspace-checksum-1", Valid: true}, workspaceVersion.checksum)
	require.True(t, workspaceVersion.createdBy.Valid)
	require.Equal(t, ownerID, workspaceVersion.createdBy.UUID)
	require.True(t, workspaceVersion.createdAt.Equal(workspaceCreatedAt))
	require.True(t, workspaceVersion.isCurrent)

	workspaceOtherPathVersion := loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE workspace_file_id = $1`,
		workspaceFileOtherPathID,
	)
	require.Equal(t, int32(1), workspaceOtherPathVersion.version)
	require.Equal(t, workspaceID.String()+"/"+workspaceFileOtherPathID.String(), workspaceOtherPathVersion.storageKey)
	require.False(t, workspaceOtherPathVersion.checksum.Valid)
	require.True(t, workspaceOtherPathVersion.isCurrent)

	var folderVersionCount int
	err = db.QueryRow(`SELECT COUNT(*) FROM file_versions WHERE workspace_file_id = $1`, workspaceFolderID).Scan(&folderVersionCount)
	require.NoError(t, err)
	require.Zero(t, folderVersionCount)

	var personalVersionCount, workspaceVersionCount int
	err = db.QueryRow(
		`SELECT
			(SELECT COUNT(*) FROM file_versions WHERE personal_file_id IS NOT NULL),
			(SELECT COUNT(*) FROM file_versions WHERE workspace_file_id IS NOT NULL)`,
	).Scan(&personalVersionCount, &workspaceVersionCount)
	require.NoError(t, err)
	require.Equal(t, 2, personalVersionCount)
	require.Equal(t, 2, workspaceVersionCount)

	_, err = db.Exec(
		`INSERT INTO file_versions
			(personal_file_id, version_number, storage_key, size, created_by, is_current)
		 VALUES ($1, 2, 'duplicate-current', 1, $2, true)`,
		personalFileID,
		ownerID,
	)
	require.Error(t, err, "only one current version should be allowed per personal file")

	_, err = db.Exec(
		`INSERT INTO file_versions
			(personal_file_id, version_number, storage_key, size, created_by, is_current)
		 VALUES ($1, 1, 'duplicate-number', 1, $2, false)`,
		personalFileID,
		ownerID,
	)
	require.Error(t, err, "version numbers should be unique within a personal file")

	_, err = db.Exec(
		`INSERT INTO file_versions
			(workspace_file_id, version_number, storage_key, size, created_by, is_current)
		 VALUES ($1, 2, 'duplicate-workspace-current', 1, $2, true)`,
		workspaceFileID,
		ownerID,
	)
	require.Error(t, err, "only one current version should be allowed per workspace file")

	_, err = db.Exec(
		`INSERT INTO file_versions
			(workspace_file_id, version_number, storage_key, size, created_by, is_current)
		 VALUES ($1, 1, 'duplicate-workspace-number', 1, $2, false)`,
		workspaceFileID,
		ownerID,
	)
	require.Error(t, err, "version numbers should be unique within a workspace file")

	_, err = db.Exec(
		`INSERT INTO file_versions
			(personal_file_id, workspace_file_id, version_number, storage_key, size)
		 VALUES ($1, $2, 2, 'two-parents', 1)`,
		personalFileID,
		workspaceFileID,
	)
	require.Error(t, err, "a version must belong to exactly one logical file")

	_, err = db.Exec(
		`INSERT INTO file_versions (version_number, storage_key, size)
		 VALUES (2, 'no-parent', 1)`,
	)
	require.Error(t, err, "a version without a logical file must be rejected")

	_, err = db.Exec(
		`INSERT INTO file_versions
			(personal_file_id, version_number, storage_key, size)
		 VALUES (999999999, 1, 'missing-file', 1)`,
	)
	require.Error(t, err, "a version with a missing logical file must be rejected")

	_, err = db.Exec(`UPDATE files SET file_name = 'archive/report.pdf' WHERE id = $1`, personalFileID)
	require.NoError(t, err)
	_, err = db.Exec(
		`UPDATE workspace_files SET file_name = 'report-renamed.pdf', path = '/moved' WHERE id = $1`,
		workspaceFileID,
	)
	require.NoError(t, err)

	personalVersion = loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE personal_file_id = $1`,
		personalFileID,
	)
	require.Equal(t, int32(1), personalVersion.version)
	require.Equal(t, personalMapping.String(), personalVersion.storageKey)
	require.True(t, personalVersion.isCurrent)

	workspaceVersion = loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE workspace_file_id = $1`,
		workspaceFileID,
	)
	require.Equal(t, int32(1), workspaceVersion.version)
	require.Equal(t, workspaceID.String()+"/"+workspaceFileID.String(), workspaceVersion.storageKey)
	require.True(t, workspaceVersion.isCurrent)

	newPersonalMapping := uuid.MustParse("00000000-0000-0000-0000-000000000108")
	var laterPersonalFileID int32
	err = db.QueryRow(
		`INSERT INTO files
			(owner_id, file_name, file_type, size, md5_checksum, storage_mapping)
		 VALUES ($1, 'added-after-migration.txt', 'text/plain', 12, 'later-checksum', $2)
		 RETURNING id`,
		ownerID,
		newPersonalMapping,
	).Scan(&laterPersonalFileID)
	require.NoError(t, err)
	laterWorkspaceFileID := uuid.MustParse("00000000-0000-0000-0000-000000000109")
	_, err = db.Exec(
		`INSERT INTO workspace_files
			(id, workspace_id, uploaded_by, file_name, file_type, size, md5_checksum, path)
		 VALUES ($1, $2, $3, 'later.txt', 'text/plain', 8, 'later-workspace-checksum', '/')`,
		laterWorkspaceFileID,
		workspaceID,
		ownerID,
	)
	require.NoError(t, err)

	upSQL, err := os.ReadFile(filepath.Join(migrationsDir, "000031_file_versions.up.sql"))
	require.NoError(t, err)
	_, err = db.Exec(string(upSQL))
	require.NoError(t, err, "migration SQL should be safe to rerun")

	err = db.QueryRow(
		`SELECT
			(SELECT COUNT(*) FROM file_versions WHERE personal_file_id IS NOT NULL),
			(SELECT COUNT(*) FROM file_versions WHERE workspace_file_id IS NOT NULL)`,
	).Scan(&personalVersionCount, &workspaceVersionCount)
	require.NoError(t, err)
	require.Equal(t, 3, personalVersionCount)
	require.Equal(t, 3, workspaceVersionCount)

	laterPersonalVersion := loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE personal_file_id = $1`,
		laterPersonalFileID,
	)
	require.Equal(t, int32(1), laterPersonalVersion.version)
	require.Equal(t, newPersonalMapping.String(), laterPersonalVersion.storageKey)
	require.True(t, laterPersonalVersion.isCurrent)

	laterWorkspaceVersion := loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE workspace_file_id = $1`,
		laterWorkspaceFileID,
	)
	require.Equal(t, int32(1), laterWorkspaceVersion.version)
	require.Equal(t, workspaceID.String()+"/"+laterWorkspaceFileID.String(), laterWorkspaceVersion.storageKey)
	require.True(t, laterWorkspaceVersion.isCurrent)

	appendedVersionID := uuid.MustParse("00000000-0000-0000-0000-000000000110")
	tx, err := db.Begin()
	require.NoError(t, err)
	_, err = tx.Exec(
		`UPDATE file_versions
		 SET is_current = false
		 WHERE personal_file_id = $1 AND version_number = 1`,
		personalFileID,
	)
	require.NoError(t, err)
	_, err = tx.Exec(
		`INSERT INTO file_versions
			(id, personal_file_id, version_number, storage_key, size, mime_type, checksum, created_by, is_current)
		 VALUES ($1, $2, 2, $3, 101, 'application/pdf', 'checksum-v2', $4, true)`,
		appendedVersionID,
		personalFileID,
		appendedVersionID.String(),
		ownerID,
	)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	originalVersion := loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE personal_file_id = $1 AND version_number = 1`,
		personalFileID,
	)
	require.Equal(t, personalMapping.String(), originalVersion.storageKey)
	require.False(t, originalVersion.isCurrent)

	appendedVersion := loadFileVersion(t, db,
		`SELECT id, version_number, storage_key, size, mime_type, checksum,
		        created_by, created_at, is_current, source_version_id, comment
		 FROM file_versions
		 WHERE personal_file_id = $1 AND version_number = 2`,
		personalFileID,
	)
	require.Equal(t, appendedVersionID, appendedVersion.id)
	require.Equal(t, appendedVersionID.String(), appendedVersion.storageKey)
	require.Equal(t, int64(101), appendedVersion.size)
	require.True(t, appendedVersion.isCurrent)

	require.NoError(t, m.Steps(1))
	var resultVersionColumn sql.NullString
	err = db.QueryRow(
		`SELECT column_name
		 FROM information_schema.columns
		 WHERE table_schema = current_schema()
		   AND table_name = 'file_uploads'
		   AND column_name = 'result_version_id'`,
	).Scan(&resultVersionColumn)
	require.NoError(t, err)
	require.True(t, resultVersionColumn.Valid)

	require.NoError(t, m.Steps(-1))
	require.NoError(t, m.Steps(-1))
	var versionTable sql.NullString
	err = db.QueryRow(`SELECT to_regclass('file_versions')`).Scan(&versionTable)
	require.NoError(t, err)
	require.False(t, versionTable.Valid)

	var logicalFileCount, workspaceFileCount int
	err = db.QueryRow(
		`SELECT
			(SELECT COUNT(*) FROM files),
			(SELECT COUNT(*) FROM workspace_files)`,
	).Scan(&logicalFileCount, &workspaceFileCount)
	require.NoError(t, err)
	require.Equal(t, 3, logicalFileCount)
	require.Equal(t, 4, workspaceFileCount)
}

func loadFileVersion(t *testing.T, db *sql.DB, query string, args ...any) fileVersionRecord {
	t.Helper()

	var version fileVersionRecord
	err := db.QueryRow(query, args...).Scan(
		&version.id,
		&version.version,
		&version.storageKey,
		&version.size,
		&version.mimeType,
		&version.checksum,
		&version.createdBy,
		&version.createdAt,
		&version.isCurrent,
		&version.sourceID,
		&version.comment,
	)
	require.NoError(t, err)
	return version
}

func databaseURLWithSearchPath(t *testing.T, databaseURL, schema string) string {
	t.Helper()

	parsed, err := url.Parse(databaseURL)
	require.NoError(t, err)
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func migrationsDir(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(file), "migrations")
}

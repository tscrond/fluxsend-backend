package repo_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestPinnedSharesResolveTargetsAndFailClosed(t *testing.T) {
	databaseURL := os.Getenv("FLUXSEND_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("FLUXSEND_TEST_DATABASE_URL is required for PostgreSQL migration tests")
	}
	_, db := migrateShareTestDB(t, databaseURL)
	ctx := context.Background()
	q := sqlc.New(db)

	userID := uuid.New()
	email := "shares-" + userID.String() + "@example.test"
	_, err := db.Exec(`INSERT INTO users (id, user_email) VALUES ($1, $2)`, userID, email)
	require.NoError(t, err)

	privateToken := "private-" + uuid.NewString()
	var fileID int32
	err = db.QueryRow(
		`INSERT INTO files (owner_id, file_name, md5_checksum, storage_mapping, private_download_token)
		 VALUES ($1, 'report.pdf', 'logical', $2, $3) RETURNING id`,
		userID,
		uuid.New(),
		privateToken,
	).Scan(&fileID)
	require.NoError(t, err)

	versions := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	insertVersion := func(id uuid.UUID, number int32, current bool) {
		t.Helper()
		_, insertErr := db.Exec(
			`INSERT INTO file_versions
				(id, personal_file_id, version_number, storage_key, size, checksum, is_current)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, fileID, number, id.String(), int64(number), "checksum", current,
		)
		require.NoError(t, insertErr)
	}
	insertVersion(versions[0], 1, false)
	insertVersion(versions[1], 2, true)
	var pinnedVersionCount int
	countPinnedVersion := func() {
		err := db.QueryRow(`SELECT COUNT(*) FROM file_versions WHERE id = $1`, versions[0]).Scan(&pinnedVersionCount)
		require.NoError(t, err)
	}
	countPinnedVersion()
	require.Equal(t, 1, pinnedVersionCount)

	expiresAt := time.Now().Add(time.Hour)
	currentToken := "current-" + uuid.NewString()
	_, err = q.InsertPublicShare(ctx, sqlc.InsertPublicShareParams{
		SharedBy:     sql.NullString{String: email, Valid: true},
		FileID:       sql.NullInt32{Int32: fileID, Valid: true},
		ExpiresAt:    expiresAt,
		SharingToken: currentToken,
	})
	require.NoError(t, err)
	requireObject(t, q, currentToken, versions[1])
	requirePrivateObject(t, q, privateToken, versions[1])
	countPinnedVersion()
	require.Equal(t, 1, pinnedVersionCount)

	err = q.ClearCurrentPersonalFileVersion(ctx, sql.NullInt32{Int32: fileID, Valid: true})
	require.NoError(t, err)
	insertVersion(versions[2], 3, true)
	requireObject(t, q, currentToken, versions[2])
	requirePrivateObject(t, q, privateToken, versions[2])
	countPinnedVersion()
	require.Equal(t, 1, pinnedVersionCount)

	pinnedToken := "pinned-" + uuid.NewString()
	_, err = q.InsertPinnedPublicShare(ctx, sqlc.InsertPinnedPublicShareParams{
		SharedBy:        sql.NullString{String: email, Valid: true},
		FileID:          sql.NullInt32{Int32: fileID, Valid: true},
		ExpiresAt:       expiresAt,
		SharingToken:    pinnedToken,
		PinnedVersionID: uuid.NullUUID{UUID: versions[0], Valid: true},
	})
	require.NoError(t, err)
	requireObject(t, q, pinnedToken, versions[0])

	// Reusing the same pin keeps the original URL and target.
	samePin, err := q.InsertPinnedPublicShare(ctx, sqlc.InsertPinnedPublicShareParams{
		SharedBy:        sql.NullString{String: email, Valid: true},
		FileID:          sql.NullInt32{Int32: fileID, Valid: true},
		ExpiresAt:       expiresAt.Add(time.Hour),
		SharingToken:    "replacement-" + uuid.NewString(),
		PinnedVersionID: uuid.NullUUID{UUID: versions[0], Valid: true},
	})
	require.NoError(t, err)
	require.Equal(t, pinnedToken, samePin.SharingToken)

	var otherFileID int32
	err = db.QueryRow(
		`INSERT INTO files (owner_id, file_name, md5_checksum, storage_mapping)
		 VALUES ($1, 'other.pdf', 'other', $2) RETURNING id`,
		userID,
		uuid.New(),
	).Scan(&otherFileID)
	require.NoError(t, err)
	otherVersion := uuid.New()
	_, err = db.Exec(
		`INSERT INTO file_versions
			(id, personal_file_id, version_number, storage_key, size, checksum, is_current)
		 VALUES ($1, $2, 1, $3, 1, 'other', true)`,
		otherVersion,
		otherFileID,
		otherVersion.String(),
	)
	require.NoError(t, err)

	// Even a malformed cross-file pin inserted outside the service cannot
	// resolve another logical file's object.
	crossToken := "cross-" + uuid.NewString()
	_, err = db.Exec(
		`INSERT INTO shares
			(shared_by, file_id, expires_at, sharing_token, is_version_pinned, pinned_version_id)
		 VALUES ($1, $2, $3, $4, true, $5)`,
		email, fileID, expiresAt, crossToken, otherVersion,
	)
	require.NoError(t, err)
	_, err = q.GetBucketAndObjectFromToken(ctx, crossToken)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Deleting the pinned version nulls its target but preserves the marker.
	_, err = db.Exec(`DELETE FROM file_versions WHERE id = $1`, versions[0])
	require.NoError(t, err)
	var marker bool
	var target uuid.NullUUID
	err = db.QueryRow(
		`SELECT is_version_pinned, pinned_version_id FROM shares WHERE sharing_token = $1`,
		pinnedToken,
	).Scan(&marker, &target)
	require.NoError(t, err)
	require.True(t, marker)
	require.False(t, target.Valid)
	_, err = q.GetBucketAndObjectFromToken(ctx, pinnedToken)
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = q.GetPublicShareMetadata(ctx, pinnedToken)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Quota counts share rows, including the retained dead pin.
	quota, err := q.CheckShareQuotaIncoming(ctx, sqlc.CheckShareQuotaIncomingParams{
		ID:        userID,
		Requested: 8,
	})
	require.NoError(t, err)
	require.True(t, quota)
}

func requireObject(t *testing.T, q *sqlc.Queries, token string, want uuid.UUID) {
	t.Helper()
	row, err := q.GetBucketAndObjectFromToken(context.Background(), token)
	require.NoError(t, err)
	require.Equal(t, want, row.StorageMapping)
}

func requirePrivateObject(t *testing.T, q *sqlc.Queries, token string, want uuid.UUID) {
	t.Helper()
	row, err := q.GetBucketObjectAndOwnerFromPrivateToken(
		context.Background(),
		sql.NullString{String: token, Valid: true},
	)
	require.NoError(t, err)
	require.Equal(t, want, row.ObjectName)
}

func migrateShareTestDB(t *testing.T, databaseURL string) (*migrate.Migrate, *sql.DB) {
	t.Helper()
	adminDB, err := sql.Open("postgres", databaseURL)
	require.NoError(t, err)
	require.NoError(t, adminDB.Ping())

	schema := "pinned_shares_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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

	migrationsDir, err := filepath.Abs(filepath.Join("..", "repo", "migrations"))
	require.NoError(t, err)
	m, err := migrate.New("file://"+filepath.ToSlash(migrationsDir), scopedURL)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = m.Close() })
	require.NoError(t, m.Up())
	return m, db
}

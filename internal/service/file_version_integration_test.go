package service

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestPublishPersonalFileVersion_ConcurrentCompletions(t *testing.T) {
	databaseURL := os.Getenv("FLUXSEND_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("FLUXSEND_TEST_DATABASE_URL is required for PostgreSQL concurrency tests")
	}

	adminDB, err := sql.Open("postgres", databaseURL)
	require.NoError(t, err)
	require.NoError(t, adminDB.Ping())

	schema := "personal_version_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = adminDB.Exec("CREATE EXTENSION IF NOT EXISTS pgcrypto")
	require.NoError(t, err)
	_, err = adminDB.Exec("CREATE SCHEMA " + pq.QuoteIdentifier(schema))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = adminDB.Exec("DROP SCHEMA IF EXISTS " + pq.QuoteIdentifier(schema) + " CASCADE")
		_ = adminDB.Close()
	})

	parsedURL, err := url.Parse(databaseURL)
	require.NoError(t, err)
	query := parsedURL.Query()
	query.Set("search_path", schema)
	parsedURL.RawQuery = query.Encode()
	scopedURL := parsedURL.String()

	db, err := sql.Open("postgres", scopedURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	migrationsPath, err := filepath.Abs(filepath.Join("..", "repo", "migrations"))
	require.NoError(t, err)
	migrator, err := migrate.New("file://"+filepath.ToSlash(migrationsPath), scopedURL)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = migrator.Close()
	})
	require.NoError(t, migrator.Up())

	ownerID := uuid.New()
	_, err = db.Exec(
		`INSERT INTO users (id, user_email) VALUES ($1, $2)`,
		ownerID,
		"version-concurrency@example.test",
	)
	require.NoError(t, err)

	versionIDs := []uuid.UUID{uuid.New(), uuid.New()}
	start := make(chan struct{})
	results := make(chan error, len(versionIDs))
	var wg sync.WaitGroup

	for i, versionID := range versionIDs {
		wg.Add(1)
		go func(index int, id uuid.UUID) {
			defer wg.Done()
			<-start
			results <- publishConcurrentVersion(db, ownerID, index, id)
		}(i, versionID)
	}

	close(start)
	wg.Wait()
	close(results)
	for publishErr := range results {
		require.NoError(t, publishErr)
	}

	files, err := sqlc.New(db).GetFilesByOwner(context.Background(), ownerID)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "contract.pdf", files[0].FileName)

	rows, err := db.Query(`
		SELECT version_number, storage_key, is_current
		FROM file_versions
		WHERE personal_file_id = $1
		ORDER BY version_number`,
		files[0].ID,
	)
	require.NoError(t, err)
	defer rows.Close()

	var numbers []int32
	var storageKeys []string
	currentCount := 0
	for rows.Next() {
		var number int32
		var storageKey string
		var isCurrent bool
		require.NoError(t, rows.Scan(&number, &storageKey, &isCurrent))
		numbers = append(numbers, number)
		storageKeys = append(storageKeys, storageKey)
		if isCurrent {
			currentCount++
		}
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int32{1, 2}, numbers)
	require.ElementsMatch(t, []string{versionIDs[0].String(), versionIDs[1].String()}, storageKeys)
	require.Equal(t, 1, currentCount)
}

func publishConcurrentVersion(db *sql.DB, ownerID uuid.UUID, index int, versionID uuid.UUID) error {
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlc.New(tx)
	if _, err := queries.LockUserForUpdate(ctx, ownerID); err != nil {
		return err
	}
	if _, err := publishPersonalFileVersion(
		ctx,
		queries,
		ownerID,
		"contract.pdf",
		sql.NullString{String: "application/pdf", Valid: true},
		int64(100+index),
		"checksum-"+versionID.String(),
		versionID,
		"private-token-"+versionID.String(),
	); err != nil {
		return err
	}
	return tx.Commit()
}

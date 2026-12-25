package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"mime/multipart"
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
	"github.com/microcosm-cc/bluemonday"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func openVersionTestDB(t *testing.T) *sql.DB {
	t.Helper()
	databaseURL := os.Getenv("FLUXSEND_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("FLUXSEND_TEST_DATABASE_URL is required for PostgreSQL tests")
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
	return db
}

func TestPublishPersonalFileVersion_ConcurrentCompletions(t *testing.T) {
	db := openVersionTestDB(t)

	ownerID := uuid.New()
	_, err := db.Exec(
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

func TestFileService_Upload_ConcurrentQuotaLimit(t *testing.T) {
	db := openVersionTestDB(t)

	planID := uuid.New()
	ownerID := uuid.New()
	_, err := db.Exec(`
		INSERT INTO plans (
			id, name, max_total_storage_bytes, max_file_size_bytes, max_files,
			max_files_sent_per_day, max_shares_per_day, max_files_workspace,
			max_user_workspaces, max_total_storage_bytes_workspace, max_users_workspace,
			max_workspace_folders, max_private_api_keys, max_workspace_api_keys
		) VALUES ($1, $2, 5, 5, 10, 10, 10, 10, 10, 100, 10, 10, 10, 10)`,
		planID,
		"quota-concurrency-"+planID.String(),
	)
	require.NoError(t, err)
	_, err = db.Exec(
		`INSERT INTO users (id, user_email, plan_id) VALUES ($1, $2, $3)`,
		ownerID,
		"quota-concurrency-"+ownerID.String()+"@example.test",
		planID,
	)
	require.NoError(t, err)

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	var keysMu sync.Mutex
	var putKeys []string
	var deletedKeys []string
	storage.EXPECT().GetBucketBaseName().Return("bucket").AnyTimes()
	storage.EXPECT().
		PutObject(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), int64(5), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, key string, _ io.Reader, _ int64, _ string) (*storagetypes.PutObjectResult, error) {
			keysMu.Lock()
			putKeys = append(putKeys, key)
			keysMu.Unlock()
			return &storagetypes.PutObjectResult{MD5: key, Size: 5, ContentType: "text/plain"}, nil
		}).
		Times(2)
	storage.EXPECT().
		DeleteObjectFromBucket(gomock.Any(), gomock.Any(), "bucket-"+ownerID.String()).
		DoAndReturn(func(_ context.Context, key, _ string) error {
			keysMu.Lock()
			deletedKeys = append(deletedKeys, key)
			keysMu.Unlock()
			return nil
		}).
		Times(1)

	queries := sqlc.New(db)
	repository := &apiKeyTestRepository{db: db, queries: queries}
	svc := NewFileService(zap.NewNop().Sugar(), queries, storage, bluemonday.UGCPolicy(), repository)

	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- svc.Upload(context.Background(), &filedata.FileData{
				MultipartFile:  memoryMultipartFile{bytes.NewReader([]byte("hello"))},
				RequestHeaders: &multipart.FileHeader{Filename: "limited.txt", Size: 5},
				OwnerUserID:    ownerID,
			})
		}()
	}

	close(start)
	wg.Wait()
	close(results)

	successes := 0
	rejections := 0
	for uploadErr := range results {
		switch {
		case uploadErr == nil:
			successes++
		case errors.Is(uploadErr, ErrStorageQuotaExceeded):
			rejections++
		default:
			require.NoError(t, uploadErr)
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 1, rejections)

	var versionCount, currentCount int
	var totalBytes int64
	var storageKey string
	err = db.QueryRow(`
		SELECT COUNT(*), COALESCE(SUM(size), 0), COUNT(*) FILTER (WHERE is_current)
		FROM file_versions`).Scan(&versionCount, &totalBytes, &currentCount)
	require.NoError(t, err)
	require.Equal(t, 1, versionCount)
	require.Equal(t, int64(5), totalBytes)
	require.Equal(t, 1, currentCount)
	require.NoError(t, db.QueryRow(`SELECT storage_key FROM file_versions`).Scan(&storageKey))

	keysMu.Lock()
	defer keysMu.Unlock()
	require.Len(t, putKeys, 2)
	require.Len(t, deletedKeys, 1)
	require.Contains(t, putKeys, storageKey)
	assert.NotEqual(t, storageKey, deletedKeys[0])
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

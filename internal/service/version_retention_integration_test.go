package service

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestVersionRetention_DryRunDoesNotMutate(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID, fileID, keys := seedPersonalRetentionVersions(t, db, 4, 2)
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	storage.EXPECT().GetBucketBaseName().Return("bucket").AnyTimes()
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	svc := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(db), testRetentionRepository{db: db}, storage, VersionRetentionOptions{
		BatchSize: 10, MaxBytes: 1000,
	})

	result, err := svc.DryRun(t.Context())

	require.NoError(t, err)
	assert.Equal(t, RetentionModeDryRun, result.Mode)
	assert.Zero(t, result.Deleted)
	assert.Zero(t, result.Bytes)
	assert.Len(t, result.Candidates, 2)
	assert.Equal(t, keys[0], result.Candidates[0].StorageKey)
	assert.Equal(t, keys[1], result.Candidates[1].StorageKey)
	assert.Equal(t, int64(20), result.EstimatedBytes)
	assertPersonalRetentionState(t, db, ownerID, fileID, 4, 0, 0)
}

func TestVersionRetention_ZeroByteHistoryIsRemovedWithoutReportingBytes(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID, fileID, _ := seedPersonalRetentionVersions(t, db, 2, 1)
	_, err := db.Exec(`
		UPDATE file_versions
		SET size = 0
		WHERE personal_file_id = $1 AND version_number = 1`, fileID)
	require.NoError(t, err)

	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	storage.EXPECT().GetBucketBaseName().Return("bucket").AnyTimes()
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
	svc := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(db), testRetentionRepository{db: db}, storage, VersionRetentionOptions{
		BatchSize: 10, MaxBytes: 1000,
	})

	result, err := svc.RunOnce(t.Context())

	require.NoError(t, err)
	assert.Equal(t, int64(1), result.Deleted)
	assert.Zero(t, result.Bytes)
	assertPersonalRetentionState(t, db, ownerID, fileID, 1, 0, 1)
}

func TestVersionRetention_TwoWorkersDeleteEachCandidateOnce(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID, fileID, _ := seedPersonalRetentionVersions(t, db, 4, 2)
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	storage.EXPECT().GetBucketBaseName().Return("bucket").AnyTimes()
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(2)
	options := VersionRetentionOptions{BatchSize: 1, MaxBytes: 1000}
	first := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(db), testRetentionRepository{db: db}, storage, options)
	second := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(db), testRetentionRepository{db: db}, storage, options)

	start := make(chan struct{})
	results := make(chan RetentionRunResult, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, svc := range []*VersionRetentionService{first, second} {
		svc := svc
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, err := svc.RunOnce(context.Background())
			results <- result
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var deleted int64
	var releasedBytes int64
	for result := range results {
		deleted += result.Deleted
		releasedBytes += result.Bytes
	}
	assert.Equal(t, int64(2), deleted)
	assert.Equal(t, int64(20), releasedBytes)
	assertPersonalRetentionState(t, db, ownerID, fileID, 2, 0, 2)
}

func TestVersionRetention_StorageFailureIsRetryableAndAudited(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID, fileID, _ := seedPersonalRetentionVersions(t, db, 2, 1)
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	storage.EXPECT().GetBucketBaseName().Return("bucket").AnyTimes()
	gomock.InOrder(
		storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("storage unavailable")),
		storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
	)
	options := VersionRetentionOptions{BatchSize: 1, MaxBytes: 1000, RetryDelay: time.Hour}
	svc := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(db), testRetentionRepository{db: db}, storage, options)

	first, err := svc.RunOnce(t.Context())
	require.Error(t, err)
	assert.Zero(t, first.Deleted)
	assert.Equal(t, int64(1), first.Failed)
	assert.Zero(t, first.Bytes)
	assertPersonalRetentionState(t, db, ownerID, fileID, 1, 1, 1)

	second, err := svc.RunOnce(t.Context())
	require.NoError(t, err, "the retry delay keeps the failed release out of the immediate next run")
	assert.Zero(t, second.Bytes)

	_, err = db.Exec(`UPDATE file_version_retention_releases SET retry_after = now() - interval '1 second'`)
	require.NoError(t, err)
	third, err := svc.RunOnce(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(1), third.Deleted)
	assert.Equal(t, int64(10), third.Bytes, "bytes are reported only when the retried storage release succeeds")
	assertPersonalRetentionState(t, db, ownerID, fileID, 1, 0, 2)
}

func TestVersionRetention_ConcurrentPolicyAndCurrentChangesAreSafe(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID, fileID, _ := seedPersonalRetentionVersions(t, db, 2, 1)
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	storage.EXPECT().GetBucketBaseName().Return("bucket").AnyTimes()
	started := make(chan struct{})
	continueRelease := make(chan struct{})
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, string, string) error {
			close(started)
			<-continueRelease
			return nil
		})
	svc := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(db), testRetentionRepository{db: db}, storage, VersionRetentionOptions{
		BatchSize: 1, MaxBytes: 1000,
	})
	resultCh := make(chan RetentionRunResult, 1)
	errCh := make(chan error, 1)
	go func() {
		result, err := svc.RunOnce(context.Background())
		resultCh <- result
		errCh <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("retention did not reach storage deletion")
	}

	_, err := db.Exec(`UPDATE plans SET max_file_versions = 10 WHERE name = 'free'`)
	require.NoError(t, err)
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	_, err = tx.Exec(`UPDATE file_versions SET is_current = false WHERE personal_file_id = $1`, fileID)
	require.NoError(t, err)
	_, err = tx.Exec(`
		INSERT INTO file_versions
			(personal_file_id, version_number, storage_key, size, is_current)
		VALUES ($1, 3, $2, 10, true)`, fileID, uuid.NewString())
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	close(continueRelease)

	result := <-resultCh
	require.NoError(t, <-errCh)
	assert.Equal(t, int64(1), result.Deleted)
	assert.Equal(t, int64(10), result.Bytes)
	var currentNumber int32
	require.NoError(t, db.QueryRow(`
		SELECT version_number FROM file_versions
		WHERE personal_file_id = $1 AND is_current`, fileID).Scan(&currentNumber))
	assert.Equal(t, int32(3), currentNumber)
	assertPersonalRetentionState(t, db, ownerID, fileID, 2, 0, 1)
}

func TestVersionRetention_AppliesWorkspaceEffectivePolicy(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID := uuid.New()
	workspaceID := uuid.New()
	fileID := uuid.New()
	_, err := db.Exec(
		`INSERT INTO users (id, user_email) VALUES ($1, $2)`,
		ownerID, "workspace-retention-"+ownerID.String()+"@example.test",
	)
	require.NoError(t, err)
	_, err = db.Exec(
		`INSERT INTO workspaces (id, slug, name, owner_id, max_file_versions) VALUES ($1, $2, 'Retention', $3, 1)`,
		workspaceID, "retention-"+workspaceID.String(), ownerID,
	)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO workspace_files
			(id, workspace_id, uploaded_by, file_name, file_type, size, md5_checksum, path)
		VALUES ($1, $2, $3, 'workspace.txt', 'text/plain', 10, 'workspace', '/')`,
		fileID, workspaceID, ownerID,
	)
	require.NoError(t, err)
	for number, current := range []bool{false, true} {
		_, err = db.Exec(`
			INSERT INTO file_versions
				(workspace_file_id, version_number, storage_key, size, is_current)
			VALUES ($1, $2, $3, 10, $4)`,
			fileID, number+1, uuid.NewString(), current,
		)
		require.NoError(t, err)
	}
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	storage.EXPECT().GetBucketBaseName().Return("workspace-bucket").AnyTimes()
	storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), "workspace-bucket").Return(nil)
	svc := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(db), testRetentionRepository{db: db}, storage, VersionRetentionOptions{
		BatchSize: 10, MaxBytes: 1000,
	})

	result, err := svc.RunOnce(t.Context())

	require.NoError(t, err)
	assert.Equal(t, int64(1), result.Deleted)
	assert.Equal(t, int64(10), result.Bytes)
	var versions int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM file_versions WHERE workspace_file_id = $1`, fileID).Scan(&versions))
	assert.Equal(t, 1, versions)
	var operations int
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*) FROM file_version_operations
		WHERE workspace_file_id = $1 AND workspace_id = $2 AND action = 'retention'`, fileID, workspaceID).Scan(&operations))
	assert.Equal(t, 1, operations)
}

func TestVersionRetention_PendingReleaseCompletesAfterLogicalFileDeletion(t *testing.T) {
	db := openVersionTestDB(t)
	_, fileID, _ := seedPersonalRetentionVersions(t, db, 2, 1)
	ctrl := gomock.NewController(t)
	storage := mocks.NewMockObjectStorage(ctrl)
	storage.EXPECT().GetBucketBaseName().Return("bucket").AnyTimes()
	gomock.InOrder(
		storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("temporary failure")),
		storage.EXPECT().DeleteObjectFromBucket(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil),
	)
	svc := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(db), testRetentionRepository{db: db}, storage, VersionRetentionOptions{
		BatchSize: 1, MaxBytes: 1000, RetryDelay: time.Hour,
	})
	_, err := svc.RunOnce(t.Context())
	require.Error(t, err)

	_, err = db.Exec(`DELETE FROM files WHERE id = $1`, fileID)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE file_version_retention_releases SET retry_after = now() - interval '1 second'`)
	require.NoError(t, err)
	result, err := svc.RunOnce(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(1), result.Deleted)
	assert.Equal(t, int64(10), result.Bytes)
	assertPersonalRetentionState(t, db, uuid.Nil, fileID, 0, 0, 0)
}

type testRetentionRepository struct {
	db      *sql.DB
	queries *sqlc.Queries
}

func (r testRetentionRepository) IsInitialized() bool { return r.db != nil }
func (r testRetentionRepository) Close() error        { return nil }
func (r testRetentionRepository) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	return r.db.BeginTx(ctx, opts)
}
func (r testRetentionRepository) Queries() *sqlc.Queries {
	if r.queries == nil {
		return sqlc.New(r.db)
	}
	return r.queries
}

func seedPersonalRetentionVersions(t *testing.T, db *sql.DB, versionCount int, limit int) (uuid.UUID, int32, []string) {
	t.Helper()
	ownerID := uuid.New()
	_, err := db.Exec(
		`INSERT INTO users (id, user_email, plan_id) VALUES ($1, $2, '00000000-0000-0000-0000-000000000001')`,
		ownerID, "retention-"+ownerID.String()+"@example.test",
	)
	require.NoError(t, err)
	_, err = db.Exec(`
		UPDATE plans
		SET max_file_versions = $1, version_retention_days = 36500
		WHERE id = '00000000-0000-0000-0000-000000000001'`, limit)
	require.NoError(t, err)
	var fileID int32
	err = db.QueryRow(`
		INSERT INTO files
			(owner_id, file_name, size, md5_checksum, storage_mapping)
		VALUES ($1, 'retention.txt', 10, $2, $3)
		RETURNING id`,
		ownerID, "checksum-"+uuid.NewString(), uuid.New(),
	).Scan(&fileID)
	require.NoError(t, err)
	keys := make([]string, 0, versionCount)
	now := time.Now().UTC()
	for number := 1; number <= versionCount; number++ {
		key := uuid.NewString()
		keys = append(keys, key)
		_, err := db.Exec(`
			INSERT INTO file_versions
				(personal_file_id, version_number, storage_key, size, created_at, is_current)
			VALUES ($1, $2, $3, 10, $4, $5)`,
			fileID, number, key, now.Add(-time.Duration(versionCount-number)*time.Minute), number == versionCount,
		)
		require.NoError(t, err)
	}
	return ownerID, fileID, keys
}

func assertPersonalRetentionState(
	t *testing.T,
	db *sql.DB,
	ownerID uuid.UUID,
	fileID int32,
	wantVersions int,
	wantReleases int,
	wantOperations int,
) {
	t.Helper()
	var versions, releases, operations int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM file_versions WHERE personal_file_id = $1`, fileID).Scan(&versions))
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM file_version_retention_releases`).Scan(&releases))
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*) FROM file_version_operations
		WHERE personal_file_id = $1 AND actor_kind = 'worker'`, fileID).Scan(&operations))
	assert.Equal(t, wantVersions, versions)
	assert.Equal(t, wantReleases, releases)
	assert.Equal(t, wantOperations, operations)
	_ = ownerID
}

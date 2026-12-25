package service

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/operation"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestVersionOperations_AllActionsOutcomesAndExactlyOnce(t *testing.T) {
	db := openVersionTestDB(t)
	_, fileID, _ := seedPersonalRetentionVersions(t, db, 2, 2)
	queries := sqlc.New(db)
	recorder := NewVersionOperationRecorder(queries)
	actions := []string{
		VersionActionUploadComplete,
		VersionActionRestore,
		VersionActionDelete,
		VersionActionCommentUpdate,
		VersionActionRetention,
	}
	for _, action := range actions {
		for _, outcome := range []string{VersionOutcomeSucceeded, VersionOutcomeFailed} {
			attemptCtx := logger.WithRequestID(context.Background(), "correlation-test-"+action+"-"+outcome)
			attemptCtx = operation.WithActor(attemptCtx, operation.Actor{
				Kind:    operation.ActorAPIKey,
				ID:      uuid.NewString(),
				Display: "deploy key (abcd1234…)",
			})
			input := VersionOperationInput{
				Action:  action,
				Target:  VersionOperationTarget{PersonalFileID: &fileID},
				Outcome: outcome,
				Reason:  "safe_reason",
				Source:  "integration_test",
				Detail:  map[string]any{"comment_present": true},
			}
			require.NoError(t, recorder.Record(attemptCtx, queries, input))
			require.NoError(t, recorder.Record(attemptCtx, queries, input), "retrying the same attempt is a no-op")
		}
	}

	var rows int
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*) FROM file_version_operations
		WHERE personal_file_id = $1`, fileID).Scan(&rows))
	assert.Equal(t, 10, rows)
	var actorKind, outcome, correlation string
	require.NoError(t, db.QueryRow(`
		SELECT actor_kind, outcome, correlation_id
		FROM file_version_operations
		WHERE personal_file_id = $1 AND action = 'comment_update' AND outcome = 'succeeded'`, fileID).
		Scan(&actorKind, &outcome, &correlation))
	assert.Equal(t, operation.ActorAPIKey, actorKind)
	assert.Equal(t, VersionOutcomeSucceeded, outcome)
	assert.Equal(t, "correlation-test-comment_update-succeeded", correlation)
}

func TestVersionOperations_CommentHistoryRedactsTextAndDeduplicatesRetries(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID, fileID, _ := seedPersonalRetentionVersions(t, db, 2, 2)
	queries := sqlc.New(db)
	repository := testRetentionRepository{db: db}
	recorder := NewVersionOperationRecorder(queries)
	svc := NewFileVersionServiceWithVersionOperations(
		zap.NewNop().Sugar(), queries, nil, repository, recorder,
	)
	actorID := uuid.NewString()
	ctx := logger.WithRequestID(context.Background(), "comment-request")
	ctx = operation.WithActor(ctx, operation.Actor{Kind: operation.ActorAPIKey, ID: actorID, Display: "release (safe…)"})
	const secretComment = "approved by security — DO NOT EXPOSE THIS TEXT"
	versionID := currentVersionID(t, db, fileID)

	_, err := svc.UpdatePersonalVersionComment(ctx, ownerID, fileID, versionID, secretComment, nil)
	require.NoError(t, err)
	_, err = svc.UpdatePersonalVersionComment(ctx, ownerID, fileID, versionID, secretComment, nil)
	require.NoError(t, err)

	var count int
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*) FROM file_version_operations
		WHERE personal_file_id = $1 AND action = 'comment_update'`, fileID).Scan(&count))
	assert.Equal(t, 1, count)
	var actorKind, actorIDStored, actorDisplay, correlation string
	var detail []byte
	require.NoError(t, db.QueryRow(`
		SELECT actor_kind, actor_id, actor_display, correlation_id, detail
		FROM file_version_operations
		WHERE personal_file_id = $1 AND action = 'comment_update'`, fileID).
		Scan(&actorKind, &actorIDStored, &actorDisplay, &correlation, &detail))
	assert.Equal(t, operation.ActorAPIKey, actorKind)
	assert.Equal(t, actorID, actorIDStored)
	assert.Equal(t, "release (safe…)", actorDisplay)
	assert.Equal(t, "comment-request", correlation)
	assert.NotContains(t, string(detail), secretComment)
	assert.JSONEq(t, `{"comment_present":true}`, string(detail))

	invalidCtx := logger.WithRequestID(context.Background(), "invalid-comment-request")
	longComment := strings.Repeat("x", maxVersionCommentLength+1)
	for range 2 {
		_, err = svc.UpdatePersonalVersionComment(invalidCtx, ownerID, fileID, versionID, longComment, nil)
		require.ErrorIs(t, err, ErrVersionCommentTooLong)
	}
	var outcome, reason string
	require.NoError(t, db.QueryRow(`
		SELECT outcome, reason FROM file_version_operations
		WHERE personal_file_id = $1 AND correlation_id = $2`, fileID, "invalid-comment-request").
		Scan(&outcome, &reason))
	assert.Equal(t, VersionOutcomeInvalid, outcome)
	assert.Equal(t, "invalid_comment", reason)
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*) FROM file_version_operations
		WHERE personal_file_id = $1 AND correlation_id = $2`, fileID, "invalid-comment-request").Scan(&count))
	assert.Equal(t, 1, count)
	var storedComment string
	require.NoError(t, db.QueryRow(`SELECT comment FROM file_versions WHERE id = $1`, versionID).Scan(&storedComment))
	assert.Equal(t, secretComment, storedComment)
}

func TestVersionOperations_HistoryPaginationAndAccess(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID, fileID, _ := seedPersonalRetentionVersions(t, db, 2, 2)
	queries := sqlc.New(db)
	recorder := NewVersionOperationRecorder(queries)
	ctx := context.Background()
	for index, action := range []string{VersionActionRestore, VersionActionDelete, VersionActionCommentUpdate} {
		require.NoError(t, recorder.Record(ctx, queries, VersionOperationInput{
			DefaultActorKind: operation.ActorSession,
			DefaultActorID:   ownerID.String(),
			Action:           action,
			Target:           VersionOperationTarget{PersonalFileID: &fileID},
			Outcome:          VersionOutcomeSucceeded,
			Reason:           "paged",
			Source:           "test",
		}))
		_, err := db.Exec(`
			UPDATE file_version_operations
			SET created_at = $1
			WHERE personal_file_id = $2 AND action = $3`,
			time.Date(2026, 1, index+1, 0, 0, 0, 0, time.UTC), fileID, action,
		)
		require.NoError(t, err)
	}
	history := NewVersionOperationHistoryService(zap.NewNop().Sugar(), queries)

	first, err := history.ListPersonalVersionOperations(ctx, ownerID, fileID, "", 2)
	require.NoError(t, err)
	require.Len(t, first.Operations, 2)
	assert.Equal(t, VersionActionCommentUpdate, first.Operations[0].Action)
	assert.Equal(t, VersionActionDelete, first.Operations[1].Action)
	require.NotEmpty(t, first.NextCursor)
	second, err := history.ListPersonalVersionOperations(ctx, ownerID, fileID, first.NextCursor, 2)
	require.NoError(t, err)
	require.Len(t, second.Operations, 1)
	assert.Equal(t, VersionActionRestore, second.Operations[0].Action)
	assert.Empty(t, second.NextCursor)

	_, err = history.ListPersonalVersionOperations(ctx, uuid.New(), fileID, "", 2)
	assert.ErrorIs(t, err, ErrVersionOperationNotFound)
	_, err = history.ListPersonalVersionOperations(ctx, ownerID, fileID, "not-a-cursor", 2)
	assert.ErrorIs(t, err, ErrInvalidVersionOperationCursor)

	viewerID := uuid.New()
	outsiderID := uuid.New()
	workspaceID := uuid.New()
	workspaceFileID := uuid.New()
	for _, id := range []uuid.UUID{viewerID, outsiderID} {
		_, err = db.Exec(`INSERT INTO users (id, user_email) VALUES ($1, $2)`, id, id.String()+"@example.test")
		require.NoError(t, err)
	}
	_, err = db.Exec(
		`INSERT INTO workspaces (id, slug, name, owner_id) VALUES ($1, $2, 'History', $3)`,
		workspaceID, "history-"+workspaceID.String(), ownerID,
	)
	require.NoError(t, err)
	_, err = db.Exec(
		`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'viewer')`,
		workspaceID, viewerID,
	)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO workspace_files
			(id, workspace_id, uploaded_by, file_name, file_type, size, md5_checksum, path)
		VALUES ($1, $2, $3, 'history.txt', 'text/plain', 10, 'history', '/')`,
		workspaceFileID, workspaceID, ownerID,
	)
	require.NoError(t, err)
	workspaceVersionID := uuid.New()
	_, err = db.Exec(`
		INSERT INTO file_versions
			(id, workspace_file_id, version_number, storage_key, size, is_current)
		VALUES ($1, $2, 1, $3, 10, true)`,
		workspaceVersionID, workspaceFileID, uuid.NewString(),
	)
	require.NoError(t, err)
	var visibleVersion int
	require.NoError(t, db.QueryRow(`
		SELECT COUNT(*)
		FROM file_versions fv
		JOIN workspace_files wf ON wf.id = fv.workspace_file_id
		JOIN workspace_members wm ON wm.workspace_id = wf.workspace_id AND wm.user_id = $2
		WHERE wf.id = $1`, workspaceFileID, viewerID).Scan(&visibleVersion))
	require.Equal(t, 1, visibleVersion)
	require.NoError(t, recorder.Record(ctx, queries, VersionOperationInput{
		DefaultActorKind: operation.ActorSession,
		DefaultActorID:   ownerID.String(),
		Action:           VersionActionDelete,
		Target: VersionOperationTarget{
			WorkspaceID: &workspaceID, WorkspaceFileID: &workspaceFileID,
		},
		Outcome: VersionOutcomeSucceeded,
		Reason:  "workspace_visible",
		Source:  "test",
	}))
	versionService := NewFileVersionServiceWithVersionOperations(
		zap.NewNop().Sugar(), queries, nil, testRetentionRepository{db: db}, recorder,
	)
	deniedCtx := logger.WithRequestID(ctx, "viewer-comment-denied")
	deniedCtx = logger.WithContext(deniedCtx, zap.NewExample().Sugar())
	deniedCtx = operation.WithActor(deniedCtx, operation.Actor{
		Kind: operation.ActorSession, ID: viewerID.String(), Display: "Viewer",
	})
	_, err = versionService.UpdateWorkspaceVersionComment(
		deniedCtx, workspaceID, workspaceFileID, workspaceVersionID, viewerID, "blocked", nil,
	)
	require.ErrorIs(t, err, ErrWsForbidden)
	workspacePage, err := history.ListWorkspaceVersionOperations(ctx, workspaceID, workspaceFileID, viewerID, "", 20)
	require.NoError(t, err)
	require.Len(t, workspacePage.Operations, 2)
	outcomes := []string{workspacePage.Operations[0].Outcome, workspacePage.Operations[1].Outcome}
	reasons := []string{workspacePage.Operations[0].Reason, workspacePage.Operations[1].Reason}
	assert.Contains(t, outcomes, VersionOutcomeDenied)
	assert.Contains(t, reasons, "forbidden")
	assert.Contains(t, reasons, "workspace_visible")
	_, err = history.ListWorkspaceVersionOperations(ctx, workspaceID, workspaceFileID, outsiderID, "", 20)
	assert.ErrorIs(t, err, ErrWsForbidden)
}

func TestVersionOperations_MigrationAddsHistoryQueryIndexes(t *testing.T) {
	db := openVersionTestDB(t)
	for _, index := range []string{
		"file_version_operations_personal_history_idx",
		"file_version_operations_workspace_history_idx",
		"file_version_operations_workspace_created_idx",
		"file_version_operations_cleanup_idx",
		"file_version_operations_target_upload_idx",
	} {
		var exists bool
		require.NoError(t, db.QueryRow(`
			SELECT EXISTS (
				SELECT 1 FROM pg_indexes
				WHERE schemaname = current_schema() AND indexname = $1
			)`, index).Scan(&exists))
		assert.True(t, exists, index)
	}
}

func TestVersionOperations_FailedWorkspaceUploadCascadesWithWorkspace(t *testing.T) {
	db := openVersionTestDB(t)
	ownerID := uuid.New()
	workspaceID := uuid.New()
	uploadID := uuid.New()
	_, err := db.Exec(`INSERT INTO users (id, user_email) VALUES ($1, $2)`, ownerID, "cascade@example.test")
	require.NoError(t, err)
	_, err = db.Exec(
		`INSERT INTO workspaces (id, slug, name, owner_id) VALUES ($1, $2, 'Cascade', $3)`,
		workspaceID, "cascade-"+workspaceID.String(), ownerID,
	)
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO file_uploads
			(id, owner_id, workspace_id, storage_backend, storage_mapping, file_name, expected_size, status)
		VALUES ($1, $2, $3, 's3', $4, 'cascade.txt', 1, 'failed')`,
		uploadID, ownerID, workspaceID, uuid.New(),
	)
	require.NoError(t, err)
	recorder := NewVersionOperationRecorder(sqlc.New(db))
	require.NoError(t, recorder.Record(t.Context(), sqlc.New(db), VersionOperationInput{
		DefaultActorKind: operation.ActorSession,
		DefaultActorID:   ownerID.String(),
		Action:           VersionActionUploadComplete,
		Target:           VersionOperationTarget{UploadID: &uploadID, WorkspaceID: &workspaceID},
		Outcome:          VersionOutcomeFailed,
		Reason:           "upload_failed",
	}))

	_, err = db.Exec(`DELETE FROM workspaces WHERE id = $1`, workspaceID)
	require.NoError(t, err)
	var operations int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM file_version_operations`).Scan(&operations))
	assert.Zero(t, operations)
}

func currentVersionID(t *testing.T, db *sql.DB, fileID int32) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, db.QueryRow(`
		SELECT id FROM file_versions
		WHERE personal_file_id = $1 AND is_current`, fileID).Scan(&id))
	return id
}

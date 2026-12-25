package repo_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

type workspaceShareTestDB struct {
	db         *sql.DB
	queries    *sqlc.Queries
	migrations *migrate.Migrate
}

func openWorkspaceShareTestDB(t *testing.T) *workspaceShareTestDB {
	t.Helper()
	databaseURL := os.Getenv("FLUXSEND_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("FLUXSEND_TEST_DATABASE_URL is required for PostgreSQL migration tests")
	}
	adminDB, err := sql.Open("postgres", databaseURL)
	require.NoError(t, err)
	require.NoError(t, adminDB.Ping())
	schema := "workspace_shares_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = adminDB.Exec("CREATE EXTENSION IF NOT EXISTS pgcrypto")
	require.NoError(t, err)
	_, err = adminDB.Exec("CREATE SCHEMA " + pq.QuoteIdentifier(schema))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = adminDB.Exec("DROP SCHEMA IF EXISTS " + pq.QuoteIdentifier(schema) + " CASCADE")
		_ = adminDB.Close()
	})

	migrationsDir, err := filepath.Abs("migrations")
	require.NoError(t, err)
	scopedURL := databaseURLWithSearchPath(t, databaseURL, schema)
	migrations, err := migrate.New("file://"+filepath.ToSlash(migrationsDir), scopedURL)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = migrations.Close() })
	require.NoError(t, migrations.Up())

	db, err := sql.Open("postgres", scopedURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return &workspaceShareTestDB{db: db, queries: sqlc.New(db), migrations: migrations}
}

func seedWorkspaceShareFixtures(t *testing.T, db *sql.DB) (workspaceID, fileID, actorID uuid.UUID) {
	t.Helper()
	_, err := db.Exec(`UPDATE plans SET max_shares_per_day = 1 WHERE id = '00000000-0000-0000-0000-000000000001'`)
	require.NoError(t, err)
	workspaceID, fileID = uuid.New(), uuid.New()
	actorID = uuid.New()
	_, err = db.Exec(`INSERT INTO users (id, user_email) VALUES ($1, $2)`, actorID, actorID.String()+"@workspace-share.test")
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO workspaces (id, slug, name, owner_id) VALUES ($1, $2, $3, $4)`,
		workspaceID, "ws-"+workspaceID.String(), "Workspace Share Test", actorID)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
		workspaceID, actorID)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO workspace_files (id, workspace_id, uploaded_by, file_name, file_type, size, md5_checksum, path)
		VALUES ($1, $2, $3, 'report.pdf', 'application/pdf', 42, 'checksum', '/reports')`,
		fileID, workspaceID, actorID)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO file_versions
		(workspace_file_id, version_number, storage_key, size, mime_type, checksum, created_by, is_current)
		VALUES ($1, 1, $2, 42, 'application/pdf', 'checksum', $3, true)`,
		fileID, workspaceID.String()+"/"+fileID.String(), actorID)
	require.NoError(t, err)
	return workspaceID, fileID, actorID
}

func TestWorkspaceSharesMigration_CapabilityConstraintsAndRoleChanges(t *testing.T) {
	fixture := openWorkspaceShareTestDB(t)
	ctx := context.Background()
	db := fixture.db
	workspaceID, fileID, ownerID := seedWorkspaceShareFixtures(t, db)
	adminID, editorID, viewerID := uuid.New(), uuid.New(), uuid.New()
	for id, role := range map[uuid.UUID]string{adminID: "admin", editorID: "editor", viewerID: "viewer"} {
		_, err := db.Exec(`INSERT INTO users (id, user_email) VALUES ($1, $2)`, id, id.String()+"@workspace-share.test")
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, workspaceID, id, role)
		require.NoError(t, err)
	}

	permission := func(userID uuid.UUID) (bool, error) {
		return fixture.queries.GetWorkspaceSharePermission(ctx, sqlc.GetWorkspaceSharePermissionParams{
			WorkspaceID: workspaceID,
			UserID:      userID,
		})
	}
	for id, expected := range map[uuid.UUID]bool{ownerID: true, adminID: true, editorID: true, viewerID: false} {
		actual, err := permission(id)
		require.NoError(t, err)
		assert.Equal(t, expected, actual)
	}
	_, err := permission(uuid.New())
	assert.ErrorIs(t, err, sql.ErrNoRows)

	setOverride := func(callerID, targetID uuid.UUID, value sql.NullBool) (int64, error) {
		return fixture.queries.UpdateWorkspaceMemberSharePermission(ctx, sqlc.UpdateWorkspaceMemberSharePermissionParams{
			WorkspaceID:             workspaceID,
			UserID:                  targetID,
			CallerID:                callerID,
			SharePermissionOverride: value,
		})
	}
	updated, err := setOverride(ownerID, viewerID, sql.NullBool{Bool: true, Valid: true})
	require.NoError(t, err)
	assert.Equal(t, int64(1), updated)
	assert.True(t, mustPermission(t, permission, viewerID))
	viewerShare, err := fixture.queries.InsertWorkspaceShare(ctx, sqlc.InsertWorkspaceShareParams{
		WorkspaceID: workspaceID, WorkspaceFileID: fileID,
		CreatedBy: uuid.NullUUID{UUID: ownerID, Valid: true}, SharingToken: "viewer-revoke-allowed",
		ExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	_, err = fixture.queries.RevokeWorkspaceShare(ctx, sqlc.RevokeWorkspaceShareParams{
		ActorID: uuid.NullUUID{UUID: viewerID, Valid: true}, ShareID: viewerShare.ID, WorkspaceID: workspaceID,
	})
	require.NoError(t, err, "an explicit viewer override grants both create and revoke capability")

	updated, err = setOverride(adminID, adminID, sql.NullBool{Bool: false, Valid: true})
	require.NoError(t, err)
	assert.Equal(t, int64(1), updated)
	assert.False(t, mustPermission(t, permission, adminID))

	updated, err = setOverride(viewerID, editorID, sql.NullBool{Bool: false, Valid: true})
	require.NoError(t, err)
	assert.Zero(t, updated)

	updated, err = setOverride(ownerID, ownerID, sql.NullBool{Bool: false, Valid: true})
	require.NoError(t, err)
	assert.Zero(t, updated)
	assert.True(t, mustPermission(t, permission, ownerID))

	_, err = db.Exec(`UPDATE workspace_members SET share_permission_override = false WHERE workspace_id = $1 AND user_id = $2`, workspaceID, ownerID)
	assert.Error(t, err, "owner override must be rejected by the database constraint")

	_, err = setOverride(ownerID, editorID, sql.NullBool{Bool: false, Valid: true})
	require.NoError(t, err)
	assert.False(t, mustPermission(t, permission, editorID))
	require.NoError(t, fixture.queries.UpdateWorkspaceMemberRole(ctx, sqlc.UpdateWorkspaceMemberRoleParams{
		WorkspaceID: workspaceID,
		UserID:      editorID,
		Role:        "admin",
	}))
	assert.False(t, mustPermission(t, permission, editorID), "an explicit override survives a non-owner role change")
	require.NoError(t, fixture.queries.UpdateWorkspaceMemberRole(ctx, sqlc.UpdateWorkspaceMemberRoleParams{
		WorkspaceID: workspaceID,
		UserID:      editorID,
		Role:        "editor",
	}))
	err = fixture.queries.ClearWorkspaceMemberSharePermissionForOwnerPromotion(ctx, sqlc.ClearWorkspaceMemberSharePermissionForOwnerPromotionParams{
		WorkspaceID: workspaceID,
		UserID:      editorID,
	})
	require.NoError(t, err)
	require.NoError(t, fixture.queries.UpdateWorkspaceMemberRole(ctx, sqlc.UpdateWorkspaceMemberRoleParams{
		WorkspaceID: workspaceID,
		UserID:      editorID,
		Role:        "owner",
	}))
	assert.True(t, mustPermission(t, permission, editorID))
	var override sql.NullBool
	require.NoError(t, db.QueryRow(`SELECT share_permission_override FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, workspaceID, editorID).Scan(&override))
	assert.False(t, override.Valid, "promotion to owner must clear a prior override")

	require.NoError(t, fixture.queries.UpdateWorkspaceMemberRole(ctx, sqlc.UpdateWorkspaceMemberRoleParams{
		WorkspaceID: workspaceID,
		UserID:      editorID,
		Role:        "viewer",
	}))
	assert.False(t, mustPermission(t, permission, editorID), "role changes use the current default when no override exists")
}

func mustPermission(t *testing.T, permission func(uuid.UUID) (bool, error), userID uuid.UUID) bool {
	t.Helper()
	canShare, err := permission(userID)
	require.NoError(t, err)
	return canShare
}

func TestWorkspaceSharesIntegration_SelectionRevocationAndVersionLoss(t *testing.T) {
	fixture := openWorkspaceShareTestDB(t)
	ctx := context.Background()
	db := fixture.db
	workspaceID, fileID, ownerID := seedWorkspaceShareFixtures(t, db)

	versions, err := fixture.queries.ListWorkspaceFileVersions(ctx, sqlc.ListWorkspaceFileVersionsParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		RowLimit:        10,
	})
	require.NoError(t, err)
	require.Len(t, versions, 1)
	_, err = db.Exec(`INSERT INTO file_versions
		(workspace_file_id, version_number, storage_key, size, created_by, is_current)
		VALUES ($1, 2, $2, 21, $3, false)`,
		fileID, workspaceID.String()+"/"+uuid.NewString(), ownerID)
	require.NoError(t, err)
	versions, err = fixture.queries.ListWorkspaceFileVersions(ctx, sqlc.ListWorkspaceFileVersionsParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		RowLimit:        10,
	})
	require.NoError(t, err)
	require.Len(t, versions, 2)
	pinnedVersionID := versions[0].ID
	currentVersionID := versions[1].ID

	insertShare := func(token string, pinned bool, versionID uuid.UUID, recipientID uuid.NullUUID) sqlc.WorkspaceShare {
		share, insertErr := fixture.queries.InsertWorkspaceShare(ctx, sqlc.InsertWorkspaceShareParams{
			WorkspaceID:     workspaceID,
			WorkspaceFileID: fileID,
			CreatedBy:       uuid.NullUUID{UUID: ownerID, Valid: true},
			RecipientUserID: recipientID,
			SharingToken:    token,
			ExpiresAt:       time.Now().Add(time.Hour),
			IsVersionPinned: pinned,
			PinnedVersionID: uuid.NullUUID{UUID: versionID, Valid: pinned},
		})
		require.NoError(t, insertErr)
		return share
	}

	currentShare := insertShare("workspace-current-token", false, uuid.Nil, uuid.NullUUID{})
	publicTarget, err := fixture.queries.GetPublicWorkspaceShareTarget(ctx, currentShare.SharingToken)
	require.NoError(t, err)
	assert.Equal(t, currentVersionID, publicTarget.VersionID)
	assert.False(t, publicTarget.IsVersionPinned)

	err = fixture.queries.ClearCurrentWorkspaceFileVersion(ctx, uuid.NullUUID{UUID: fileID, Valid: true})
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE file_versions SET is_current = true WHERE id = $1`, pinnedVersionID)
	require.NoError(t, err)
	publicTarget, err = fixture.queries.GetPublicWorkspaceShareTarget(ctx, currentShare.SharingToken)
	require.NoError(t, err)
	assert.Equal(t, pinnedVersionID, publicTarget.VersionID, "an unpinned share follows the file's new current version")

	pinnedShare := insertShare("workspace-pinned-token", true, pinnedVersionID, uuid.NullUUID{})
	publicTarget, err = fixture.queries.GetPublicWorkspaceShareTarget(ctx, pinnedShare.SharingToken)
	require.NoError(t, err)
	assert.Equal(t, pinnedVersionID, publicTarget.VersionID)

	err = fixture.queries.ClearCurrentWorkspaceFileVersion(ctx, uuid.NullUUID{UUID: fileID, Valid: true})
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE file_versions SET is_current = true WHERE id = $1`, currentVersionID)
	require.NoError(t, err)
	_, err = db.Exec(`DELETE FROM file_versions WHERE id = $1`, pinnedVersionID)
	require.NoError(t, err)
	publicTarget, err = fixture.queries.GetPublicWorkspaceShareTarget(ctx, pinnedShare.SharingToken)
	assert.ErrorIs(t, err, sql.ErrNoRows, "a deleted pinned version must fail closed")
	assert.Empty(t, publicTarget.StorageKey)
	var marker, nullablePin sql.NullBool
	require.NoError(t, db.QueryRow(`SELECT is_version_pinned, pinned_version_id IS NOT NULL FROM workspace_shares WHERE id = $1`, pinnedShare.ID).Scan(&marker, &nullablePin))
	assert.True(t, marker.Bool)
	assert.False(t, nullablePin.Bool)

	recipientID := uuid.New()
	_, err = db.Exec(`INSERT INTO users (id, user_email) VALUES ($1, $2)`, recipientID, recipientID.String()+"@workspace-share.test")
	require.NoError(t, err)
	targeted := insertShare("workspace-targeted-token", false, uuid.Nil, uuid.NullUUID{UUID: recipientID, Valid: true})
	_, err = fixture.queries.GetPublicWorkspaceShareTarget(ctx, targeted.SharingToken)
	assert.ErrorIs(t, err, sql.ErrNoRows)
	target, err := fixture.queries.GetTargetedWorkspaceShareTarget(ctx, sqlc.GetTargetedWorkspaceShareTargetParams{
		SharingToken:    targeted.SharingToken,
		RecipientUserID: uuid.NullUUID{UUID: recipientID, Valid: true},
	})
	require.NoError(t, err)
	assert.Equal(t, currentVersionID, target.VersionID)
	_, err = fixture.queries.GetTargetedWorkspaceShareTarget(ctx, sqlc.GetTargetedWorkspaceShareTargetParams{
		SharingToken:    targeted.SharingToken,
		RecipientUserID: uuid.NullUUID{UUID: uuid.New(), Valid: true},
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	require.NoError(t, fixture.queries.MarkWorkspaceShareReceived(ctx, sqlc.MarkWorkspaceShareReceivedParams{
		SharingToken:    targeted.SharingToken,
		RecipientUserID: uuid.NullUUID{UUID: recipientID, Valid: true},
	}))
	target, err = fixture.queries.GetTargetedWorkspaceShareTarget(ctx, sqlc.GetTargetedWorkspaceShareTargetParams{
		SharingToken:    targeted.SharingToken,
		RecipientUserID: uuid.NullUUID{UUID: recipientID, Valid: true},
	})
	require.NoError(t, err)
	assert.True(t, target.ReceivedSeenAt.Valid)

	_, err = fixture.queries.RevokeWorkspaceShare(ctx, sqlc.RevokeWorkspaceShareParams{
		ActorID:     uuid.NullUUID{UUID: ownerID, Valid: true},
		ShareID:     targeted.ID,
		WorkspaceID: workspaceID,
	})
	require.NoError(t, err)
	_, err = fixture.queries.GetTargetedWorkspaceShareTarget(ctx, sqlc.GetTargetedWorkspaceShareTargetParams{
		SharingToken:    targeted.SharingToken,
		RecipientUserID: uuid.NullUUID{UUID: recipientID, Valid: true},
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

func TestWorkspaceSharesIntegration_CrossWorkspaceAndVersionOwnershipDenied(t *testing.T) {
	fixture := openWorkspaceShareTestDB(t)
	ctx := context.Background()
	db := fixture.db
	workspaceOne, fileOne, ownerOne := seedWorkspaceShareFixtures(t, db)
	workspaceTwo, fileTwo, ownerTwo := seedWorkspaceShareFixtures(t, db)
	versionOne, err := fixture.queries.GetCurrentWorkspaceFileVersion(ctx, uuid.NullUUID{UUID: fileOne, Valid: true})
	require.NoError(t, err)
	share, err := fixture.queries.InsertWorkspaceShare(ctx, sqlc.InsertWorkspaceShareParams{
		WorkspaceID: workspaceOne, WorkspaceFileID: fileOne,
		CreatedBy: uuid.NullUUID{UUID: ownerOne, Valid: true}, SharingToken: "cross-workspace-token",
		ExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)

	_, err = fixture.queries.GetWorkspaceShareFile(ctx, sqlc.GetWorkspaceShareFileParams{ID: fileTwo, WorkspaceID: workspaceOne})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = fixture.queries.GetWorkspaceShareVersion(ctx, sqlc.GetWorkspaceShareVersionParams{
		ID: versionOne.ID, WorkspaceFileID: uuid.NullUUID{UUID: fileTwo, Valid: true},
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = fixture.queries.RevokeWorkspaceShare(ctx, sqlc.RevokeWorkspaceShareParams{
		ActorID: uuid.NullUUID{UUID: ownerTwo, Valid: true}, ShareID: share.ID, WorkspaceID: workspaceOne,
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = fixture.queries.RevokeWorkspaceShare(ctx, sqlc.RevokeWorkspaceShareParams{
		ActorID: uuid.NullUUID{UUID: ownerOne, Valid: true}, ShareID: share.ID, WorkspaceID: workspaceTwo,
	})
	assert.ErrorIs(t, err, sql.ErrNoRows)
	mismatched, err := fixture.queries.InsertWorkspaceShare(ctx, sqlc.InsertWorkspaceShareParams{
		WorkspaceID: workspaceTwo, WorkspaceFileID: fileOne,
		CreatedBy:    uuid.NullUUID{UUID: ownerTwo, Valid: true},
		SharingToken: "wrong-workspace-file", ExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	_, err = fixture.queries.GetPublicWorkspaceShareTarget(ctx, mismatched.SharingToken)
	assert.ErrorIs(t, err, sql.ErrNoRows, "resolution joins must enforce workspace/file ownership even if a row is malformed")
}

func TestWorkspaceSharesIntegration_OwnerLockedQuotaConcurrency(t *testing.T) {
	fixture := openWorkspaceShareTestDB(t)
	ctx := context.Background()
	db := fixture.db
	_, err := db.Exec(`UPDATE plans SET max_shares_per_day = 1 WHERE id = '00000000-0000-0000-0000-000000000001'`)
	require.NoError(t, err)
	ownerID := uuid.New()
	_, err = db.Exec(`INSERT INTO users (id, user_email) VALUES ($1, $2)`, ownerID, ownerID.String()+"@workspace-share.test")
	require.NoError(t, err)

	type target struct {
		workspaceID uuid.UUID
		fileID      uuid.UUID
	}
	targets := make([]target, 2)
	for i := range targets {
		targets[i].workspaceID = uuid.New()
		targets[i].fileID = uuid.New()
		_, err = db.Exec(`INSERT INTO workspaces (id, slug, name, owner_id) VALUES ($1, $2, $3, $4)`,
			targets[i].workspaceID, "quota-"+targets[i].workspaceID.String(), "Quota "+targets[i].workspaceID.String(), ownerID)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
			targets[i].workspaceID, ownerID)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO workspace_files (id, workspace_id, uploaded_by, file_name, path)
			VALUES ($1, $2, $3, 'quota.txt', '/')`, targets[i].fileID, targets[i].workspaceID, ownerID)
		require.NoError(t, err)
	}

	// Personal rows and workspace rows older than the one-day window do not consume
	// the workspace quota. The quota query counts only recent workspace_shares.
	_, err = db.Exec(`INSERT INTO shares (shared_by, sharing_token, expires_at)
		SELECT user_email, 'personal-share', NOW() + INTERVAL '1 hour' FROM users WHERE id = $1`, ownerID)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO workspace_shares (workspace_id, workspace_file_id, sharing_token, expires_at, created_at)
		VALUES ($1, $2, 'old-workspace-share', NOW() + INTERVAL '1 hour', NOW() - INTERVAL '25 hours')`,
		targets[0].workspaceID, targets[0].fileID)
	require.NoError(t, err)

	var sentinel = errors.New("quota exceeded")
	start := make(chan struct{})
	results := make(chan error, len(targets))
	var wg sync.WaitGroup
	for _, job := range targets {
		job := job
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tx, txErr := db.BeginTx(ctx, nil)
			if txErr != nil {
				results <- txErr
				return
			}
			defer func() { _ = tx.Rollback() }()
			txq := fixture.queries.WithTx(tx)
			lockedOwner, txErr := txq.LockWorkspaceForShareMutation(ctx, job.workspaceID)
			if txErr != nil {
				results <- txErr
				return
			}
			if _, txErr = txq.LockWorkspaceOwner(ctx, lockedOwner); txErr != nil {
				results <- txErr
				return
			}
			exceeded, txErr := txq.CheckWorkspaceShareQuotaIncoming(ctx, sqlc.CheckWorkspaceShareQuotaIncomingParams{
				OwnerID: lockedOwner, Requested: 1,
			})
			if txErr != nil {
				results <- txErr
				return
			}
			if exceeded {
				results <- sentinel
				return
			}
			_, txErr = txq.InsertWorkspaceShare(ctx, sqlc.InsertWorkspaceShareParams{
				WorkspaceID: job.workspaceID, WorkspaceFileID: job.fileID,
				CreatedBy:    uuid.NullUUID{UUID: ownerID, Valid: true},
				SharingToken: "quota-concurrent-" + uuid.NewString(),
				ExpiresAt:    time.Now().Add(time.Hour),
			})
			if txErr == nil {
				txErr = tx.Commit()
			}
			results <- txErr
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	successes, quotaRejections := 0, 0
	for result := range results {
		switch {
		case result == nil:
			successes++
		case errors.Is(result, sentinel):
			quotaRejections++
		default:
			require.NoError(t, result)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, quotaRejections)
	var recent int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM workspace_shares WHERE created_at >= NOW() - INTERVAL '1 day'`).Scan(&recent))
	assert.Equal(t, 1, recent)
}

func TestWorkspaceSharesMigration_ScopesAuditAndDown(t *testing.T) {
	fixture := openWorkspaceShareTestDB(t)
	workspaceID, fileID, ownerID := seedWorkspaceShareFixtures(t, fixture.db)
	var apiKeyID uuid.UUID
	err := fixture.db.QueryRow(`INSERT INTO api_keys (created_by_user_id, key_hash, name) VALUES ($1, 'hash', 'workspace-share-key') RETURNING id`, ownerID).Scan(&apiKeyID)
	require.NoError(t, err)
	for _, permission := range []string{"workspaces:shares:read", "workspaces:shares:write", "workspaces:shares:delete"} {
		_, err = fixture.db.Exec(`INSERT INTO api_key_scopes (api_key_id, scope) VALUES ($1, $2)`, apiKeyID, permission)
		require.NoError(t, err)
	}
	_, err = fixture.db.Exec(`INSERT INTO api_key_scopes (api_key_id, scope) VALUES ($1, 'workspaces:shares:unknown')`, apiKeyID)
	assert.Error(t, err)

	for _, action := range []string{"share_create", "share_revoke"} {
		_, err = fixture.db.Exec(`INSERT INTO file_version_operations
			(workspace_file_id, workspace_id, actor_kind, actor_id, action, outcome, correlation_id, attempt_key)
			VALUES ($1, $2, 'session', $3, $4, 'succeeded', $5, $6)`,
			fileID, workspaceID, ownerID.String(), action, "request-"+action, "attempt-"+action)
		require.NoError(t, err)
	}

	require.NoError(t, fixture.migrations.Steps(-1))
	var table sql.NullString
	require.NoError(t, fixture.db.QueryRow(`SELECT to_regclass('workspace_shares')::TEXT`).Scan(&table))
	assert.False(t, table.Valid)
	var columnExists bool
	require.NoError(t, fixture.db.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'workspace_members' AND column_name = 'share_permission_override'
	)`).Scan(&columnExists))
	assert.False(t, columnExists)
}

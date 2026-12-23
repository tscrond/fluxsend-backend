package service

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func newWsSvc(q *mocks.MockQuerier, repo *mocks.MockRepository, stor *mocks.MockObjectStorage) WorkspaceService {
	return NewWorkspaceService(zap.NewNop().Sugar(), q, repo, stor)
}

// --- GetUserWorkspaces ---------------------------------------------------

func TestWorkspaceService_GetUserWorkspaces_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	userID := uuid.New()
	wsID := uuid.New()

	q.EXPECT().GetUserWorkspaces(gomock.Any(), userID).Return([]sqlc.GetUserWorkspacesRow{{
		ID:        wsID,
		Slug:      "my-ws",
		Name:      "My Workspace",
		OwnerID:   userID,
		CreatedAt: time.Now(),
		Role:      "owner",
	}}, nil)

	result, err := svc.GetUserWorkspaces(context.Background(), userID)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, wsID, result[0].WorkspaceID)
	assert.Equal(t, "owner", result[0].Role)
}

func TestWorkspaceService_GetUserWorkspaces_DBError(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	dbErr := errors.New("db unavailable")
	q.EXPECT().GetUserWorkspaces(gomock.Any(), gomock.Any()).Return(nil, dbErr)

	_, err := svc.GetUserWorkspaces(context.Background(), uuid.New())
	assert.ErrorIs(t, err, dbErr)
}

func TestWorkspaceService_CreateWorkspace_RejectsQuota(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	userID := uuid.New()
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceService(
		zap.NewNop().Sugar(),
		repository.Queries(),
		repository,
		mocks.NewMockObjectStorage(gomock.NewController(t)),
	)

	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(userID))
	mock.ExpectQuery("CheckWorkspacesPerUserQuota").
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"workspaces_exceeded"}).AddRow(true))
	mock.ExpectRollback()

	err = svc.CreateWorkspace(context.Background(), userID, "My Workspace", "my-workspace")
	require.ErrorIs(t, err, ErrWorkspaceCountQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

// --- DeleteWorkspace -----------------------------------------------------

func TestWorkspaceService_DeleteWorkspace_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newWsSvc(q, repo, stor)

	wsID := uuid.New()
	stor.EXPECT().DeletePrefix(gomock.Any(), wsID.String()+"/").Return(nil)
	q.EXPECT().DeleteWorkspace(gomock.Any(), wsID).
		Return(sqlc.Workspace{ID: wsID, Slug: "ws-slug"}, nil)

	err := svc.DeleteWorkspace(context.Background(), wsID)
	assert.NoError(t, err)
}

func TestWorkspaceService_DeleteWorkspace_DBError(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newWsSvc(q, repo, stor)

	wsID := uuid.New()
	dbErr := errors.New("workspace not found")
	stor.EXPECT().DeletePrefix(gomock.Any(), wsID.String()+"/").Return(nil)
	q.EXPECT().DeleteWorkspace(gomock.Any(), wsID).Return(sqlc.Workspace{}, dbErr)

	err := svc.DeleteWorkspace(context.Background(), wsID)
	assert.ErrorIs(t, err, dbErr)
}

func TestWorkspaceService_DeleteWorkspace_StorageErrorKeepsWorkspace(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	svc := newWsSvc(q, repo, stor)

	wsID := uuid.New()
	storageErr := errors.New("storage unavailable")
	stor.EXPECT().DeletePrefix(gomock.Any(), wsID.String()+"/").Return(storageErr)
	// No DeleteWorkspace expectation: gomock fails if the row is deleted after failed cleanup.

	err := svc.DeleteWorkspace(context.Background(), wsID)
	assert.ErrorIs(t, err, storageErr)
}

// --- RenameWorkspace -----------------------------------------------------

func TestWorkspaceService_RenameWorkspace_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	wsID := uuid.New()
	updated := sqlc.Workspace{
		ID:        wsID,
		Name:      "New Name",
		Slug:      "new-slug",
		CreatedAt: time.Now(),
	}
	q.EXPECT().RenameWorkspaceWithSlug(gomock.Any(), sqlc.RenameWorkspaceWithSlugParams{
		ID:   wsID,
		Name: "New Name",
		Slug: "new-slug",
	}).Return(updated, nil)

	result, err := svc.RenameWorkspace(context.Background(), wsID, "New Name", "new-slug")
	require.NoError(t, err)
	assert.Equal(t, "New Name", result.Name)
	assert.Equal(t, "new-slug", result.Slug)
}

func TestWorkspaceService_RenameWorkspace_NameTooLong(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	// 65 chars > 64 limit
	longName := string(make([]byte, 65))

	_, err := svc.RenameWorkspace(context.Background(), uuid.New(), longName, "")
	assert.Error(t, err)
}

func TestWorkspaceService_RenameWorkspace_SlugTooLong(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	longSlug := string(make([]byte, 65))

	_, err := svc.RenameWorkspace(context.Background(), uuid.New(), "Valid Name", longSlug)
	assert.Error(t, err)
}

func TestWorkspaceService_RenameWorkspace_EmptyName(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	_, err := svc.RenameWorkspace(context.Background(), uuid.New(), "", "slug")
	assert.Error(t, err)
}

// --- GetWorkspaceMembers -------------------------------------------------

func TestWorkspaceService_GetWorkspaceMembers_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	wsID := uuid.New()
	memberID := uuid.New()

	q.EXPECT().GetWorkspaceMembers(gomock.Any(), wsID).Return([]sqlc.GetWorkspaceMembersRow{{
		ID:        memberID,
		UserEmail: "alice@example.com",
		Role:      "editor",
		JoinedAt:  time.Now(),
	}}, nil)

	members, err := svc.GetWorkspaceMembers(context.Background(), wsID)
	require.NoError(t, err)
	require.Len(t, members, 1)
	assert.Equal(t, "alice@example.com", members[0].Email)
	assert.Equal(t, "editor", members[0].Role)
}

// --- GetWorkspaceInvites -------------------------------------------------

func TestWorkspaceService_GetWorkspaceInvites_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	wsID := uuid.New()
	invID := uuid.New()
	expiresAt := time.Now().Add(time.Hour)

	q.EXPECT().GetWorkspaceInvites(gomock.Any(), wsID).Return([]sqlc.WorkspaceInvite{{
		ID:          invID,
		WorkspaceID: wsID,
		Email:       "newuser@example.com",
		Role:        "viewer",
		ExpiresAt:   expiresAt,
	}}, nil)

	invites, err := svc.GetWorkspaceInvites(context.Background(), wsID)
	require.NoError(t, err)
	require.Len(t, invites, 1)
	assert.Equal(t, "newuser@example.com", invites[0].Email)
}

// --- CreateWorkspaceInvite -----------------------------------------------

func TestWorkspaceService_CreateWorkspaceInvite_NewUser(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	wsID := uuid.New()
	invID := uuid.New()
	const email = "newuser@example.com"
	const tok = "invite-tok-123"
	expiresAt := time.Now().Add(24 * time.Hour)

	// User doesn't exist yet → sql.ErrNoRows
	q.EXPECT().GetUserByEmail(gomock.Any(), email).Return(sqlc.User{}, sql.ErrNoRows)

	q.EXPECT().CreateWorkspaceInvite(gomock.Any(), sqlc.CreateWorkspaceInviteParams{
		WorkspaceID: wsID, Email: email, Token: tok, Role: "viewer",
	}).Return(sqlc.WorkspaceInvite{
		ID: invID, WorkspaceID: wsID, Email: email, Role: "viewer", ExpiresAt: expiresAt,
	}, nil)

	result, err := svc.CreateWorkspaceInvite(context.Background(), wsID, email, tok, "viewer")
	require.NoError(t, err)
	assert.Equal(t, email, result.Email)
	assert.Equal(t, "viewer", result.Role)
}

func TestWorkspaceService_CreateWorkspaceInvite_AlreadyMember(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	wsID := uuid.New()
	memberID := uuid.New()
	const email = "existing@example.com"

	q.EXPECT().GetUserByEmail(gomock.Any(), email).Return(sqlc.User{ID: memberID}, nil)
	q.EXPECT().GetWorkspaceMember(gomock.Any(), sqlc.GetWorkspaceMemberParams{
		WorkspaceID: wsID, UserID: memberID,
	}).Return(sqlc.WorkspaceMember{}, nil) // already member

	_, err := svc.CreateWorkspaceInvite(context.Background(), wsID, email, "tok", "viewer")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already_a_member")
}

// --- RemoveWorkspaceMember -----------------------------------------------

func TestWorkspaceService_RemoveWorkspaceMember_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	wsID := uuid.New()
	userID := uuid.New()

	q.EXPECT().DeleteWorkspaceMember(gomock.Any(), sqlc.DeleteWorkspaceMemberParams{
		WorkspaceID: wsID, UserID: userID,
	}).Return(nil)

	err := svc.RemoveWorkspaceMember(context.Background(), wsID, userID)
	assert.NoError(t, err)
}

// --- AcceptWorkspaceInvite -----------------------------------------------

func TestWorkspaceService_AcceptWorkspaceInvite_HappyPath(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceService(
		zap.NewNop().Sugar(),
		repository.Queries(),
		repository,
		mocks.NewMockObjectStorage(gomock.NewController(t)),
	)

	wsID := uuid.New()
	invID := uuid.New()
	userID := uuid.New()
	joinedAt := time.Now()
	const tok = "invite-tok"
	const email = "user@example.com"

	mock.ExpectQuery("GetWorkspaceInviteByToken").
		WithArgs(tok).
		WillReturnRows(sqlmock.NewRows([]string{"id", "workspace_id", "email", "token", "role", "expires_at"}).
			AddRow(invID, wsID, email, tok, "editor", time.Now().Add(time.Hour)))
	mock.ExpectQuery("GetWorkspaceMember").
		WithArgs(wsID, userID).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(wsID))
	mock.ExpectQuery("CheckWorkspaceResourceQuota").
		WithArgs(wsID, int64(0), int64(0), int64(0), int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "folders_exceeded", "users_exceeded", "api_keys_exceeded", "total_bytes", "current_bytes", "history_bytes", "max_total_storage_bytes_workspace"}).
			AddRow(false, false, false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectQuery("CreateWorkspaceMember").
		WithArgs(wsID, userID, "editor").
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id", "user_id", "role", "joined_at"}).
			AddRow(wsID, userID, "editor", joinedAt))
	mock.ExpectExec("DeleteWorkspaceInviteByToken").
		WithArgs(tok).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = svc.AcceptWorkspaceInvite(context.Background(), tok, userID, email)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceService_AcceptWorkspaceInvite_RejectsMemberQuota(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceService(
		zap.NewNop().Sugar(),
		repository.Queries(),
		repository,
		mocks.NewMockObjectStorage(gomock.NewController(t)),
	)

	wsID := uuid.New()
	invID := uuid.New()
	userID := uuid.New()
	const tok = "invite-tok"
	const email = "user@example.com"

	mock.ExpectQuery("GetWorkspaceInviteByToken").
		WithArgs(tok).
		WillReturnRows(sqlmock.NewRows([]string{"id", "workspace_id", "email", "token", "role", "expires_at"}).
			AddRow(invID, wsID, email, tok, "editor", time.Now().Add(time.Hour)))
	mock.ExpectQuery("GetWorkspaceMember").
		WithArgs(wsID, userID).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(wsID))
	mock.ExpectQuery("CheckWorkspaceResourceQuota").
		WithArgs(wsID, int64(0), int64(0), int64(0), int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "folders_exceeded", "users_exceeded", "api_keys_exceeded", "total_bytes", "current_bytes", "history_bytes", "max_total_storage_bytes_workspace"}).
			AddRow(false, false, false, true, false, int64(0), int64(0), int64(0), int64(1000)))
	mock.ExpectRollback()

	err = svc.AcceptWorkspaceInvite(context.Background(), tok, userID, email)
	require.ErrorIs(t, err, ErrWorkspaceMemberQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceService_AcceptWorkspaceInvite_Expired(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	tok := "expired-tok"
	q.EXPECT().GetWorkspaceInviteByToken(gomock.Any(), tok).Return(sqlc.WorkspaceInvite{
		Email:     "user@example.com",
		ExpiresAt: time.Now().Add(-time.Hour),
	}, nil)

	err := svc.AcceptWorkspaceInvite(context.Background(), tok, uuid.New(), "user@example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invite_expired")
}

func TestWorkspaceService_AcceptWorkspaceInvite_WrongEmail(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	tok := "some-tok"
	q.EXPECT().GetWorkspaceInviteByToken(gomock.Any(), tok).Return(sqlc.WorkspaceInvite{
		Email:     "other@example.com",
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil)

	err := svc.AcceptWorkspaceInvite(context.Background(), tok, uuid.New(), "wrong@example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invite_not_for_you")
}

func TestWorkspaceService_AcceptWorkspaceInvite_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	tok := "ghost-tok"
	q.EXPECT().GetWorkspaceInviteByToken(gomock.Any(), tok).Return(sqlc.WorkspaceInvite{}, sql.ErrNoRows)

	err := svc.AcceptWorkspaceInvite(context.Background(), tok, uuid.New(), "user@example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invite_not_found")
}

// --- RejectWorkspaceInvite -----------------------------------------------

func TestWorkspaceService_RejectWorkspaceInvite_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	tok := "rej-tok"
	const email = "user@example.com"

	q.EXPECT().GetWorkspaceInviteByToken(gomock.Any(), tok).Return(sqlc.WorkspaceInvite{
		Email:     email,
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil)
	q.EXPECT().DeleteWorkspaceInviteByToken(gomock.Any(), tok).Return(nil)

	err := svc.RejectWorkspaceInvite(context.Background(), tok, email)
	assert.NoError(t, err)
}

func TestWorkspaceService_RejectWorkspaceInvite_WrongEmail(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	tok := "rej-tok"
	q.EXPECT().GetWorkspaceInviteByToken(gomock.Any(), tok).Return(sqlc.WorkspaceInvite{
		Email:     "owner@example.com",
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil)

	err := svc.RejectWorkspaceInvite(context.Background(), tok, "attacker@example.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invite_not_for_you")
}

// --- GetUserInvites -------------------------------------------------------

func TestWorkspaceService_GetUserInvites_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	wsID := uuid.New()
	invID := uuid.New()
	const email = "user@example.com"

	q.EXPECT().GetUserInvitesByEmail(gomock.Any(), email).Return([]sqlc.GetUserInvitesByEmailRow{{
		ID:            invID,
		WorkspaceID:   wsID,
		Email:         email,
		Token:         "tok-xyz",
		Role:          "editor",
		ExpiresAt:     time.Now().Add(time.Hour),
		WorkspaceName: "Cool Workspace",
		WorkspaceSlug: "cool-ws",
	}}, nil)

	result, err := svc.GetUserInvites(context.Background(), email)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "Cool Workspace", result[0].WorkspaceName)
}

// --- GetUserWorkspaceRole ------------------------------------------------

func TestWorkspaceService_GetUserWorkspaceRole_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	wsID := uuid.New()
	userID := uuid.New()

	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: wsID, UserID: userID,
	}).Return("admin", nil)

	role, err := svc.GetUserWorkspaceRole(context.Background(), userID, wsID)
	require.NoError(t, err)
	assert.Equal(t, "admin", role)
}

// --- UpdateMemberRole ----------------------------------------------------

func TestWorkspaceService_UpdateMemberRole_HappyPath(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
	})

	wsID := uuid.New()
	userID := uuid.New()
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceService(
		zap.NewNop().Sugar(),
		repository.Queries(),
		repository,
		mocks.NewMockObjectStorage(gomock.NewController(t)),
	)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM workspaces\nWHERE id = $1\nFOR UPDATE\n")).
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(wsID))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT role FROM workspace_members\nWHERE workspace_id = $1 AND user_id = $2\n")).
		WithArgs(wsID, userID).
		WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("admin"))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE workspace_members\nSET role = $1\nWHERE workspace_id = $2 AND user_id = $3")).
		WithArgs("viewer", wsID, userID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = svc.UpdateMemberRole(context.Background(), wsID, userID, "viewer")
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceService_UpdateMemberRole_RejectsLastOwner(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
	})

	wsID := uuid.New()
	userID := uuid.New()
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceService(
		zap.NewNop().Sugar(),
		repository.Queries(),
		repository,
		mocks.NewMockObjectStorage(gomock.NewController(t)),
	)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM workspaces\nWHERE id = $1\nFOR UPDATE\n")).
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(wsID))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT role FROM workspace_members\nWHERE workspace_id = $1 AND user_id = $2\n")).
		WithArgs(wsID, userID).
		WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("owner"))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM workspace_members\nWHERE workspace_id = $1 AND role = 'owner'\n")).
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectRollback()

	err = svc.UpdateMemberRole(context.Background(), wsID, userID, "admin")
	assert.ErrorIs(t, err, ErrLastWorkspaceOwner)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceService_UpdateMemberRole_AllowsOwnerWithAnotherOwner(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Close()
	})

	wsID := uuid.New()
	userID := uuid.New()
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceService(
		zap.NewNop().Sugar(),
		repository.Queries(),
		repository,
		mocks.NewMockObjectStorage(gomock.NewController(t)),
	)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM workspaces\nWHERE id = $1\nFOR UPDATE\n")).
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(wsID))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT role FROM workspace_members\nWHERE workspace_id = $1 AND user_id = $2\n")).
		WithArgs(wsID, userID).
		WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("owner"))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM workspace_members\nWHERE workspace_id = $1 AND role = 'owner'\n")).
		WithArgs(wsID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(2)))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE workspace_members\nSET role = $1\nWHERE workspace_id = $2 AND user_id = $3")).
		WithArgs("admin", wsID, userID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = svc.UpdateMemberRole(context.Background(), wsID, userID, "admin")
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// --- DeleteWorkspaceInvite -----------------------------------------------

func TestWorkspaceService_DeleteWorkspaceInvite_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	repo := mocks.NewMockRepository(ctrl)
	svc := newWsSvc(q, repo, mocks.NewMockObjectStorage(ctrl))

	invID := uuid.New()
	q.EXPECT().DeleteWorkspaceInvite(gomock.Any(), invID).Return(nil)

	err := svc.DeleteWorkspaceInvite(context.Background(), invID)
	assert.NoError(t, err)
}

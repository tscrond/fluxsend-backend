package service

import (
	"context"
	"database/sql"
	"errors"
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

func TestWorkspaceService_GetWorkspaceMembers_ShareCapability(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	svc := newWsSvc(q, mocks.NewMockRepository(ctrl), mocks.NewMockObjectStorage(ctrl))
	workspaceID := uuid.New()
	now := time.Now()
	falseValue := sql.NullBool{Bool: false, Valid: true}
	trueValue := sql.NullBool{Bool: true, Valid: true}

	q.EXPECT().GetWorkspaceMembers(gomock.Any(), workspaceID).Return([]sqlc.GetWorkspaceMembersRow{
		{ID: uuid.New(), Role: "owner", SharePermissionOverride: falseValue, UserEmail: "owner@test", JoinedAt: now},
		{ID: uuid.New(), Role: "admin", UserEmail: "admin@test", JoinedAt: now},
		{ID: uuid.New(), Role: "editor", SharePermissionOverride: falseValue, UserEmail: "editor@test", JoinedAt: now},
		{ID: uuid.New(), Role: "viewer", SharePermissionOverride: trueValue, UserEmail: "viewer@test", JoinedAt: now},
		{ID: uuid.New(), Role: "viewer", UserEmail: "default-viewer@test", JoinedAt: now},
	}, nil)

	members, err := svc.GetWorkspaceMembers(context.Background(), workspaceID)
	require.NoError(t, err)
	require.Len(t, members, 5)
	assert.True(t, members[0].CanShare, "owner capability must remain true even if an invalid override is stored")
	assert.Nil(t, members[0].SharePermissionOverride)
	assert.True(t, members[1].CanShare)
	assert.False(t, members[2].CanShare)
	require.NotNil(t, members[2].SharePermissionOverride)
	assert.False(t, *members[2].SharePermissionOverride)
	assert.True(t, members[3].CanShare)
	require.NotNil(t, members[3].SharePermissionOverride)
	assert.True(t, *members[3].SharePermissionOverride)
	assert.False(t, members[4].CanShare)
	assert.Nil(t, members[4].SharePermissionOverride)
}

func TestWorkspaceService_UpdateMemberSharePermission_OverrideAndClear(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	svc := newWsSvc(q, mocks.NewMockRepository(ctrl), mocks.NewMockObjectStorage(ctrl))
	callerID, workspaceID, targetID := uuid.New(), uuid.New(), uuid.New()

	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: callerID}).Return("admin", nil)
	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: targetID}).Return("viewer", nil)
	q.EXPECT().UpdateWorkspaceMemberSharePermission(gomock.Any(), sqlc.UpdateWorkspaceMemberSharePermissionParams{
		WorkspaceID:             workspaceID,
		UserID:                  targetID,
		CallerID:                callerID,
		SharePermissionOverride: sql.NullBool{Bool: true, Valid: true},
	}).Return(int64(1), nil)
	value := true
	require.NoError(t, svc.UpdateMemberSharePermission(context.Background(), callerID, workspaceID, targetID, &value))

	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: callerID}).Return("owner", nil)
	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: targetID}).Return("editor", nil)
	q.EXPECT().UpdateWorkspaceMemberSharePermission(gomock.Any(), sqlc.UpdateWorkspaceMemberSharePermissionParams{
		WorkspaceID: workspaceID,
		UserID:      targetID,
		CallerID:    callerID,
	}).Return(int64(1), nil)
	require.NoError(t, svc.UpdateMemberSharePermission(context.Background(), callerID, workspaceID, targetID, nil))
}

func TestWorkspaceService_UpdateMemberSharePermission_ProtectsOwnerAndCaller(t *testing.T) {
	t.Run("owner immutable", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		svc := newWsSvc(q, mocks.NewMockRepository(ctrl), mocks.NewMockObjectStorage(ctrl))
		callerID, workspaceID, targetID := uuid.New(), uuid.New(), uuid.New()
		q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: callerID}).Return("admin", nil)
		q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: targetID}).Return("owner", nil)
		value := false
		assert.ErrorIs(t, svc.UpdateMemberSharePermission(context.Background(), callerID, workspaceID, targetID, &value), ErrWorkspaceOwnerImmutable)
	})

	t.Run("viewer cannot change another member", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		svc := newWsSvc(q, mocks.NewMockRepository(ctrl), mocks.NewMockObjectStorage(ctrl))
		callerID, workspaceID, targetID := uuid.New(), uuid.New(), uuid.New()
		q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: callerID}).Return("viewer", nil)
		value := true
		assert.ErrorIs(t, svc.UpdateMemberSharePermission(context.Background(), callerID, workspaceID, targetID, &value), ErrWsForbidden)
	})

	t.Run("unknown membership denied", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		q := mocks.NewMockQuerier(ctrl)
		svc := newWsSvc(q, mocks.NewMockRepository(ctrl), mocks.NewMockObjectStorage(ctrl))
		callerID, workspaceID, targetID := uuid.New(), uuid.New(), uuid.New()
		q.EXPECT().GetUserWorkspaceRole(gomock.Any(), gomock.Any()).Return("", sql.ErrNoRows)
		value := true
		assert.ErrorIs(t, svc.UpdateMemberSharePermission(context.Background(), callerID, workspaceID, targetID, &value), ErrWsForbidden)
	})
}

func TestWorkspaceService_UpdateMemberRole_PromotionClearsOverride(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	workspaceID, targetID := uuid.New(), uuid.New()
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceService(zap.NewNop().Sugar(), repository.Queries(), repository, mocks.NewMockObjectStorage(gomock.NewController(t)))

	mock.ExpectBegin()
	mock.ExpectQuery("LockWorkspace").WithArgs(workspaceID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	mock.ExpectQuery("GetUserWorkspaceRole").WithArgs(workspaceID, targetID).WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("viewer"))
	mock.ExpectExec("ClearWorkspaceMemberSharePermissionForOwnerPromotion").WithArgs(workspaceID, targetID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE workspace_members SET role").WithArgs("owner", workspaceID, targetID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, svc.UpdateMemberRole(context.Background(), workspaceID, targetID, "owner"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWorkspaceService_UpdateMemberSharePermission_DatabaseErrorsPropagate(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	svc := newWsSvc(q, mocks.NewMockRepository(ctrl), mocks.NewMockObjectStorage(ctrl))
	callerID, workspaceID, targetID := uuid.New(), uuid.New(), uuid.New()
	dbErr := errors.New("database unavailable")
	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: callerID}).Return("owner", nil)
	q.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: targetID}).Return("editor", nil)
	q.EXPECT().UpdateWorkspaceMemberSharePermission(gomock.Any(), gomock.Any()).Return(int64(0), dbErr)
	value := false
	assert.ErrorIs(t, svc.UpdateMemberSharePermission(context.Background(), callerID, workspaceID, targetID, &value), dbErr)
}

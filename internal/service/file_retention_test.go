package service

import (
	"database/sql"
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

func TestFileRetentionResultPrecedence(t *testing.T) {
	fileID := uuid.New()
	plan := sql.NullInt64{Int64: 604800, Valid: true}
	workspace := sql.NullInt64{Int64: 86400, Valid: true}
	file := sql.NullInt64{Int64: 31536000, Valid: true}
	updatedAt := sql.NullTime{Time: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC), Valid: true}

	workspaceResult := workspaceFileRetentionResult(uuid.New(), fileID, sqlc.GetWorkspaceFileRetentionPolicyRow{
		PlanVersionRetentionSeconds: plan, WorkspaceVersionRetentionSeconds: workspace,
		RetentionUpdatedAt: updatedAt,
	})
	assert.Equal(t, int64(86400), workspaceResult.VersionRetentionSeconds)
	assert.Equal(t, RetentionSourceWorkspace, workspaceResult.VersionRetentionSecondsSource)
	assert.Nil(t, workspaceResult.VersionRetentionSecondsOverride)
	require.NotNil(t, workspaceResult.UpdatedAt)

	fileResult := workspaceFileRetentionResult(uuid.New(), fileID, sqlc.GetWorkspaceFileRetentionPolicyRow{
		PlanVersionRetentionSeconds: plan, WorkspaceVersionRetentionSeconds: workspace,
		VersionRetentionSeconds: file, RetentionUpdatedAt: updatedAt,
	})
	assert.Equal(t, int64(31536000), fileResult.VersionRetentionSeconds, "a file override may be longer than the workspace default")
	assert.Equal(t, RetentionSourceFile, fileResult.VersionRetentionSecondsSource)
	require.NotNil(t, fileResult.VersionRetentionSecondsOverride)
	assert.Equal(t, int64(31536000), *fileResult.VersionRetentionSecondsOverride)

	fallback := personalFileRetentionResult(7, sqlc.GetPersonalFileRetentionPolicyRow{})
	assert.Equal(t, int64(604800), fallback.VersionRetentionSeconds)
	assert.Equal(t, RetentionSourcePlan, fallback.VersionRetentionSecondsSource)
}

func TestFileRetentionService_RejectsNonOwnerAndWorkspaceEditor(t *testing.T) {
	ctrl := gomock.NewController(t)
	queries := mocks.NewMockQuerier(ctrl)
	svc := NewFileRetentionService(zap.NewNop().Sugar(), queries, nil)
	callerID := uuid.New()
	queries.EXPECT().GetPersonalFileRetentionPolicy(gomock.Any(), int32(9)).
		Return(sqlc.GetPersonalFileRetentionPolicyRow{ID: 9, OwnerID: uuid.New()}, nil)

	_, err := svc.GetPersonalFileRetention(t.Context(), 9, callerID)
	assert.ErrorIs(t, err, ErrAccessDenied)

	workspaceID := uuid.New()
	queries.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID, UserID: callerID,
	}).Return("editor", nil)
	_, err = svc.GetWorkspaceFileRetention(t.Context(), workspaceID, uuid.New(), callerID)
	assert.ErrorIs(t, err, ErrWsForbidden)
}

func TestFileRetentionService_UpdatePersonalStoresOverrideAndAudit(t *testing.T) {
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileRetentionService(zap.NewNop().Sugar(), repository.Queries(), repository)

	fileID := int32(7)
	ownerID := uuid.New()
	planID := uuid.New()
	now := time.Now()
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("GetPersonalFileRetentionPolicy").WithArgs(fileID).
		WillReturnRows(personalFileRetentionSQLRows(sqlc.GetPersonalFileRetentionPolicyRow{
			ID: fileID, OwnerID: ownerID,
			PlanVersionRetentionSeconds: sql.NullInt64{Int64: 604800, Valid: true},
		}))
	dbMock.ExpectQuery("LockUserForUpdate").WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	dbMock.ExpectQuery("GetUserById").
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_bucket", "user_email", "created_at", "plan_id"}).
			AddRow(ownerID, nil, "owner@example.com", now, planID))
	dbMock.ExpectQuery("LockPlanForShare").WithArgs(planID).
		WillReturnRows(adminPlanSQLRows(sqlc.Plan{ID: planID, VersionRetentionSeconds: 604800}))
	dbMock.ExpectQuery("LockPersonalFileForRetention").WithArgs(fileID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "owner_id"}).AddRow(fileID, ownerID))
	dbMock.ExpectExec(regexp.QuoteMeta("UPDATE files")).
		WithArgs(sql.NullInt64{Int64: 3600, Valid: true}, uuid.NullUUID{UUID: ownerID, Valid: true}, fileID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	dbMock.ExpectQuery("GetPersonalFileRetentionPolicy").WithArgs(fileID).
		WillReturnRows(personalFileRetentionSQLRows(sqlc.GetPersonalFileRetentionPolicyRow{
			ID: fileID, OwnerID: ownerID,
			VersionRetentionSeconds:     sql.NullInt64{Int64: 3600, Valid: true},
			PlanVersionRetentionSeconds: sql.NullInt64{Int64: 604800, Valid: true},
			RetentionUpdatedBy:          uuid.NullUUID{UUID: ownerID, Valid: true},
			RetentionUpdatedAt:          sql.NullTime{Time: now, Valid: true},
		}))
	dbMock.ExpectCommit()

	result, err := svc.UpdatePersonalFileRetention(t.Context(), fileID, ownerID, FileRetentionUpdateRequest{
		VersionRetentionSeconds: OptionalNullableInt64{Set: true, Value: int64Ptr(3600)},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3600), result.VersionRetentionSeconds)
	assert.Equal(t, RetentionSourceFile, result.VersionRetentionSecondsSource)
	require.NotNil(t, result.UpdatedBy)
	assert.Equal(t, ownerID, *result.UpdatedBy)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func TestFileRetentionService_WorkspaceAdminClearsOverride(t *testing.T) {
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewFileRetentionService(zap.NewNop().Sugar(), repository.Queries(), repository)

	workspaceID := uuid.New()
	fileID := uuid.New()
	ownerID := uuid.New()
	adminID := uuid.New()
	planID := uuid.New()
	now := time.Now()
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("LockWorkspace").WithArgs(workspaceID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	dbMock.ExpectQuery("GetUserWorkspaceRole").WithArgs(workspaceID, adminID).
		WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("admin"))
	dbMock.ExpectQuery("GetWorkspaceById").
		WillReturnRows(sqlmock.NewRows([]string{"id", "slug", "name", "owner_id", "created_at"}).
			AddRow(workspaceID, "ws", "Workspace", ownerID, now))
	dbMock.ExpectQuery("LockUserForUpdate").WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	dbMock.ExpectQuery("GetUserById").
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_bucket", "user_email", "created_at", "plan_id"}).
			AddRow(ownerID, nil, "owner@example.com", now, planID))
	dbMock.ExpectQuery("LockPlanForShare").WithArgs(planID).
		WillReturnRows(adminPlanSQLRows(sqlc.Plan{ID: planID, VersionRetentionSeconds: 604800}))
	dbMock.ExpectQuery("LockWorkspaceFileForRetention").
		WillReturnRows(sqlmock.NewRows([]string{"id", "workspace_id"}).AddRow(fileID, workspaceID))
	dbMock.ExpectExec(regexp.QuoteMeta("UPDATE workspace_files")).
		WithArgs(sql.NullInt64{}, uuid.NullUUID{UUID: adminID, Valid: true}, fileID, workspaceID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	dbMock.ExpectQuery("GetWorkspaceFileRetentionPolicy").
		WillReturnRows(workspaceFileRetentionSQLRows(sqlc.GetWorkspaceFileRetentionPolicyRow{
			ID: fileID, WorkspaceID: workspaceID, OwnerID: ownerID,
			WorkspaceVersionRetentionSeconds: sql.NullInt64{Int64: 86400, Valid: true},
			PlanVersionRetentionSeconds:      sql.NullInt64{Int64: 604800, Valid: true},
			RetentionUpdatedBy:               uuid.NullUUID{UUID: adminID, Valid: true},
			RetentionUpdatedAt:               sql.NullTime{Time: now, Valid: true},
		}))
	dbMock.ExpectCommit()

	result, err := svc.UpdateWorkspaceFileRetention(t.Context(), workspaceID, fileID, adminID, FileRetentionUpdateRequest{
		VersionRetentionSeconds: OptionalNullableInt64{Set: true},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(86400), result.VersionRetentionSeconds)
	assert.Equal(t, RetentionSourceWorkspace, result.VersionRetentionSecondsSource)
	assert.Nil(t, result.VersionRetentionSecondsOverride)
	require.NotNil(t, result.UpdatedBy)
	assert.Equal(t, adminID, *result.UpdatedBy)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func personalFileRetentionSQLRows(row sqlc.GetPersonalFileRetentionPolicyRow) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "owner_id", "version_retention_seconds", "retention_updated_by",
		"retention_updated_at", "plan_version_retention_seconds",
	}).AddRow(
		row.ID, row.OwnerID, row.VersionRetentionSeconds, row.RetentionUpdatedBy,
		row.RetentionUpdatedAt, row.PlanVersionRetentionSeconds,
	)
}

func workspaceFileRetentionSQLRows(row sqlc.GetWorkspaceFileRetentionPolicyRow) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "workspace_id", "owner_id", "version_retention_seconds",
		"retention_updated_by", "retention_updated_at",
		"workspace_version_retention_seconds", "plan_version_retention_seconds",
	}).AddRow(
		row.ID, row.WorkspaceID, row.OwnerID, row.VersionRetentionSeconds,
		row.RetentionUpdatedBy, row.RetentionUpdatedAt,
		row.WorkspaceVersionRetentionSeconds, row.PlanVersionRetentionSeconds,
	)
}

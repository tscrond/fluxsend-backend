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

func TestWorkspaceRetentionResultEffectiveSources(t *testing.T) {
	workspaceID := uuid.New()
	tests := []struct {
		name          string
		planCount     sql.NullInt64
		planAge       sql.NullInt64
		overrideCount sql.NullInt64
		overrideAge   sql.NullInt64
		wantCount     *int64
		sourceCount   string
		eligible      bool
	}{
		{
			name:        "inherits finite plan",
			planCount:   sql.NullInt64{Int64: 50, Valid: true},
			planAge:     sql.NullInt64{Int64: 365, Valid: true},
			wantCount:   int64Ptr(50),
			sourceCount: RetentionSourcePlan,
			eligible:    true,
		},
		{
			name:          "uses finite workspace override",
			planCount:     sql.NullInt64{Int64: 50, Valid: true},
			overrideCount: sql.NullInt64{Int64: 20, Valid: true},
			wantCount:     int64Ptr(20),
			sourceCount:   RetentionSourceWorkspace,
			eligible:      true,
		},
		{
			name:          "unlimited plan is not overridable",
			overrideCount: sql.NullInt64{Int64: 20, Valid: true},
			wantCount:     nil,
			sourceCount:   RetentionSourceUnlimited,
			eligible:      false,
		},
		{
			name:          "stale override cannot exceed a lowered plan",
			planCount:     sql.NullInt64{Int64: 10, Valid: true},
			overrideCount: sql.NullInt64{Int64: 20, Valid: true},
			wantCount:     int64Ptr(10),
			sourceCount:   RetentionSourcePlan,
			eligible:      true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := workspaceRetentionResult(workspaceID, sqlc.GetWorkspaceRetentionPolicyRow{
				PlanMaxFileVersions:      tt.planCount,
				PlanVersionRetentionDays: tt.planAge,
				MaxFileVersions:          tt.overrideCount,
				VersionRetentionDays:     tt.overrideAge,
			})
			assert.Equal(t, tt.wantCount, result.MaxFileVersions)
			assert.Equal(t, tt.sourceCount, result.MaxFileVersionsSource)
			assert.Equal(t, tt.eligible, result.MaxFileVersionsOverrideEligible)
			assert.Equal(t, "deferred", result.NextEvaluation)
		})
	}
}

func TestWorkspaceRetentionService_GetRequiresOwnerOrAdmin(t *testing.T) {
	for _, role := range []string{"editor", "viewer"} {
		t.Run(role, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			queries := mocks.NewMockQuerier(ctrl)
			svc := NewWorkspaceRetentionService(zap.NewNop().Sugar(), queries, nil)
			workspaceID := uuid.New()
			callerID := uuid.New()
			queries.EXPECT().GetUserWorkspaceRole(gomock.Any(), sqlc.GetUserWorkspaceRoleParams{
				WorkspaceID: workspaceID,
				UserID:      callerID,
			}).Return(role, nil)

			_, err := svc.GetWorkspaceRetention(t.Context(), workspaceID, callerID)
			assert.ErrorIs(t, err, ErrWsForbidden)
		})
	}
}

func TestWorkspaceRetentionService_GetRejectsNonMember(t *testing.T) {
	ctrl := gomock.NewController(t)
	queries := mocks.NewMockQuerier(ctrl)
	svc := NewWorkspaceRetentionService(zap.NewNop().Sugar(), queries, nil)
	workspaceID := uuid.New()
	callerID := uuid.New()
	queries.EXPECT().GetUserWorkspaceRole(gomock.Any(), gomock.Any()).Return("", sql.ErrNoRows)

	_, err := svc.GetWorkspaceRetention(t.Context(), workspaceID, callerID)
	assert.ErrorIs(t, err, ErrWsForbidden)
}

func TestValidateWorkspaceRetention(t *testing.T) {
	finite := sql.NullInt64{Int64: 10, Valid: true}
	require.NoError(t, validateWorkspaceRetention("max_file_versions", int64Ptr(5), finite))
	require.NoError(t, validateWorkspaceRetention("max_file_versions", nil, sql.NullInt64{}), "clearing an override always remains possible")
	for _, value := range []int64{0, -1, 11} {
		var validationErr *PlanValidationError
		require.ErrorAs(t, validateWorkspaceRetention("max_file_versions", &value, finite), &validationErr)
		assert.Equal(t, "max_file_versions", validationErr.Field)
	}
	var validationErr *PlanValidationError
	require.ErrorAs(t, validateWorkspaceRetention("max_file_versions", int64Ptr(5), sql.NullInt64{}), &validationErr)
	assert.Equal(t, "max_file_versions", validationErr.Field)
}

func TestWorkspaceRetentionService_UpdateOwnerOverride(t *testing.T) {
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceRetentionService(zap.NewNop().Sugar(), repository.Queries(), repository)

	workspaceID := uuid.New()
	ownerID := uuid.New()
	callerID := uuid.New()
	planID := uuid.New()
	now := time.Now()
	plan := sqlc.Plan{
		ID:                   planID,
		MaxFileVersions:      sql.NullInt64{Int64: 50, Valid: true},
		VersionRetentionDays: sql.NullInt64{Int64: 365, Valid: true},
	}
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("LockWorkspace").WithArgs(workspaceID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	dbMock.ExpectQuery("GetUserWorkspaceRole").WithArgs(workspaceID, callerID).WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("owner"))
	dbMock.ExpectQuery("GetWorkspaceById").
		WillReturnRows(sqlmock.NewRows([]string{"id", "slug", "name", "owner_id", "created_at"}).AddRow(workspaceID, "ws", "Workspace", ownerID, now))
	dbMock.ExpectQuery("LockUserForUpdate").WithArgs(ownerID).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	dbMock.ExpectQuery("GetUserById").
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_bucket", "user_email", "created_at", "plan_id"}).AddRow(ownerID, nil, "owner@example.com", now, planID))
	dbMock.ExpectQuery("LockPlanForShare").WithArgs(planID).WillReturnRows(adminPlanSQLRows(plan))
	dbMock.ExpectQuery("GetWorkspaceRetentionPolicy").WithArgs(workspaceID).
		WillReturnRows(workspaceRetentionPolicySQLRows(sqlc.GetWorkspaceRetentionPolicyRow{
			OwnerID: ownerID, PlanMaxFileVersions: plan.MaxFileVersions, PlanVersionRetentionDays: plan.VersionRetentionDays,
		}))
	dbMock.ExpectExec(regexp.QuoteMeta("UPDATE workspaces")).
		WithArgs(workspaceID, uuid.NullUUID{UUID: callerID, Valid: true}, sql.NullInt64{Int64: 20, Valid: true}, sql.NullInt64{}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	dbMock.ExpectQuery("GetWorkspaceRetentionPolicy").WithArgs(workspaceID).
		WillReturnRows(workspaceRetentionPolicySQLRows(sqlc.GetWorkspaceRetentionPolicyRow{
			OwnerID:                  ownerID,
			MaxFileVersions:          sql.NullInt64{Int64: 20, Valid: true},
			PlanMaxFileVersions:      plan.MaxFileVersions,
			PlanVersionRetentionDays: plan.VersionRetentionDays,
			RetentionUpdatedBy:       uuid.NullUUID{UUID: callerID, Valid: true},
			RetentionUpdatedAt:       sql.NullTime{Time: now, Valid: true},
		}))
	dbMock.ExpectCommit()

	result, err := svc.UpdateWorkspaceRetention(t.Context(), workspaceID, callerID, WorkspaceRetentionUpdateRequest{
		MaxFileVersions: OptionalNullableInt64{Set: true, Value: int64Ptr(20)},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(20), *result.MaxFileVersions)
	assert.Equal(t, RetentionSourceWorkspace, result.MaxFileVersionsSource)
	assert.Equal(t, int64(365), *result.VersionRetentionDays)
	require.NotNil(t, result.UpdatedBy)
	assert.Equal(t, callerID, *result.UpdatedBy)
	require.NotNil(t, result.UpdatedAt)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func TestWorkspaceRetentionService_UpdateRejectsBoundAtomically(t *testing.T) {
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceRetentionService(zap.NewNop().Sugar(), repository.Queries(), repository)

	workspaceID := uuid.New()
	ownerID := uuid.New()
	callerID := uuid.New()
	planID := uuid.New()
	now := time.Now()
	plan := sqlc.Plan{
		ID:                   planID,
		MaxFileVersions:      sql.NullInt64{Int64: 10, Valid: true},
		VersionRetentionDays: sql.NullInt64{Int64: 30, Valid: true},
	}
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("LockWorkspace").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	dbMock.ExpectQuery("GetUserWorkspaceRole").WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("admin"))
	dbMock.ExpectQuery("GetWorkspaceById").
		WillReturnRows(sqlmock.NewRows([]string{"id", "slug", "name", "owner_id", "created_at"}).AddRow(workspaceID, "ws", "Workspace", ownerID, now))
	dbMock.ExpectQuery("LockUserForUpdate").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	dbMock.ExpectQuery("GetUserById").
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_bucket", "user_email", "created_at", "plan_id"}).AddRow(ownerID, nil, "owner@example.com", now, planID))
	dbMock.ExpectQuery("LockPlanForShare").WillReturnRows(adminPlanSQLRows(plan))
	dbMock.ExpectQuery("GetWorkspaceRetentionPolicy").
		WillReturnRows(workspaceRetentionPolicySQLRows(sqlc.GetWorkspaceRetentionPolicyRow{
			OwnerID: ownerID, MaxFileVersions: sql.NullInt64{Int64: 5, Valid: true}, PlanMaxFileVersions: plan.MaxFileVersions,
			PlanVersionRetentionDays: plan.VersionRetentionDays,
		}))
	dbMock.ExpectRollback()

	_, err = svc.UpdateWorkspaceRetention(t.Context(), workspaceID, callerID, WorkspaceRetentionUpdateRequest{
		MaxFileVersions:      OptionalNullableInt64{Set: true, Value: int64Ptr(8)},
		VersionRetentionDays: OptionalNullableInt64{Set: true, Value: int64Ptr(31)},
	})
	var validationErr *PlanValidationError
	require.ErrorAs(t, err, &validationErr)
	assert.Equal(t, "version_retention_days", validationErr.Field)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func TestWorkspaceRetentionService_UpdateRejectsEditorBeforeReads(t *testing.T) {
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewWorkspaceRetentionService(zap.NewNop().Sugar(), repository.Queries(), repository)
	workspaceID := uuid.New()
	callerID := uuid.New()
	dbMock.ExpectBegin()
	dbMock.ExpectQuery("LockWorkspace").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(workspaceID))
	dbMock.ExpectQuery("GetUserWorkspaceRole").WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow("editor"))
	dbMock.ExpectRollback()

	_, err = svc.UpdateWorkspaceRetention(t.Context(), workspaceID, callerID, WorkspaceRetentionUpdateRequest{})
	assert.ErrorIs(t, err, ErrWsForbidden)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func workspaceRetentionPolicySQLRows(policy sqlc.GetWorkspaceRetentionPolicyRow) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"owner_id", "max_file_versions", "version_retention_days",
		"retention_updated_by", "retention_updated_at",
		"plan_max_file_versions", "plan_version_retention_days",
	}).AddRow(
		policy.OwnerID, policy.MaxFileVersions, policy.VersionRetentionDays,
		policy.RetentionUpdatedBy, policy.RetentionUpdatedAt,
		policy.PlanMaxFileVersions, policy.PlanVersionRetentionDays,
	)
}

func int64Ptr(value int64) *int64 {
	return &value
}

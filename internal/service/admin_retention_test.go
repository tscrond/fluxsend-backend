package service

import (
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestCreatePlanRequestDistinguishesOmittedAndNullRetention(t *testing.T) {
	var request CreatePlanRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"custom","max_file_versions":null,"version_retention_seconds":604800}`), &request))
	assert.True(t, request.MaxFileVersions.Set)
	assert.Nil(t, request.MaxFileVersions.Value)
	assert.True(t, request.VersionRetentionSeconds.Set)
	require.NotNil(t, request.VersionRetentionSeconds.Value)
	assert.Equal(t, int64(604800), *request.VersionRetentionSeconds.Value)
}

func TestCreatePlanRequestRejectsLegacyDayField(t *testing.T) {
	var request CreatePlanRequest
	require.NoError(t, json.Unmarshal([]byte(`{"name":"custom","version_retention_days":30}`), &request))
	err := rejectLegacyRetentionRequest(request)
	var validationErr *PlanValidationError
	require.ErrorAs(t, err, &validationErr)
	assert.Equal(t, "version_retention_days", validationErr.Field)
}

func TestAdminService_CreatePlanRetentionDefaults(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		maxCount sql.NullInt64
		maxAge   int64
	}{
		{name: "omitted uses defaults", body: `{}`, maxCount: sql.NullInt64{Int64: 50, Valid: true}, maxAge: 604800},
		{name: "count null is unlimited and age keeps its default", body: `{"max_file_versions":null}`, maxCount: sql.NullInt64{}, maxAge: 604800},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, dbMock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
			svc := NewAdminService(zap.NewNop().Sugar(), repository, nil)

			var request CreatePlanRequest
			require.NoError(t, json.Unmarshal([]byte(tt.body), &request))
			request.Name = "custom"
			now := time.Now()
			plan := sqlc.Plan{
				ID:                      uuid.New(),
				Name:                    request.Name,
				MaxFileVersions:         tt.maxCount,
				VersionRetentionSeconds: tt.maxAge,
				CreatedAt:               now,
			}
			dbMock.ExpectQuery(regexp.QuoteMeta("INSERT INTO plans")).WithArgs(
				request.Name,
				request.MaxTotalStorageBytes,
				request.MaxFileSizeBytes,
				request.MaxFiles,
				request.MaxFilesSentPerDay,
				request.MaxSharesPerDay,
				request.MaxFilesWorkspace,
				request.MaxUserWorkspaces,
				request.MaxTotalStorageBytesWorkspace,
				request.MaxUsersWorkspace,
				request.MaxWorkspaceFolders,
				request.MaxPrivateAPIKeys,
				request.MaxWorkspaceAPIKeys,
				tt.maxCount,
				tt.maxAge,
			).WillReturnRows(adminPlanSQLRows(plan))

			result, err := svc.CreatePlan(t.Context(), request)
			require.NoError(t, err)
			assert.Equal(t, plan.ID, result.ID)
			if tt.maxCount.Valid {
				require.NotNil(t, result.MaxFileVersions)
				assert.Equal(t, tt.maxCount.Int64, *result.MaxFileVersions)
			} else {
				assert.Nil(t, result.MaxFileVersions)
			}
			assert.Equal(t, tt.maxAge, result.VersionRetentionSeconds)
			require.NoError(t, dbMock.ExpectationsWereMet())
		})
	}
}

func TestAdminService_UpdatePlanPreservesOmittedRetentionAndClearsNull(t *testing.T) {
	tests := []struct {
		name        string
		body        string
		setCount    bool
		count       sql.NullInt64
		setAge      bool
		age         sql.NullInt64
		resultCount sql.NullInt64
	}{
		{
			name:        "omitted preserves existing policy",
			body:        `{}`,
			resultCount: sql.NullInt64{Int64: 50, Valid: true},
		},
		{
			name:        "explicit null becomes unlimited",
			body:        `{"max_file_versions":null}`,
			setCount:    true,
			resultCount: sql.NullInt64{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, dbMock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
			svc := NewAdminService(zap.NewNop().Sugar(), repository, nil)
			planID := uuid.New()

			var request CreatePlanRequest
			require.NoError(t, json.Unmarshal([]byte(tt.body), &request))
			request.Name = "custom"
			plan := sqlc.Plan{ID: planID, Name: request.Name, MaxFileVersions: tt.resultCount, VersionRetentionSeconds: 604800}
			dbMock.ExpectQuery(regexp.QuoteMeta("UPDATE plans")).WithArgs(
				request.Name,
				request.MaxTotalStorageBytes,
				request.MaxFileSizeBytes,
				request.MaxFiles,
				request.MaxFilesSentPerDay,
				request.MaxSharesPerDay,
				request.MaxFilesWorkspace,
				request.MaxUserWorkspaces,
				request.MaxTotalStorageBytesWorkspace,
				request.MaxUsersWorkspace,
				request.MaxWorkspaceFolders,
				request.MaxPrivateAPIKeys,
				request.MaxWorkspaceAPIKeys,
				planID,
				tt.setCount,
				tt.count,
				tt.setAge,
				tt.age,
			).WillReturnRows(adminPlanSQLRows(plan))

			result, err := svc.UpdatePlan(t.Context(), planID, request)
			require.NoError(t, err)
			assert.Equal(t, planID, result.ID)
			if tt.resultCount.Valid {
				require.NotNil(t, result.MaxFileVersions)
				assert.Equal(t, tt.resultCount.Int64, *result.MaxFileVersions)
			} else {
				assert.Nil(t, result.MaxFileVersions)
			}
			require.NoError(t, dbMock.ExpectationsWereMet())
		})
	}
}

func TestAdminService_PlanListAndDetailExposeNullRetention(t *testing.T) {
	db, dbMock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	svc := NewAdminService(zap.NewNop().Sugar(), repository, nil)
	plan := sqlc.Plan{ID: uuid.New(), Name: "unlimited", CreatedAt: time.Now(), VersionRetentionSeconds: 604800}

	dbMock.ExpectQuery("ListPlansAdmin").WillReturnRows(adminPlanSQLRows(plan))
	plans, err := svc.ListPlans(t.Context())
	require.NoError(t, err)
	require.Len(t, plans, 1)
	assert.Nil(t, plans[0].MaxFileVersions)
	assert.Equal(t, int64(604800), plans[0].VersionRetentionSeconds)

	dbMock.ExpectQuery("GetPlanByID").
		WithArgs(plan.ID).
		WillReturnRows(adminPlanSQLRows(plan))
	detail, err := svc.GetPlan(t.Context(), plan.ID)
	require.NoError(t, err)
	assert.Equal(t, plan.ID, detail.ID)
	assert.Nil(t, detail.MaxFileVersions)
	assert.Equal(t, int64(604800), detail.VersionRetentionSeconds)
	require.NoError(t, dbMock.ExpectationsWereMet())
}

func TestAdminService_RejectsInvalidPlanRetention(t *testing.T) {
	tests := []struct {
		field string
		value int64
		max   int64
	}{
		{field: "max_file_versions", value: 0, max: maxPlanFileVersions},
		{field: "max_file_versions", value: -1, max: maxPlanFileVersions},
		{field: "max_file_versions", value: maxPlanFileVersions + 1, max: maxPlanFileVersions},
	}
	for _, tt := range tests {
		t.Run(tt.field, func(t *testing.T) {
			err := validatePlanRetention(tt.field, &tt.value, tt.max)
			var validationErr *PlanValidationError
			require.True(t, errors.As(err, &validationErr))
			assert.Equal(t, tt.field, validationErr.Field)
		})
	}
}

func TestAdminService_ValidatesVersionRetentionSeconds(t *testing.T) {
	for _, value := range []int64{0, 3599, 31536001} {
		var validationErr *PlanValidationError
		require.ErrorAs(t, validateVersionRetentionSeconds("version_retention_seconds", &value), &validationErr)
		assert.Equal(t, "version_retention_seconds", validationErr.Field)
		assert.Equal(t, "must be between 3600 and 31536000", validationErr.Rule)
	}
	var validationErr *PlanValidationError
	require.ErrorAs(t, validateVersionRetentionSeconds("version_retention_seconds", nil), &validationErr)
	assert.Equal(t, "version_retention_seconds", validationErr.Field)
	for _, value := range []int64{3600, 604800, 31536000} {
		require.NoError(t, validateVersionRetentionSeconds("version_retention_seconds", &value))
	}
	require.Error(t, func() error {
		_, err := (&adminService{}).UpdatePlan(t.Context(), uuid.New(), CreatePlanRequest{
			Name:                    "custom",
			VersionRetentionSeconds: OptionalNullableInt64{Set: true},
		})
		return err
	}(), "explicit null cannot remove the finite plan age limit")
}

func adminPlanSQLRows(plan sqlc.Plan) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "name", "max_total_storage_bytes", "max_file_size_bytes", "max_files",
		"max_files_sent_per_day", "max_shares_per_day", "created_at",
		"max_files_workspace", "max_user_workspaces",
		"max_total_storage_bytes_workspace", "max_users_workspace",
		"max_workspace_folders", "max_private_api_keys", "max_workspace_api_keys",
		"max_file_versions", "version_retention_seconds",
	}).AddRow(
		plan.ID, plan.Name, plan.MaxTotalStorageBytes, plan.MaxFileSizeBytes,
		plan.MaxFiles, plan.MaxFilesSentPerDay, plan.MaxSharesPerDay, plan.CreatedAt,
		plan.MaxFilesWorkspace, plan.MaxUserWorkspaces,
		plan.MaxTotalStorageBytesWorkspace, plan.MaxUsersWorkspace,
		plan.MaxWorkspaceFolders, plan.MaxPrivateApiKeys, plan.MaxWorkspaceApiKeys,
		plan.MaxFileVersions, plan.VersionRetentionSeconds,
	)
}

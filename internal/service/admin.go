package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
	"github.com/tscrond/fluxsend-backend/pkg"
	"go.uber.org/zap"
)

type AdminService interface {
	ListUsers(ctx context.Context) ([]sqlc.ListUsersAdminRow, error)
	GetUser(ctx context.Context, userID uuid.UUID) (sqlc.GetUserAdminByIDRow, error)
	CreateUser(ctx context.Context, email string) (sqlc.User, error)
	DeleteUser(ctx context.Context, userID uuid.UUID) (sqlc.User, error)
	AssignUserPlan(ctx context.Context, userID, planID uuid.UUID) error
	ListPlans(ctx context.Context) ([]PlanResult, error)
	GetPlan(ctx context.Context, id uuid.UUID) (PlanResult, error)
	CreatePlan(ctx context.Context, req CreatePlanRequest) (PlanResult, error)
	UpdatePlan(ctx context.Context, id uuid.UUID, req CreatePlanRequest) (PlanResult, error)
	CapacitySummary(ctx context.Context) (sqlc.ServerCapacitySummaryRow, error)
}

const (
	defaultMaxFileVersions         int64 = 50
	defaultVersionRetentionSeconds int64 = 604800
	minVersionRetentionSeconds     int64 = 3600
	maxPlanFileVersions            int64 = 10000
	maxVersionRetentionSeconds     int64 = 31536000
)

type OptionalNullableInt64 struct {
	Set   bool
	Value *int64
}

func (v *OptionalNullableInt64) UnmarshalJSON(data []byte) error {
	v.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		v.Value = nil
		return nil
	}
	var value int64
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	v.Value = &value
	return nil
}

type PlanValidationError struct {
	Field string
	Rule  string
}

func (e *PlanValidationError) Error() string {
	return e.Field + " " + e.Rule
}

type CreatePlanRequest struct {
	Name                          string                `json:"name"`
	MaxTotalStorageBytes          int64                 `json:"max_total_storage_bytes"`
	MaxFileSizeBytes              int64                 `json:"max_file_size_bytes"`
	MaxFiles                      int32                 `json:"max_files"`
	MaxFilesSentPerDay            int32                 `json:"max_files_sent_per_day"`
	MaxSharesPerDay               int32                 `json:"max_shares_per_day"`
	MaxFilesWorkspace             int64                 `json:"max_files_workspace"`
	MaxUserWorkspaces             int64                 `json:"max_user_workspaces"`
	MaxTotalStorageBytesWorkspace int64                 `json:"max_total_storage_bytes_workspace"`
	MaxUsersWorkspace             int64                 `json:"max_users_workspace"`
	MaxWorkspaceFolders           int64                 `json:"max_workspace_folders"`
	MaxPrivateAPIKeys             int64                 `json:"max_private_api_keys"`
	MaxWorkspaceAPIKeys           int64                 `json:"max_workspace_api_keys"`
	MaxFileVersions               OptionalNullableInt64 `json:"max_file_versions"`
	VersionRetentionSeconds       OptionalNullableInt64 `json:"version_retention_seconds"`
	legacyVersionRetentionDays    bool
}

func (r *CreatePlanRequest) UnmarshalJSON(data []byte) error {
	type requestAlias CreatePlanRequest
	var decoded requestAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	_, legacy := fields["version_retention_days"]
	*r = CreatePlanRequest(decoded)
	r.legacyVersionRetentionDays = legacy
	return nil
}

type PlanResult struct {
	ID                            uuid.UUID `json:"id"`
	Name                          string    `json:"name"`
	MaxTotalStorageBytes          int64     `json:"max_total_storage_bytes"`
	MaxFileSizeBytes              int64     `json:"max_file_size_bytes"`
	MaxFiles                      int32     `json:"max_files"`
	MaxFilesSentPerDay            int32     `json:"max_files_sent_per_day"`
	MaxSharesPerDay               int32     `json:"max_shares_per_day"`
	CreatedAt                     time.Time `json:"created_at"`
	MaxFilesWorkspace             int64     `json:"max_files_workspace"`
	MaxUserWorkspaces             int64     `json:"max_user_workspaces"`
	MaxTotalStorageBytesWorkspace int64     `json:"max_total_storage_bytes_workspace"`
	MaxUsersWorkspace             int64     `json:"max_users_workspace"`
	MaxWorkspaceFolders           int64     `json:"max_workspace_folders"`
	MaxPrivateAPIKeys             int64     `json:"max_private_api_keys"`
	MaxWorkspaceAPIKeys           int64     `json:"max_workspace_api_keys"`
	MaxFileVersions               *int64    `json:"max_file_versions"`
	VersionRetentionSeconds       int64     `json:"version_retention_seconds"`
}

type adminService struct {
	log        *zap.SugaredLogger
	repository repo.Repository
	storage    storagetypes.ObjectStorage
}

func NewAdminService(log *zap.SugaredLogger, repository repo.Repository, storage storagetypes.ObjectStorage) AdminService {
	return &adminService{log: log, repository: repository, storage: storage}
}

func (s *adminService) ListUsers(ctx context.Context) ([]sqlc.ListUsersAdminRow, error) {
	return s.repository.Queries().ListUsersAdmin(ctx)
}

func (s *adminService) GetUser(ctx context.Context, userID uuid.UUID) (sqlc.GetUserAdminByIDRow, error) {
	return s.repository.Queries().GetUserAdminByID(ctx, userID)
}

func (s *adminService) CreateUser(ctx context.Context, email string) (sqlc.User, error) {
	return s.repository.Queries().CreateUser(ctx, email)
}

func (s *adminService) DeleteUser(ctx context.Context, userID uuid.UUID) (sqlc.User, error) {
	bucketName := pkg.GetUserBucketName(s.storage.GetBucketBaseName(), userID.String())
	if err := deleteUserStorage(ctx, s.repository.Queries(), s.storage, userID, bucketName); err != nil {
		return sqlc.User{}, err
	}
	return s.repository.Queries().DeleteAccount(ctx, userID)
}

func (s *adminService) AssignUserPlan(ctx context.Context, userID, planID uuid.UUID) error {
	return s.repository.Queries().UpdateUserPlan(ctx, sqlc.UpdateUserPlanParams{ID: userID, PlanID: uuid.NullUUID{UUID: planID, Valid: true}})
}

func (s *adminService) ListPlans(ctx context.Context) ([]PlanResult, error) {
	plans, err := s.repository.Queries().ListPlansAdmin(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]PlanResult, 0, len(plans))
	for _, plan := range plans {
		results = append(results, planResult(plan))
	}
	return results, nil
}

func (s *adminService) GetPlan(ctx context.Context, id uuid.UUID) (PlanResult, error) {
	plan, err := s.repository.Queries().GetPlanByID(ctx, id)
	if err != nil {
		return PlanResult{}, err
	}
	return planResult(plan), nil
}

func (s *adminService) CreatePlan(ctx context.Context, req CreatePlanRequest) (PlanResult, error) {
	if err := rejectLegacyRetentionRequest(req); err != nil {
		return PlanResult{}, err
	}
	if req.Name == "" {
		return PlanResult{}, &PlanValidationError{Field: "name", Rule: "is required"}
	}
	maxFileVersions := defaultRetentionValue(defaultMaxFileVersions)
	if req.MaxFileVersions.Set {
		maxFileVersions = req.MaxFileVersions.Value
	}
	versionRetentionSeconds := defaultRetentionValue(defaultVersionRetentionSeconds)
	if req.VersionRetentionSeconds.Set {
		versionRetentionSeconds = req.VersionRetentionSeconds.Value
	}
	if err := validatePlanRetention("max_file_versions", maxFileVersions, maxPlanFileVersions); err != nil {
		return PlanResult{}, err
	}
	if err := validateVersionRetentionSeconds("version_retention_seconds", versionRetentionSeconds); err != nil {
		return PlanResult{}, err
	}
	plan, err := s.repository.Queries().CreatePlanAdmin(ctx, sqlc.CreatePlanAdminParams{
		Name:                          req.Name,
		MaxTotalStorageBytes:          req.MaxTotalStorageBytes,
		MaxFileSizeBytes:              req.MaxFileSizeBytes,
		MaxFiles:                      req.MaxFiles,
		MaxFilesSentPerDay:            req.MaxFilesSentPerDay,
		MaxSharesPerDay:               req.MaxSharesPerDay,
		MaxFilesWorkspace:             req.MaxFilesWorkspace,
		MaxUserWorkspaces:             req.MaxUserWorkspaces,
		MaxTotalStorageBytesWorkspace: req.MaxTotalStorageBytesWorkspace,
		MaxUsersWorkspace:             req.MaxUsersWorkspace,
		MaxWorkspaceFolders:           req.MaxWorkspaceFolders,
		MaxPrivateApiKeys:             req.MaxPrivateAPIKeys,
		MaxWorkspaceApiKeys:           req.MaxWorkspaceAPIKeys,
		MaxFileVersions:               nullableInt64Value(maxFileVersions),
		VersionRetentionSeconds:       *versionRetentionSeconds,
	})
	if err != nil {
		return PlanResult{}, err
	}
	return planResult(plan), nil
}

func (s *adminService) UpdatePlan(ctx context.Context, id uuid.UUID, req CreatePlanRequest) (PlanResult, error) {
	if err := rejectLegacyRetentionRequest(req); err != nil {
		return PlanResult{}, err
	}
	if req.Name == "" {
		return PlanResult{}, &PlanValidationError{Field: "name", Rule: "is required"}
	}
	if req.MaxFileVersions.Set {
		if err := validatePlanRetention("max_file_versions", req.MaxFileVersions.Value, maxPlanFileVersions); err != nil {
			return PlanResult{}, err
		}
	}
	if req.VersionRetentionSeconds.Set {
		if err := validateVersionRetentionSeconds("version_retention_seconds", req.VersionRetentionSeconds.Value); err != nil {
			return PlanResult{}, err
		}
	}
	plan, err := s.repository.Queries().UpdatePlanAdmin(ctx, sqlc.UpdatePlanAdminParams{
		Name:                          req.Name,
		MaxTotalStorageBytes:          req.MaxTotalStorageBytes,
		MaxFileSizeBytes:              req.MaxFileSizeBytes,
		MaxFiles:                      req.MaxFiles,
		MaxFilesSentPerDay:            req.MaxFilesSentPerDay,
		MaxSharesPerDay:               req.MaxSharesPerDay,
		MaxFilesWorkspace:             req.MaxFilesWorkspace,
		MaxUserWorkspaces:             req.MaxUserWorkspaces,
		MaxTotalStorageBytesWorkspace: req.MaxTotalStorageBytesWorkspace,
		MaxUsersWorkspace:             req.MaxUsersWorkspace,
		MaxWorkspaceFolders:           req.MaxWorkspaceFolders,
		MaxPrivateApiKeys:             req.MaxPrivateAPIKeys,
		MaxWorkspaceApiKeys:           req.MaxWorkspaceAPIKeys,
		ID:                            id,
		SetMaxFileVersions:            req.MaxFileVersions.Set,
		MaxFileVersions:               nullableInt64Value(req.MaxFileVersions.Value),
		SetVersionRetentionSeconds:    req.VersionRetentionSeconds.Set,
		VersionRetentionSeconds:       nullableInt64Value(req.VersionRetentionSeconds.Value),
	})
	if err != nil {
		return PlanResult{}, err
	}
	return planResult(plan), nil
}

func rejectLegacyRetentionRequest(req CreatePlanRequest) error {
	if !req.legacyVersionRetentionDays {
		return nil
	}
	return &PlanValidationError{
		Field: "version_retention_days",
		Rule:  "is no longer supported; use version_retention_seconds",
	}
}

func defaultRetentionValue(value int64) *int64 {
	return &value
}

func validatePlanRetention(field string, value *int64, maximum int64) error {
	if value == nil {
		return nil
	}
	if *value < 1 || *value > maximum {
		return &PlanValidationError{Field: field, Rule: fmt.Sprintf("must be between 1 and %d", maximum)}
	}
	return nil
}

func validateVersionRetentionSeconds(field string, value *int64) error {
	if value == nil || *value < minVersionRetentionSeconds || *value > maxVersionRetentionSeconds {
		return &PlanValidationError{
			Field: field,
			Rule:  fmt.Sprintf("must be between %d and %d", minVersionRetentionSeconds, maxVersionRetentionSeconds),
		}
	}
	return nil
}

func nullableInt64Value(value *int64) sql.NullInt64 {
	if value == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *value, Valid: true}
}

func planResult(plan sqlc.Plan) PlanResult {
	return PlanResult{
		ID:                            plan.ID,
		Name:                          plan.Name,
		MaxTotalStorageBytes:          plan.MaxTotalStorageBytes,
		MaxFileSizeBytes:              plan.MaxFileSizeBytes,
		MaxFiles:                      plan.MaxFiles,
		MaxFilesSentPerDay:            plan.MaxFilesSentPerDay,
		MaxSharesPerDay:               plan.MaxSharesPerDay,
		CreatedAt:                     plan.CreatedAt,
		MaxFilesWorkspace:             plan.MaxFilesWorkspace,
		MaxUserWorkspaces:             plan.MaxUserWorkspaces,
		MaxTotalStorageBytesWorkspace: plan.MaxTotalStorageBytesWorkspace,
		MaxUsersWorkspace:             plan.MaxUsersWorkspace,
		MaxWorkspaceFolders:           plan.MaxWorkspaceFolders,
		MaxPrivateAPIKeys:             plan.MaxPrivateApiKeys,
		MaxWorkspaceAPIKeys:           plan.MaxWorkspaceApiKeys,
		MaxFileVersions:               nullableInt64Ptr(plan.MaxFileVersions),
		VersionRetentionSeconds:       plan.VersionRetentionSeconds,
	}
}

func nullableInt64Ptr(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	result := value.Int64
	return &result
}

func (s *adminService) CapacitySummary(ctx context.Context) (sqlc.ServerCapacitySummaryRow, error) {
	return s.repository.Queries().ServerCapacitySummary(ctx)
}

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

const (
	RetentionSourcePlan      = "plan"
	RetentionSourceWorkspace = "workspace"
	RetentionSourceFile      = "file"
	RetentionSourceUnlimited = "unlimited"
)

type WorkspaceRetentionUpdateRequest struct {
	MaxFileVersions         OptionalNullableInt64 `json:"max_file_versions"`
	VersionRetentionSeconds OptionalNullableInt64 `json:"version_retention_seconds"`
}

type WorkspaceRetentionResult struct {
	WorkspaceID                             uuid.UUID  `json:"workspace_id"`
	MaxFileVersions                         *int64     `json:"max_file_versions" extensions:"x-nullable"`
	MaxFileVersionsSource                   string     `json:"max_file_versions_source"`
	VersionRetentionSeconds                 int64      `json:"version_retention_seconds"`
	VersionRetentionSecondsSource           string     `json:"version_retention_seconds_source"`
	MaxFileVersionsOverride                 *int64     `json:"max_file_versions_override" extensions:"x-nullable"`
	VersionRetentionSecondsOverride         *int64     `json:"version_retention_seconds_override" extensions:"x-nullable"`
	PlanMaxFileVersions                     *int64     `json:"plan_max_file_versions" extensions:"x-nullable"`
	PlanVersionRetentionSeconds             int64      `json:"plan_version_retention_seconds"`
	MaxFileVersionsOverrideEligible         bool       `json:"max_file_versions_override_eligible"`
	VersionRetentionSecondsOverrideEligible bool       `json:"version_retention_seconds_override_eligible"`
	NextEvaluation                          string     `json:"next_evaluation"`
	UpdatedBy                               *uuid.UUID `json:"updated_by" extensions:"x-nullable"`
	UpdatedAt                               *string    `json:"updated_at" extensions:"x-nullable"`
}

type WorkspaceRetentionService interface {
	GetWorkspaceRetention(ctx context.Context, workspaceID, callerID uuid.UUID) (*WorkspaceRetentionResult, error)
	UpdateWorkspaceRetention(ctx context.Context, workspaceID, callerID uuid.UUID, req WorkspaceRetentionUpdateRequest) (*WorkspaceRetentionResult, error)
}

type workspaceRetentionService struct {
	log     *zap.SugaredLogger
	queries sqlc.Querier
	repo    repo.Repository
}

func NewWorkspaceRetentionService(log *zap.SugaredLogger, queries sqlc.Querier, repository repo.Repository) WorkspaceRetentionService {
	return &workspaceRetentionService{log: log, queries: queries, repo: repository}
}

func (s *workspaceRetentionService) GetWorkspaceRetention(ctx context.Context, workspaceID, callerID uuid.UUID) (*WorkspaceRetentionResult, error) {
	if err := requireWorkspaceRetentionAdmin(ctx, s.queries, workspaceID, callerID); err != nil {
		return nil, err
	}
	policy, err := s.queries.GetWorkspaceRetentionPolicy(ctx, workspaceID)
	if err != nil {
		return nil, retentionStorageError(err)
	}
	return workspaceRetentionResult(workspaceID, policy), nil
}

func (s *workspaceRetentionService) UpdateWorkspaceRetention(ctx context.Context, workspaceID, callerID uuid.UUID, req WorkspaceRetentionUpdateRequest) (*WorkspaceRetentionResult, error) {
	if s.repo == nil {
		return nil, fmt.Errorf("updating workspace retention requires repository transaction support")
	}
	tx, err := s.repo.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txq := s.repo.Queries().WithTx(tx)
	if _, err := txq.LockWorkspace(ctx, workspaceID); err != nil {
		return nil, retentionStorageError(err)
	}
	if err := requireWorkspaceRetentionAdmin(ctx, txq, workspaceID, callerID); err != nil {
		return nil, err
	}
	workspace, err := txq.GetWorkspaceById(ctx, workspaceID)
	if err != nil {
		return nil, retentionStorageError(err)
	}
	if _, err := txq.LockUserForUpdate(ctx, workspace.OwnerID); err != nil {
		return nil, retentionStorageError(err)
	}
	owner, err := txq.GetUserById(ctx, workspace.OwnerID)
	if err != nil {
		return nil, retentionStorageError(err)
	}
	plan := sqlc.Plan{}
	if owner.PlanID.Valid {
		plan, err = txq.LockPlanForShare(ctx, owner.PlanID.UUID)
		if err != nil {
			return nil, retentionStorageError(err)
		}
	}
	policy, err := txq.GetWorkspaceRetentionPolicy(ctx, workspaceID)
	if err != nil {
		return nil, retentionStorageError(err)
	}

	maxFileVersions := nullableInt64Ptr(policy.MaxFileVersions)
	if req.MaxFileVersions.Set {
		maxFileVersions = req.MaxFileVersions.Value
		if err := validateWorkspaceRetention("max_file_versions", maxFileVersions, plan.MaxFileVersions); err != nil {
			return nil, err
		}
	}
	versionRetentionSeconds := nullableInt64Ptr(policy.VersionRetentionSeconds)
	if req.VersionRetentionSeconds.Set {
		versionRetentionSeconds = req.VersionRetentionSeconds.Value
		planSeconds := sql.NullInt64{Int64: defaultVersionRetentionSeconds}
		if owner.PlanID.Valid {
			planSeconds = sql.NullInt64{Int64: plan.VersionRetentionSeconds, Valid: true}
		}
		if err := validateWorkspaceRetentionSeconds("version_retention_seconds", versionRetentionSeconds, planSeconds); err != nil {
			return nil, err
		}
	}
	if !req.MaxFileVersions.Set && !req.VersionRetentionSeconds.Set {
		result := workspaceRetentionResult(workspaceID, policy)
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		committed = true
		return result, nil
	}
	if err := txq.UpdateWorkspaceRetention(ctx, sqlc.UpdateWorkspaceRetentionParams{
		ID:                      workspaceID,
		MaxFileVersions:         nullableInt64Value(maxFileVersions),
		VersionRetentionSeconds: nullableInt64Value(versionRetentionSeconds),
		RetentionUpdatedBy:      uuid.NullUUID{UUID: callerID, Valid: true},
	}); err != nil {
		return nil, err
	}
	policy, err = txq.GetWorkspaceRetentionPolicy(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	result := workspaceRetentionResult(workspaceID, policy)
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	logger.FromContext(ctx).Infow(
		"workspace retention updated",
		"workspace_id", workspaceID,
		"caller_id", callerID,
		"max_file_versions_set", req.MaxFileVersions.Set,
		"version_retention_seconds_set", req.VersionRetentionSeconds.Set,
	)
	return result, nil
}

func requireWorkspaceRetentionAdmin(ctx context.Context, queries sqlc.Querier, workspaceID, callerID uuid.UUID) error {
	role, err := queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWsForbidden
		}
		return err
	}
	if !wsCanAdmin(role) {
		return ErrWsForbidden
	}
	return nil
}

func validateWorkspaceRetention(field string, value *int64, planValue sql.NullInt64) error {
	if value == nil {
		return nil
	}
	if !planValue.Valid {
		return &PlanValidationError{Field: field, Rule: "cannot be overridden while the plan value is unlimited"}
	}
	if *value < 1 || *value > planValue.Int64 {
		return &PlanValidationError{Field: field, Rule: fmt.Sprintf("must be between 1 and %d", planValue.Int64)}
	}
	return nil
}

func validateWorkspaceRetentionSeconds(field string, value *int64, planValue sql.NullInt64) error {
	if value == nil {
		return nil
	}
	if err := validateVersionRetentionSeconds(field, value); err != nil {
		return err
	}
	planSeconds := defaultVersionRetentionSeconds
	if planValue.Valid {
		planSeconds = planValue.Int64
	}
	if *value > planSeconds {
		return &PlanValidationError{
			Field: field,
			Rule:  fmt.Sprintf("must be between %d and %d", minVersionRetentionSeconds, planSeconds),
		}
	}
	return nil
}

func workspaceRetentionResult(workspaceID uuid.UUID, policy sqlc.GetWorkspaceRetentionPolicyRow) *WorkspaceRetentionResult {
	planVersionRetentionSeconds := defaultVersionRetentionSeconds
	if policy.PlanVersionRetentionSeconds.Valid {
		planVersionRetentionSeconds = policy.PlanVersionRetentionSeconds.Int64
	}
	result := &WorkspaceRetentionResult{
		WorkspaceID:                             workspaceID,
		MaxFileVersionsSource:                   RetentionSourceUnlimited,
		VersionRetentionSeconds:                 planVersionRetentionSeconds,
		VersionRetentionSecondsSource:           RetentionSourcePlan,
		MaxFileVersionsOverride:                 nullableInt64Ptr(policy.MaxFileVersions),
		VersionRetentionSecondsOverride:         nullableInt64Ptr(policy.VersionRetentionSeconds),
		PlanMaxFileVersions:                     nullableInt64Ptr(policy.PlanMaxFileVersions),
		PlanVersionRetentionSeconds:             planVersionRetentionSeconds,
		MaxFileVersionsOverrideEligible:         policy.PlanMaxFileVersions.Valid,
		VersionRetentionSecondsOverrideEligible: true,
		NextEvaluation:                          "deferred",
		UpdatedBy:                               nullableUUIDPtr(policy.RetentionUpdatedBy),
	}
	if policy.PlanMaxFileVersions.Valid {
		result.MaxFileVersions = nullableInt64Ptr(policy.PlanMaxFileVersions)
		result.MaxFileVersionsSource = RetentionSourcePlan
		if policy.MaxFileVersions.Valid && policy.MaxFileVersions.Int64 <= policy.PlanMaxFileVersions.Int64 {
			result.MaxFileVersions = nullableInt64Ptr(policy.MaxFileVersions)
			result.MaxFileVersionsSource = RetentionSourceWorkspace
		}
	}
	if policy.VersionRetentionSeconds.Valid && policy.VersionRetentionSeconds.Int64 <= planVersionRetentionSeconds {
		result.VersionRetentionSeconds = policy.VersionRetentionSeconds.Int64
		result.VersionRetentionSecondsSource = RetentionSourceWorkspace
	}
	if policy.RetentionUpdatedAt.Valid {
		formatted := policy.RetentionUpdatedAt.Time.UTC().Format(time.RFC3339)
		result.UpdatedAt = &formatted
	}
	return result
}

func nullableUUIDPtr(value uuid.NullUUID) *uuid.UUID {
	if !value.Valid {
		return nil
	}
	result := value.UUID
	return &result
}

func retentionStorageError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrWsForbidden
	}
	return err
}

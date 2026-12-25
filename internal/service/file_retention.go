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

type FileRetentionUpdateRequest struct {
	VersionRetentionSeconds OptionalNullableInt64 `json:"version_retention_seconds"`
}

type PersonalFileRetentionResult struct {
	FileID                          int32      `json:"file_id"`
	VersionRetentionSeconds         int64      `json:"version_retention_seconds"`
	VersionRetentionSecondsSource   string     `json:"version_retention_seconds_source"`
	VersionRetentionSecondsOverride *int64     `json:"version_retention_seconds_override" extensions:"x-nullable"`
	PlanVersionRetentionSeconds     int64      `json:"plan_version_retention_seconds"`
	NextEvaluation                  string     `json:"next_evaluation"`
	UpdatedBy                       *uuid.UUID `json:"updated_by" extensions:"x-nullable"`
	UpdatedAt                       *string    `json:"updated_at" extensions:"x-nullable"`
}

type WorkspaceFileRetentionResult struct {
	WorkspaceID                      uuid.UUID  `json:"workspace_id"`
	FileID                           uuid.UUID  `json:"file_id"`
	VersionRetentionSeconds          int64      `json:"version_retention_seconds"`
	VersionRetentionSecondsSource    string     `json:"version_retention_seconds_source"`
	VersionRetentionSecondsOverride  *int64     `json:"version_retention_seconds_override" extensions:"x-nullable"`
	PlanVersionRetentionSeconds      int64      `json:"plan_version_retention_seconds"`
	WorkspaceVersionRetentionSeconds int64      `json:"workspace_version_retention_seconds"`
	NextEvaluation                   string     `json:"next_evaluation"`
	UpdatedBy                        *uuid.UUID `json:"updated_by" extensions:"x-nullable"`
	UpdatedAt                        *string    `json:"updated_at" extensions:"x-nullable"`
}

type FileRetentionService interface {
	GetPersonalFileRetention(ctx context.Context, fileID int32, callerID uuid.UUID) (*PersonalFileRetentionResult, error)
	UpdatePersonalFileRetention(ctx context.Context, fileID int32, callerID uuid.UUID, req FileRetentionUpdateRequest) (*PersonalFileRetentionResult, error)
	GetWorkspaceFileRetention(ctx context.Context, workspaceID, fileID, callerID uuid.UUID) (*WorkspaceFileRetentionResult, error)
	UpdateWorkspaceFileRetention(ctx context.Context, workspaceID, fileID, callerID uuid.UUID, req FileRetentionUpdateRequest) (*WorkspaceFileRetentionResult, error)
}

type fileRetentionService struct {
	queries sqlc.Querier
	repo    repo.Repository
}

func NewFileRetentionService(_ *zap.SugaredLogger, queries sqlc.Querier, repository repo.Repository) FileRetentionService {
	return &fileRetentionService{queries: queries, repo: repository}
}

func (s *fileRetentionService) GetPersonalFileRetention(ctx context.Context, fileID int32, callerID uuid.UUID) (*PersonalFileRetentionResult, error) {
	policy, err := s.queries.GetPersonalFileRetentionPolicy(ctx, fileID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAccessDenied
		}
		return nil, err
	}
	if policy.OwnerID != callerID {
		return nil, ErrAccessDenied
	}
	return personalFileRetentionResult(fileID, policy), nil
}

func (s *fileRetentionService) UpdatePersonalFileRetention(
	ctx context.Context,
	fileID int32,
	callerID uuid.UUID,
	req FileRetentionUpdateRequest,
) (*PersonalFileRetentionResult, error) {
	if !req.VersionRetentionSeconds.Set {
		return s.GetPersonalFileRetention(ctx, fileID, callerID)
	}
	if req.VersionRetentionSeconds.Value != nil {
		if err := validateVersionRetentionSeconds("version_retention_seconds", req.VersionRetentionSeconds.Value); err != nil {
			return nil, err
		}
	}
	if s.repo == nil {
		return nil, fmt.Errorf("updating file retention requires repository transaction support")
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
	current, err := txq.GetPersonalFileRetentionPolicy(ctx, fileID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAccessDenied
		}
		return nil, err
	}
	if current.OwnerID != callerID {
		return nil, ErrAccessDenied
	}
	if _, err := txq.LockUserForUpdate(ctx, current.OwnerID); err != nil {
		return nil, err
	}
	user, err := txq.GetUserById(ctx, current.OwnerID)
	if err != nil {
		return nil, err
	}
	if user.PlanID.Valid {
		if _, err := txq.LockPlanForShare(ctx, user.PlanID.UUID); err != nil {
			return nil, err
		}
	}
	owner, err := txq.LockPersonalFileForRetention(ctx, fileID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAccessDenied
		}
		return nil, err
	}
	if owner.OwnerID != callerID {
		return nil, ErrAccessDenied
	}
	if _, err := txq.UpdatePersonalFileRetention(ctx, sqlc.UpdatePersonalFileRetentionParams{
		FileID:                  fileID,
		VersionRetentionSeconds: nullableInt64Value(req.VersionRetentionSeconds.Value),
		RetentionUpdatedBy:      uuid.NullUUID{UUID: callerID, Valid: true},
	}); err != nil {
		return nil, err
	}
	policy, err := txq.GetPersonalFileRetentionPolicy(ctx, fileID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	result := personalFileRetentionResult(fileID, policy)
	logRetentionChange(ctx, "personal file retention updated", "file_id", fileID, "caller_id", callerID, "version_retention_seconds", result.VersionRetentionSeconds)
	return result, nil
}

func (s *fileRetentionService) GetWorkspaceFileRetention(
	ctx context.Context,
	workspaceID, fileID, callerID uuid.UUID,
) (*WorkspaceFileRetentionResult, error) {
	if err := requireWorkspaceRetentionAdmin(ctx, s.queries, workspaceID, callerID); err != nil {
		return nil, err
	}
	policy, err := s.queries.GetWorkspaceFileRetentionPolicy(ctx, sqlc.GetWorkspaceFileRetentionPolicyParams{
		FileID: fileID, WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsFileNotFound
		}
		return nil, err
	}
	return workspaceFileRetentionResult(workspaceID, fileID, policy), nil
}

func (s *fileRetentionService) UpdateWorkspaceFileRetention(
	ctx context.Context,
	workspaceID, fileID, callerID uuid.UUID,
	req FileRetentionUpdateRequest,
) (*WorkspaceFileRetentionResult, error) {
	if !req.VersionRetentionSeconds.Set {
		return s.GetWorkspaceFileRetention(ctx, workspaceID, fileID, callerID)
	}
	if req.VersionRetentionSeconds.Value != nil {
		if err := validateVersionRetentionSeconds("version_retention_seconds", req.VersionRetentionSeconds.Value); err != nil {
			return nil, err
		}
	}
	if s.repo == nil {
		return nil, fmt.Errorf("updating workspace file retention requires repository transaction support")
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
		return nil, err
	}
	user, err := txq.GetUserById(ctx, workspace.OwnerID)
	if err != nil {
		return nil, err
	}
	if user.PlanID.Valid {
		if _, err := txq.LockPlanForShare(ctx, user.PlanID.UUID); err != nil {
			return nil, err
		}
	}
	if _, err := txq.LockWorkspaceFileForRetention(ctx, sqlc.LockWorkspaceFileForRetentionParams{
		FileID: fileID, WorkspaceID: workspaceID,
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsFileNotFound
		}
		return nil, err
	}
	rows, err := txq.UpdateWorkspaceFileRetention(ctx, sqlc.UpdateWorkspaceFileRetentionParams{
		FileID: fileID, WorkspaceID: workspaceID,
		VersionRetentionSeconds: nullableInt64Value(req.VersionRetentionSeconds.Value),
		RetentionUpdatedBy:      uuid.NullUUID{UUID: callerID, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	if rows != 1 {
		return nil, ErrWsFileNotFound
	}
	policy, err := txq.GetWorkspaceFileRetentionPolicy(ctx, sqlc.GetWorkspaceFileRetentionPolicyParams{
		FileID: fileID, WorkspaceID: workspaceID,
	})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = true
	result := workspaceFileRetentionResult(workspaceID, fileID, policy)
	logRetentionChange(ctx, "workspace file retention updated", "workspace_id", workspaceID, "file_id", fileID, "caller_id", callerID, "version_retention_seconds", result.VersionRetentionSeconds)
	return result, nil
}

func personalFileRetentionResult(fileID int32, policy sqlc.GetPersonalFileRetentionPolicyRow) *PersonalFileRetentionResult {
	planSeconds := effectivePlanRetentionSeconds(policy.PlanVersionRetentionSeconds)
	result := &PersonalFileRetentionResult{
		FileID:                          fileID,
		VersionRetentionSeconds:         planSeconds,
		VersionRetentionSecondsSource:   RetentionSourcePlan,
		VersionRetentionSecondsOverride: nullableInt64Ptr(policy.VersionRetentionSeconds),
		PlanVersionRetentionSeconds:     planSeconds,
		NextEvaluation:                  "deferred",
		UpdatedBy:                       nullableUUIDPtr(policy.RetentionUpdatedBy),
	}
	if policy.VersionRetentionSeconds.Valid {
		result.VersionRetentionSeconds = policy.VersionRetentionSeconds.Int64
		result.VersionRetentionSecondsSource = RetentionSourceFile
	}
	formatRetentionUpdatedAt(policy.RetentionUpdatedAt, &result.UpdatedAt)
	return result
}

func workspaceFileRetentionResult(
	workspaceID, fileID uuid.UUID,
	policy sqlc.GetWorkspaceFileRetentionPolicyRow,
) *WorkspaceFileRetentionResult {
	planSeconds := effectivePlanRetentionSeconds(policy.PlanVersionRetentionSeconds)
	workspaceSeconds := effectiveWorkspaceRetentionSeconds(planSeconds, policy.WorkspaceVersionRetentionSeconds)
	result := &WorkspaceFileRetentionResult{
		WorkspaceID:                      workspaceID,
		FileID:                           fileID,
		VersionRetentionSeconds:          workspaceSeconds,
		VersionRetentionSecondsSource:    RetentionSourcePlan,
		VersionRetentionSecondsOverride:  nullableInt64Ptr(policy.VersionRetentionSeconds),
		PlanVersionRetentionSeconds:      planSeconds,
		WorkspaceVersionRetentionSeconds: workspaceSeconds,
		NextEvaluation:                   "deferred",
		UpdatedBy:                        nullableUUIDPtr(policy.RetentionUpdatedBy),
	}
	if workspaceSeconds != planSeconds {
		result.VersionRetentionSecondsSource = RetentionSourceWorkspace
	}
	if policy.VersionRetentionSeconds.Valid {
		result.VersionRetentionSeconds = policy.VersionRetentionSeconds.Int64
		result.VersionRetentionSecondsSource = RetentionSourceFile
	}
	formatRetentionUpdatedAt(policy.RetentionUpdatedAt, &result.UpdatedAt)
	return result
}

func effectivePlanRetentionSeconds(planSeconds sql.NullInt64) int64 {
	if planSeconds.Valid {
		return planSeconds.Int64
	}
	return defaultVersionRetentionSeconds
}

func effectiveWorkspaceRetentionSeconds(planSeconds int64, workspaceSeconds sql.NullInt64) int64 {
	if workspaceSeconds.Valid && workspaceSeconds.Int64 <= planSeconds {
		return workspaceSeconds.Int64
	}
	return planSeconds
}

func formatRetentionUpdatedAt(value sql.NullTime, target **string) {
	if value.Valid {
		formatted := value.Time.UTC().Format(time.RFC3339)
		*target = &formatted
	}
}

func logRetentionChange(ctx context.Context, message string, fields ...any) {
	logger.FromContext(ctx).Infow(message, fields...)
}

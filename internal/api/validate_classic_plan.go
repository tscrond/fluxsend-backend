package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
	"github.com/tscrond/fluxsend-backend/internal/service"
	"github.com/tscrond/fluxsend-backend/internal/userdata"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

var ErrFileLimitExceeded = errors.New("file limit exceeded")
var ErrStorageQuotaExceeded = errors.New("storage quota exceeded")
var ErrDailyUploadLimitExceeded = errors.New("daily upload limit exceeded")
var ErrDailyShareLimitExceeded = errors.New("daily share limit exceeded")

func (s *CoreHandlers) validateClassicUploadPlan(ctx context.Context, userUUID uuid.UUID, userPlan userdata.UserPlan, fileName string, pendingSize int64) (exceedInfo map[string]any, err error) {
	log := logger.FromContext(ctx)
	quota, err := s.repository.Queries().CheckUploadQuotaIncoming(ctx, sqlc.CheckUploadQuotaIncomingParams{
		ID:       userUUID,
		Size:     pendingSize,
		FileName: fileName,
	})
	if err != nil {
		log.Errorw("DB error checking upload quota", "user", userUUID, "plan", userPlan.PlanName, "error", err)
		return nil, err
	}
	if quota.StorageExceeded {
		return nil, service.PersonalUploadQuotaError(ctx, s.repository.Queries(), userUUID, quota, pendingSize, nil)
	}

	switch errType := s.checkForClassicPlanErrorType(quota); errType {
	case ErrFileLimitExceeded:
		s.recordQuotaRejection(errType)
		log.Warnw("plan limit exceeded: max_files", "user", userUUID, "plan", userPlan.PlanName, "limit", userPlan.MaxFiles)
		return map[string]any{
			"msg":       "You have reached the maximum number of files for your plan",
			"max_files": userPlan.MaxFiles,
		}, errType
	case ErrStorageQuotaExceeded:
		s.recordQuotaRejection(errType)
		log.Warnw("plan limit exceeded: max_total_storage_bytes", "user", userUUID, "plan", userPlan.PlanName, "limit", userPlan.MaxTotalStorageBytes)
		return map[string]any{
			"msg":                     "You have reached the maximum storage quota for your plan",
			"max_total_storage_bytes": userPlan.MaxTotalStorageBytes,
			"current_bytes":           quota.CurrentBytes,
			"history_bytes":           quota.HistoryBytes,
			"total_bytes":             quota.TotalBytes,
			"incoming_bytes":          pendingSize,
		}, errType
	case ErrDailyUploadLimitExceeded:
		s.recordQuotaRejection(errType)
		log.Warnw("plan limit exceeded: max_files_sent_per_day", "user", userUUID, "plan", userPlan.PlanName, "limit", userPlan.MaxFilesSentPerDay)
		return map[string]any{
			"msg":               "You have reached the maximum number of daily uploads for your plan",
			"max_files_per_day": userPlan.MaxFilesSentPerDay,
		}, errType
	}
	return nil, nil
}

func shareLimitExceededInfo(userPlan userdata.UserPlan) map[string]any {
	return map[string]any{
		"msg":                "You have reached the maximum number of daily shares for your plan",
		"max_shares_per_day": userPlan.MaxSharesPerDay,
	}
}

func (s *CoreHandlers) validateClassicSharePlan(ctx context.Context, ownerID uuid.UUID, userPlan userdata.UserPlan, requested int64) (exceedInfo map[string]any, err error) {
	log := logger.FromContext(ctx)
	sharesExceeded, err := s.repository.Queries().CheckShareQuotaIncoming(ctx, sqlc.CheckShareQuotaIncomingParams{
		ID:        ownerID,
		Requested: requested,
	})
	if err != nil {
		log.Errorw("DB error checking share quota", "user", ownerID, "plan", userPlan.PlanName, "error", err)
		return nil, err
	}

	if sharesExceeded {
		s.recordQuotaRejection(ErrDailyShareLimitExceeded)
		log.Warnw("plan limit exceeded: max_shares_per_day", "user", ownerID, "plan", userPlan.PlanName, "limit", userPlan.MaxSharesPerDay)
		return shareLimitExceededInfo(userPlan), ErrDailyShareLimitExceeded
	}
	return nil, nil
}

func (s *CoreHandlers) checkForClassicPlanErrorType(quota sqlc.CheckUploadQuotaIncomingRow) error {
	switch {
	case quota.FilesExceeded:
		return ErrFileLimitExceeded
	case quota.StorageExceeded:
		return ErrStorageQuotaExceeded
	case quota.DailyExceeded:
		return ErrDailyUploadLimitExceeded
	}
	return nil
}

func writeServiceQuotaResponse(w http.ResponseWriter, err error) bool {
	if writeStorageQuotaResponse(w, err) {
		return true
	}

	var msg string
	switch {
	case errors.Is(err, service.ErrFileQuotaExceeded):
		msg = "You have reached the maximum number of files for your plan"
	case errors.Is(err, service.ErrStorageQuotaExceeded):
		msg = "You have reached the maximum storage quota for your plan"
	case errors.Is(err, service.ErrDailyUploadQuotaExceeded):
		msg = "You have reached the maximum number of daily uploads for your plan"
	case errors.Is(err, service.ErrWorkspaceFileQuotaExceeded):
		msg = "This workspace has reached the maximum number of files for your plan"
	case errors.Is(err, service.ErrWorkspaceStorageQuotaExceeded):
		msg = "This workspace has reached the maximum storage quota for your plan"
	case errors.Is(err, service.ErrWorkspaceMemberQuotaExceeded):
		msg = "This workspace has reached the maximum number of members for your plan"
	case errors.Is(err, service.ErrWorkspaceCountQuotaExceeded):
		msg = "You have reached the maximum number of workspaces for your plan"
	default:
		return false
	}
	pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", map[string]any{"msg": msg})
	return true
}

func writeStorageQuotaResponse(w http.ResponseWriter, err error) bool {
	var storageQuotaErr *service.StorageQuotaError
	if !errors.As(err, &storageQuotaErr) {
		return false
	}
	pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "storage_quota_exceeded", storageQuotaErr.Details)
	return true
}

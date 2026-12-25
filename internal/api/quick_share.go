package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/service"
	"github.com/tscrond/fluxsend-backend/pkg"
)

// quickShare creates a short-lived public share for a personal file.
// @Summary Create quick share
// @Description Creates a public share token for a personal file.
// @Tags Sharing
// @Accept json
// @Produce json
// @Param request body QuickShareRequest true "Quick share request"
// @Success 200 {object} APIResponse[service.QuickShareResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Router /api/files/quick_share [post]
func (s *CoreHandlers) quickShare(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "bad_request")
		return
	}

	authUserWithPlan, ok := parseAuthorizedUserWithPlan(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	authUser := &authUserWithPlan.AuthorizedUserInfo
	userUUID, err := uuid.Parse(authUser.UserID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusForbidden, "authorization_failed", "")
		return
	}

	var req QuickShareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_json")
		return
	}
	var pinnedVersionID *uuid.UUID
	if req.VersionID != "" {
		versionID, err := uuid.Parse(req.VersionID)
		if err != nil {
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_version_id")
			return
		}
		pinnedVersionID = &versionID
	}
	if req.Object == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "object is required")
		return
	}

	if exceedInfo, err := s.validateClassicSharePlan(r.Context(), userUUID, authUserWithPlan.UserPlan, 1); err != nil {
		if errors.Is(err, ErrDailyShareLimitExceeded) {
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", exceedInfo)
		} else {
			log.Errorw("share quota check failed", "user", authUser.Email, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		}
		return
	}

	result, err := s.shares.QuickShare(r.Context(), authUser.Email, userUUID, req.Object, req.Duration, req.Password, pinnedVersionID)
	if err != nil {
		if errors.Is(err, service.ErrShareQuotaExceeded) {
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", shareLimitExceededInfo(authUserWithPlan.UserPlan))
			return
		}
		if errors.Is(err, service.ErrFileVersionNotFound) {
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "file_version_not_found")
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "file_not_found")
			return
		}
		if errors.Is(err, service.ErrPasswordTooLong) {
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "password_too_long")
			return
		}
		log.Errorw("quickShare error", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	s.metrics.RecordShareCreated("quick")

	pkg.WriteJSONResponse(w, http.StatusOK, "", result)
}

// getUnseenReceivedCount returns the number of unseen received shares.
// @Summary Count unseen received files
// @Description Returns how many received shares have not yet been marked as seen.
// @Tags Sharing
// @Produce json
// @Success 200 {object} APIResponse[UnseenSharesResponseData]
// @Failure 401 {object} ErrorResponse
// @Router /api/files/received/unseen_count [get]
func (s *CoreHandlers) getUnseenReceivedCount(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "bad_request")
		return
	}

	authUser, _, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}

	count, err := s.shares.CountUnseen(r.Context(), authUser.Email)
	if err != nil {
		log.Errorw("error counting unseen shares", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}

	pkg.WriteJSONResponse(w, http.StatusOK, "", map[string]any{
		"count": count,
	})
}

// markReceivedSeen marks a received share token as seen.
// @Summary Mark received share as seen
// @Description Marks a received share as seen by token.
// @Tags Sharing
// @Accept json
// @Produce json
// @Param request body MarkSeenRequest true "Mark seen request"
// @Success 200 {object} APIResponse[string]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Router /api/files/received/mark_seen [post]
func (s *CoreHandlers) markReceivedSeen(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "bad_request")
		return
	}

	authUser, _, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}

	var req MarkSeenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_json")
		return
	}
	if req.SharingToken == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "sharing_token is required")
		return
	}

	if err := s.shares.MarkSeen(r.Context(), authUser.Email, req.SharingToken); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "share_not_found")
			return
		}
		log.Errorw("error marking share seen", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}

	log.Infow("share marked seen", "token", req.SharingToken)
	pkg.WriteJSONResponse(w, http.StatusOK, "", "ok")
}

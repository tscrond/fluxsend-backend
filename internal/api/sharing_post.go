package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/service"
	"github.com/tscrond/fluxsend-backend/pkg"
)

// shareWith creates one or more shares for the supplied files.
// @Summary Share files
// @Description Shares one or more personal files with another user, optionally emailing the recipient.
// @Tags Sharing
// @Accept json
// @Produce json
// @Param request body ShareRequest true "Share request"
// @Success 200 {object} APIResponse[ShareResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Router /api/files/share [post]
func (s *CoreHandlers) shareWith(w http.ResponseWriter, r *http.Request) {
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

	var req ShareRequest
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
		if len(req.Objects) != 1 {
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "pinned_version_requires_single_file")
			return
		}
		pinnedVersionID = &versionID
	}

	if exceedInfo, err := s.validateClassicSharePlan(r.Context(), userUUID, authUserWithPlan.UserPlan, int64(len(req.Objects))); err != nil {
		if errors.Is(err, ErrDailyShareLimitExceeded) {
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", exceedInfo)
		} else {
			log.Errorw("share quota check failed", "user", authUser.Email, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		}
		return
	}

	shares, notificationStatus, err := s.shares.ShareWith(r.Context(), authUser.Email, userUUID, req.Email, req.Objects, req.Duration, req.Password, req.SendEmail, pinnedVersionID)
	if err != nil {
		if errors.Is(err, service.ErrShareQuotaExceeded) {
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", shareLimitExceededInfo(authUserWithPlan.UserPlan))
			return
		}
		if errors.Is(err, service.ErrPasswordTooLong) {
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "password_too_long")
			return
		}
		if errors.Is(err, service.ErrFileVersionNotFound) {
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "file_version_not_found")
			return
		}
		if errors.Is(err, service.ErrPinnedShareRequiresSingleFile) {
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "pinned_version_requires_single_file")
			return
		}
		log.Errorw("shareWith error", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "sharing_error")
		return
	}
	s.recordShareCreatedN("email", len(shares))

	pkg.WriteJSONResponse(w, http.StatusOK, "", map[string]any{
		"sharing_info":        shares,
		"notification_status": notificationStatus,
	})
}

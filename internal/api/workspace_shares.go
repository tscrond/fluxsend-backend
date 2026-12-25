package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/service"
	"github.com/tscrond/fluxsend-backend/pkg"
)

// createWorkspaceShare creates a public or recipient-bound workspace file share.
// @Summary Create workspace share
// @Description Creates a current-version or pinned workspace file share and charges it to the workspace owner's daily share quota.
// @Tags Workspace Sharing
// @Accept json
// @Produce json
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param request body WorkspaceShareCreateRequest true "Workspace share request"
// @Success 201 {object} APIResponse[service.WorkspaceShareResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/shares [post]
func (s *CoreHandlers) createWorkspaceShare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	authUser, ok := parseAuthorizedUserWithPlan(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	actorID, err := uuid.Parse(authUser.UserID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspace_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}
	fileID, err := uuid.Parse(chi.URLParam(r, "file_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_file_id")
		return
	}
	var body WorkspaceShareCreateRequest
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_json")
		return
	}
	if strings.TrimSpace(body.Duration) == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "duration_required")
		return
	}
	duration, err := pkg.CustomParseDuration(body.Duration)
	if err != nil || duration <= 0 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_duration")
		return
	}
	var pinnedVersionID *uuid.UUID
	if body.VersionID != "" {
		versionID, err := uuid.Parse(body.VersionID)
		if err != nil {
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_version_id")
			return
		}
		pinnedVersionID = &versionID
	}

	result, err := s.workspaceShares.CreateWorkspaceShare(r.Context(), service.WorkspaceShareCreateInput{
		WorkspaceID:     workspaceID,
		FileID:          fileID,
		ActorID:         actorID,
		ActorEmail:      authUser.Email,
		RecipientEmail:  body.Email,
		Duration:        body.Duration,
		Password:        body.Password,
		PinnedVersionID: pinnedVersionID,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrWsForbidden):
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
		case errors.Is(err, service.ErrWsFileNotFound):
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "workspace_file_not_found")
		case errors.Is(err, service.ErrFileVersionNotFound):
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "file_version_not_found")
		case errors.Is(err, service.ErrWorkspaceShareRecipientMissing):
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "recipient_not_found")
		case errors.Is(err, service.ErrPasswordTooLong):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "password_too_long")
		case errors.Is(err, service.ErrShareQuotaExceeded):
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", shareLimitExceededInfo(authUser.UserPlan))
		default:
			logger.FromContext(r.Context()).Errorw("creating workspace share", "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}
	s.recordShareCreatedN("workspace", 1)
	pkg.WriteJSONResponse(w, http.StatusCreated, "workspace_share_created", result)
}

// listWorkspaceShares lists active workspace shares visible to a permitted member.
// @Summary List workspace shares
// @Description Lists active shares for a workspace when the caller has create/revoke share capability.
// @Tags Workspace Sharing
// @Produce json
// @Param workspace_id path string true "Workspace ID"
// @Success 200 {object} APIResponse[[]service.WorkspaceShareResult]
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/shares [get]
func (s *CoreHandlers) listWorkspaceShares(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, actorID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspace_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}
	shares, err := s.workspaceShares.ListWorkspaceShares(r.Context(), workspaceID, actorID)
	if err != nil {
		if errors.Is(err, service.ErrWsForbidden) {
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
			return
		}
		logger.FromContext(r.Context()).Errorw("listing workspace shares", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "ok", shares)
}

// revokeWorkspaceShare revokes any active share in the caller's workspace.
// @Summary Revoke workspace share
// @Description Revokes a workspace share when the caller has create/revoke share capability in that workspace.
// @Tags Workspace Sharing
// @Param workspace_id path string true "Workspace ID"
// @Param share_id path string true "Workspace share ID"
// @Success 200 {object} APIResponse[service.WorkspaceShareResult]
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/shares/{share_id}/revoke [post]
func (s *CoreHandlers) revokeWorkspaceShare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, actorID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspace_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}
	shareID, err := uuid.Parse(chi.URLParam(r, "share_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_share_id")
		return
	}
	result, err := s.workspaceShares.RevokeWorkspaceShare(r.Context(), workspaceID, shareID, actorID)
	if err != nil {
		if errors.Is(err, service.ErrWorkspaceShareNotFound) {
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "workspace_share_not_found")
			return
		}
		logger.FromContext(r.Context()).Errorw("revoking workspace share", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "workspace_share_revoked", result)
}

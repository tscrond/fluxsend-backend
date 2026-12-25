package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

type WorkspaceMemberSharePermissionResult struct {
	WorkspaceID             uuid.UUID `json:"workspace_id"`
	UserID                  uuid.UUID `json:"user_id"`
	CanShare                bool      `json:"can_share"`
	SharePermissionOverride *bool     `json:"share_permission_override" extensions:"x-nullable"`
}

// changeMemberSharePermission sets or clears a non-owner member's share capability override.
// @Summary Change member share permission
// @Description Sets an explicit share capability override for a non-owner, or clears it by sending null. The owner is always allowed and cannot be overridden.
// @Tags Workspaces
// @Accept json
// @Produce json
// @Param request body WorkspaceMemberSharePermissionRequest true "Member share permission change request"
// @Success 200 {object} APIResponse[WorkspaceMemberSharePermissionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/workspaces/members/share-permission [patch]
func (s *CoreHandlers) changeMemberSharePermission(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, callerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	var body WorkspaceMemberSharePermissionRequest
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_json")
		return
	}
	workspaceID, err := uuid.Parse(body.WorkspaceID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}
	targetUserID, err := uuid.Parse(body.UserID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_user_id")
		return
	}
	if err := s.workspaces.UpdateMemberSharePermission(r.Context(), callerID, workspaceID, targetUserID, body.SharePermission); err != nil {
		switch {
		case errors.Is(err, service.ErrWorkspaceOwnerImmutable):
			pkg.WriteJSONResponse(w, http.StatusConflict, "", "owner_share_permission_immutable")
		case errors.Is(err, service.ErrWsForbidden):
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
		case errors.Is(err, service.ErrWorkspaceShareNotFound):
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "target_member_not_found")
		case errors.Is(err, sql.ErrNoRows):
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "target_member_not_found")
		default:
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}
	canShare, err := s.workspaces.GetWorkspaceSharePermission(r.Context(), workspaceID, targetUserID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "member_share_permission_updated", WorkspaceMemberSharePermissionResult{
		WorkspaceID:             workspaceID,
		UserID:                  targetUserID,
		CanShare:                canShare,
		SharePermissionOverride: body.SharePermission,
	})
}

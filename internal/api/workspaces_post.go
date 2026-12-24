package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/pkg"
)

// createWorkspace creates a new workspace for the current user.
// @Summary Create workspace
// @Description Creates a new workspace using the authenticated user's account.
// @Tags Workspaces
// @Accept json
// @Produce json
// @Param request body WorkspaceCreateRequest true "Workspace create request"
// @Success 200 {object} APIResponse[WorkspaceCreatedResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Router /api/workspaces/create [post]
func (s *CoreHandlers) createWorkspace(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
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
		pkg.WriteJSONResponse(w, http.StatusForbidden, "", "authorization_failed")
		return
	}

	if exceedInfo, err := s.validateWorkspacesPerUserLimit(r.Context(), userUUID); err != nil {
		if errors.Is(err, ErrWorkspacesPerUserLimitExceeded) {
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", exceedInfo)
		} else {
			log.Errorw("workspace count check failed", "user", userUUID, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		}
		return
	}

	var workspaceResponse WorkspaceCreateRequest

	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&workspaceResponse); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_json")
		return
	}

	if workspaceResponse.Name == "" || workspaceResponse.Slug == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "name_and_slug_required")
		return
	}

	if len([]rune(workspaceResponse.Name)) > 64 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "name_too_long")
		return
	}

	if len([]rune(workspaceResponse.Slug)) > 48 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "slug_too_long")
		return
	}

	if err := s.workspaces.CreateWorkspace(
		r.Context(),
		userUUID,
		workspaceResponse.Name,
		workspaceResponse.Slug,
	); err != nil {
		if writeServiceQuotaResponse(w, err) {
			return
		}
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	s.metrics.RecordWorkspaceCreated()

	pkg.WriteJSONResponse(w, http.StatusOK, "workspace_created", map[string]any{
		"workspace": map[string]string{
			"slug": workspaceResponse.Slug,
			"name": workspaceResponse.Name,
		},
	})
}

// createWorkspaceInvite creates a pending workspace invite.
// @Summary Create workspace invite
// @Description Creates a workspace invite for a specific email and role.
// @Tags Workspaces
// @Accept json
// @Produce json
// @Param request body WorkspaceInviteCreateRequest true "Workspace invite request"
// @Success 200 {object} WorkspaceInviteCreatedResponse
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Router /api/workspaces/invites/create [post]
func (s *CoreHandlers) createWorkspaceInvite(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}

	_, userUUID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}

	var req WorkspaceInviteCreateRequest

	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_json")
		return
	}

	if req.Email == "" || (req.Role != "admin" && req.Role != "editor" && req.Role != "viewer") {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "email_and_valid_role_required")
		return
	}

	workspaceID, err := uuid.Parse(req.WorkspaceID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}

	if err := s.checkIfCanSendInvites(r.Context(), userUUID, workspaceID); err != nil {
		if err.Error() == "unauthorized_to_invite" {
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "unauthorized_to_invite")
		} else {
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}

	if exceedInfo, err := s.validateWorkspaceResourceLimits(
		r.Context(),
		workspaceID,
		0,
		workspaceQuotaChecks{members: true},
		uuid.Nil,
		false,
	); err != nil {
		if errors.Is(err, ErrWorkspaceUsersLimitExceeded) {
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", exceedInfo)
		} else {
			log.Errorw("workspace resource quota check failed", "workspace_id", workspaceID, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		}
		return
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "token_generation_failed")
		return
	}
	token := hex.EncodeToString(tokenBytes)

	invite, err := s.workspaces.CreateWorkspaceInvite(r.Context(), workspaceID, req.Email, token, req.Role)
	if err != nil {
		if err.Error() == "already_a_member" {
			pkg.WriteJSONResponse(w, http.StatusConflict, "", "already_a_member")
			return
		}
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	s.metrics.RecordWorkspaceInvite("created")

	pkg.WriteJSONResponse(w, http.StatusOK, "invite_created", invite)
}

// acceptWorkspaceInvite accepts a workspace invite token for the current user.
// @Summary Accept workspace invite
// @Description Accepts a workspace invite token for the authenticated user.
// @Tags Workspaces
// @Accept json
// @Produce json
// @Param request body WorkspaceInviteAcceptRequest true "Invite acceptance request"
// @Success 200 {object} APIResponse[any]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/workspaces/invites/accept [post]
func (s *CoreHandlers) acceptWorkspaceInvite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}

	authUser, userUUID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}

	var req WorkspaceInviteAcceptRequest
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Token == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "token_required")
		return
	}

	if err := s.workspaces.AcceptWorkspaceInvite(r.Context(), req.Token, userUUID, authUser.Email); err != nil {
		if writeServiceQuotaResponse(w, err) {
			return
		}
		switch err.Error() {
		case "invite_not_found":
			pkg.WriteJSONResponse(w, http.StatusNotFound, "", "invite_not_found")
		case "invite_expired":
			pkg.WriteJSONResponse(w, http.StatusGone, "", "invite_expired")
		case "invite_not_for_you":
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "invite_not_for_you")
		case "already_a_member":
			pkg.WriteJSONResponse(w, http.StatusConflict, "", "already_a_member")
		default:
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}
	s.metrics.RecordWorkspaceInvite("accepted")
	s.metrics.RecordWorkspaceMember("added")

	pkg.WriteJSONResponse(w, http.StatusOK, "invite_accepted", nil)
}

func (s *CoreHandlers) checkIfCanSendInvites(ctx context.Context, userUUID uuid.UUID, workspaceID uuid.UUID) error {
	log := logger.FromContext(ctx)
	role, err := s.workspaces.GetUserWorkspaceRole(ctx, userUUID, workspaceID)
	if err != nil {
		return err
	}
	if role == "viewer" || role == "editor" {
		log.Warnw("user is not owner or admin", "role", role, "user_id", userUUID, "workspace_id", workspaceID)
		return errors.New("unauthorized_to_invite")
	}

	return nil
}

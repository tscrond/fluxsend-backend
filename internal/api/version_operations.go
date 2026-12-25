package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

// listPersonalVersionOperations returns append-only version activity for a personal file.
// @Summary List personal file version operations
// @Description Returns newest-first version operation history with an opaque pagination cursor. Cleanup uses the file's current effective age policy; version-count limits never purge history, and actor snapshots remain until the event is removed.
// @Tags Files
// @Param file_id path int true "Personal file ID"
// @Param limit query int false "Maximum operations to return (default 50, max 100)"
// @Param cursor query string false "Opaque cursor from the previous page"
// @Produce json
// @Success 200 {object} APIResponse[service.VersionOperationPage]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/{file_id}/version-operations [get]
func (s *CoreHandlers) listPersonalVersionOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, userID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	fileID, ok := parseVersionFileID(w, chi.URLParam(r, "file_id"))
	if !ok {
		return
	}
	limit, ok := parseVersionLimit(w, r)
	if !ok {
		return
	}
	page, err := s.operationHistory.ListPersonalVersionOperations(
		r.Context(), userID, fileID, r.URL.Query().Get("cursor"), limit,
	)
	if err != nil {
		writeVersionOperationError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", page)
}

// listWorkspaceVersionOperations returns append-only version activity for a workspace file.
// @Summary List workspace file version operations
// @Description Returns newest-first version operation history with an opaque pagination cursor. Cleanup uses the workspace file's current effective age policy; version-count limits never purge history, and actor snapshots remain until the event is removed.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param limit query int false "Maximum operations to return (default 50, max 100)"
// @Param cursor query string false "Opaque cursor from the previous page"
// @Produce json
// @Success 200 {object} APIResponse[service.VersionOperationPage]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/version-operations [get]
func (s *CoreHandlers) listWorkspaceVersionOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, callerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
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
	limit, ok := parseVersionLimit(w, r)
	if !ok {
		return
	}
	page, err := s.operationHistory.ListWorkspaceVersionOperations(
		r.Context(), workspaceID, fileID, callerID, r.URL.Query().Get("cursor"), limit,
	)
	if err != nil {
		writeVersionOperationError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", page)
}

func writeVersionOperationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidVersionOperationCursor):
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_cursor")
	case errors.Is(err, service.ErrWsForbidden):
		pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
	case errors.Is(err, service.ErrVersionOperationNotFound):
		pkg.WriteJSONResponse(w, http.StatusNotFound, "", "not_found")
	default:
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
	}
}

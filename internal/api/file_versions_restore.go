package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

// restorePersonalFileVersion appends a new current version from retained history.
// @Summary Restore personal file version
// @Description Creates a new immutable current version from a retained version.
// @Tags Files
// @Param file_id path int true "Personal file ID"
// @Param version_id path string true "Version ID"
// @Param request body RestoreFileVersionRequest false "Optional optimistic concurrency check"
// @Produce json
// @Success 200 {object} APIResponse[service.FileVersionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/{file_id}/versions/{version_id}/restore [post]
func (s *CoreHandlers) restorePersonalFileVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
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
	versionID, err := uuid.Parse(chi.URLParam(r, "version_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_version_id")
		return
	}
	expected, ok := parseExpectedCurrentVersion(w, r)
	if !ok {
		return
	}
	result, err := s.versions.RestorePersonalVersion(r.Context(), userID, fileID, versionID, expected)
	if err != nil {
		if writeServiceQuotaResponse(w, err) {
			return
		}
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "version_restored", result)
}

// restoreWorkspaceFileVersion appends a new current version from retained history.
// @Summary Restore workspace file version
// @Description Creates a new immutable current version from a retained version.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param version_id path string true "Version ID"
// @Param request body RestoreFileVersionRequest false "Optional optimistic concurrency check"
// @Produce json
// @Success 200 {object} APIResponse[service.FileVersionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}/restore [post]
func (s *CoreHandlers) restoreWorkspaceFileVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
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
	versionID, err := uuid.Parse(chi.URLParam(r, "version_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_version_id")
		return
	}
	expected, ok := parseExpectedCurrentVersion(w, r)
	if !ok {
		return
	}
	result, err := s.versions.RestoreWorkspaceVersion(r.Context(), workspaceID, fileID, versionID, callerID, expected)
	if err != nil {
		if writeServiceQuotaResponse(w, err) {
			return
		}
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "version_restored", result)
}

func parseExpectedCurrentVersion(w http.ResponseWriter, r *http.Request) (*uuid.UUID, bool) {
	if r.Body == nil {
		return nil, true
	}
	var req RestoreFileVersionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_request")
		return nil, false
	}
	if req.ExpectedCurrentVersionID == "" {
		return nil, true
	}
	expected, err := uuid.Parse(req.ExpectedCurrentVersionID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_expected_current_version_id")
		return nil, false
	}
	return &expected, true
}

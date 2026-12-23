package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

// deletePersonalFileVersion permanently deletes a non-current personal version.
// @Summary Delete personal file version
// @Description Permanently deletes a non-current personal file version. This action is irreversible.
// @Tags Files
// @Param file_id path int true "Personal file ID"
// @Param version_id path string true "Version ID"
// @Produce json
// @Success 200 {object} APIResponse[api.FileVersionDeletedResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Router /api/files/{file_id}/versions/{version_id} [delete]
func (s *CoreHandlers) deletePersonalFileVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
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
	if err := s.versions.DeletePersonalVersion(r.Context(), userID, fileID, versionID); err != nil {
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "version_deleted", FileVersionDeletedResponseData{VersionID: versionID.String()})
}

// deleteWorkspaceFileVersion permanently deletes a non-current workspace version.
// @Summary Delete workspace file version
// @Description Permanently deletes a non-current workspace file version. This action is irreversible.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param version_id path string true "Version ID"
// @Produce json
// @Success 200 {object} APIResponse[api.FileVersionDeletedResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id} [delete]
func (s *CoreHandlers) deleteWorkspaceFileVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, callerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, role, ok := s.resolveWorkspaceRole(r, callerID)
	if !ok || !wsCanWrite(role) {
		pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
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
	if err := s.versions.DeleteWorkspaceVersion(r.Context(), workspaceID, fileID, versionID, callerID); err != nil {
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "version_deleted", FileVersionDeletedResponseData{VersionID: versionID.String()})
}

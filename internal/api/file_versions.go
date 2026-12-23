package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

// deletePersonalFileVersion deletes a non-current personal file version.
// @Summary Delete personal file version
// @Description Permanently deletes a non-current personal file version and releases its retained storage. This action is irreversible.
// @Tags Files
// @Param file_id path int true "Logical file ID"
// @Param version_id path string true "File version ID"
// @Produce json
// @Success 200 {object} APIResponse[FileVersionDeletedResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/{file_id}/versions/{version_id} [delete]
func (s *CoreHandlers) deletePersonalFileVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "method_not_allowed", "")
		return
	}

	_, ownerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}

	fileID, err := strconv.ParseInt(chi.URLParam(r, "file_id"), 10, 32)
	if err != nil || fileID <= 0 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_file_id", "")
		return
	}
	versionID, err := uuid.Parse(chi.URLParam(r, "version_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_version_id", "")
		return
	}

	if err := s.versions.DeletePersonalVersion(r.Context(), ownerID, int32(fileID), versionID); err != nil {
		writeFileVersionDeleteError(w, r, err)
		return
	}

	pkg.WriteJSONResponse(w, http.StatusOK, "version_deleted", FileVersionDeletedResponseData{
		VersionID: versionID.String(),
	})
}

// deleteWorkspaceFileVersion deletes a non-current workspace file version.
// @Summary Delete workspace file version
// @Description Permanently deletes a non-current workspace file version and releases its retained storage. This action is irreversible.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Logical file ID"
// @Param version_id path string true "File version ID"
// @Produce json
// @Success 200 {object} APIResponse[FileVersionDeletedResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id} [delete]
func (s *CoreHandlers) deleteWorkspaceFileVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "method_not_allowed", "")
		return
	}

	_, callerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "unauthorized", "")
		return
	}
	workspaceID, role, ok := s.resolveWorkspaceRole(r, callerID)
	if !ok || !wsCanWrite(role) {
		pkg.WriteJSONResponse(w, http.StatusForbidden, "forbidden", "")
		return
	}

	fileID, err := uuid.Parse(chi.URLParam(r, "file_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_file_id", "")
		return
	}
	versionID, err := uuid.Parse(chi.URLParam(r, "version_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_version_id", "")
		return
	}

	if err := s.versions.DeleteWorkspaceVersion(r.Context(), workspaceID, fileID, versionID, callerID, role); err != nil {
		writeFileVersionDeleteError(w, r, err)
		return
	}

	pkg.WriteJSONResponse(w, http.StatusOK, "version_deleted", FileVersionDeletedResponseData{
		VersionID: versionID.String(),
	})
}

func writeFileVersionDeleteError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, service.ErrAccessDenied), errors.Is(err, service.ErrWsForbidden):
		pkg.WriteJSONResponse(w, http.StatusForbidden, "forbidden", "")
	case errors.Is(err, service.ErrFileVersionNotFound):
		pkg.WriteJSONResponse(w, http.StatusNotFound, "not_found", "")
	case errors.Is(err, service.ErrFileVersionIsCurrent):
		pkg.WriteJSONResponse(w, http.StatusConflict, "current_version_delete_forbidden", "")
	default:
		logger.FromContext(r.Context()).Errorw("error deleting file version", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
	}
}

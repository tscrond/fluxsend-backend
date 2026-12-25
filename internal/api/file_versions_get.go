package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

// listPersonalFileVersions lists retained versions for a personal file.
// @Summary List personal file versions
// @Description Returns immutable versions of a personal file, newest first.
// @Tags Files
// @Param file_id path int true "Personal file ID"
// @Param limit query int false "Maximum versions to return (default 50, max 100)"
// @Param cursor query string false "Version-number cursor from the previous page"
// @Produce json
// @Success 200 {object} APIResponse[service.FileVersionPage]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/{file_id}/versions [get]
func (s *CoreHandlers) listPersonalFileVersions(w http.ResponseWriter, r *http.Request) {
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
	page, err := s.versions.ListPersonalVersions(r.Context(), userID, fileID, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", page)
}

// downloadPersonalFileVersion downloads one retained personal-file version.
// @Summary Download personal file version
// @Description Resolves a short-lived authorized URL for one retained version.
// @Tags Downloads
// @Param file_id path int true "Personal file ID"
// @Param version_id path string true "Version ID"
// @Param mode query string false "inline or download"
// @Success 302 "Redirect to the signed URL"
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/{file_id}/versions/{version_id}/download [get]
func (s *CoreHandlers) downloadPersonalFileVersion(w http.ResponseWriter, r *http.Request) {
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
	versionID, err := uuid.Parse(chi.URLParam(r, "version_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_version_id")
		return
	}
	mode, ok := versionDownloadMode(w, r)
	if !ok {
		return
	}
	info, err := s.versions.GetPersonalVersionDownloadInfo(r.Context(), userID, fileID, versionID)
	if err != nil {
		writeVersionError(w, err)
		return
	}
	s.redirectOrProxyVersionDownload(w, r, info, mode)
}

// getPersonalFileVersion returns metadata for one retained personal-file version.
// @Summary Get personal file version
// @Description Returns immutable metadata for one retained personal-file version.
// @Tags Files
// @Param file_id path int true "Personal file ID"
// @Param version_id path string true "Version ID"
// @Produce json
// @Success 200 {object} APIResponse[service.FileVersionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/files/{file_id}/versions/{version_id} [get]
func (s *CoreHandlers) getPersonalFileVersion(w http.ResponseWriter, r *http.Request) {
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
	versionID, err := uuid.Parse(chi.URLParam(r, "version_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_version_id")
		return
	}
	version, err := s.versions.GetPersonalVersion(r.Context(), userID, fileID, versionID)
	if err != nil {
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", version)
}

// listWorkspaceFileVersions lists retained versions for a workspace file.
// @Summary List workspace file versions
// @Description Returns immutable versions of a workspace file, newest first.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param limit query int false "Maximum versions to return (default 50, max 100)"
// @Param cursor query string false "Version-number cursor from the previous page"
// @Produce json
// @Success 200 {object} APIResponse[service.FileVersionPage]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/versions [get]
func (s *CoreHandlers) listWorkspaceFileVersions(w http.ResponseWriter, r *http.Request) {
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
	page, err := s.versions.ListWorkspaceVersions(r.Context(), workspaceID, fileID, callerID, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", page)
}

// downloadWorkspaceFileVersion downloads one retained workspace-file version.
// @Summary Download workspace file version
// @Description Resolves a short-lived authorized URL for one retained version.
// @Tags Downloads
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param version_id path string true "Version ID"
// @Param mode query string false "inline or download"
// @Success 302 "Redirect to the signed URL"
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}/download [get]
func (s *CoreHandlers) downloadWorkspaceFileVersion(w http.ResponseWriter, r *http.Request) {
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
	versionID, err := uuid.Parse(chi.URLParam(r, "version_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_version_id")
		return
	}
	mode, ok := versionDownloadMode(w, r)
	if !ok {
		return
	}
	info, err := s.versions.GetWorkspaceVersionDownloadInfo(r.Context(), workspaceID, fileID, versionID, callerID)
	if err != nil {
		writeVersionError(w, err)
		return
	}
	s.redirectOrProxyVersionDownload(w, r, info, mode)
}

// getWorkspaceFileVersion returns metadata for one retained workspace version.
// @Summary Get workspace file version
// @Description Returns immutable metadata for one retained workspace-file version.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param version_id path string true "Version ID"
// @Produce json
// @Success 200 {object} APIResponse[service.FileVersionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id} [get]
func (s *CoreHandlers) getWorkspaceFileVersion(w http.ResponseWriter, r *http.Request) {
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
	versionID, err := uuid.Parse(chi.URLParam(r, "version_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_version_id")
		return
	}
	version, err := s.versions.GetWorkspaceVersion(r.Context(), workspaceID, fileID, versionID, callerID)
	if err != nil {
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", version)
}

func (s *CoreHandlers) redirectOrProxyVersionDownload(w http.ResponseWriter, r *http.Request, info *service.FileVersionDownloadInfo, mode string) {
	var contentDisposition string
	if mode == "download" {
		contentDisposition = buildAttachmentContentDisposition(info.FileName)
	}
	url, err := s.bucketHandler.GenerateSignedURL(
		r.Context(),
		info.Bucket,
		info.ObjectKey,
		time.Now().Add(time.Minute),
		contentDisposition,
	)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	_, _ = s.handleDownloadResponse(w, r, url, info.FileName, mode)
}

func parseVersionFileID(w http.ResponseWriter, raw string) (int32, bool) {
	parsed, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32)
	if err != nil || parsed <= 0 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_file_id")
		return 0, false
	}
	return int32(parsed), true
}

func parseVersionLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return 0, true
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed <= 0 || parsed > 100 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_limit")
		return 0, false
	}
	return parsed, true
}

func versionDownloadMode(w http.ResponseWriter, r *http.Request) (string, bool) {
	mode := strings.TrimSpace(r.URL.Query().Get("mode"))
	if mode == "" {
		return "download", true
	}
	if mode != "inline" && mode != "download" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_mode")
		return "", false
	}
	return mode, true
}

func writeVersionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidVersionCursor):
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_cursor")
	case errors.Is(err, service.ErrVersionConflict):
		pkg.WriteJSONResponse(w, http.StatusConflict, "", "version_conflict")
	case errors.Is(err, service.ErrFileVersionIsCurrent):
		pkg.WriteJSONResponse(w, http.StatusConflict, "", "current_version_delete_forbidden")
	case errors.Is(err, service.ErrVersionCommentTooLong):
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "comment_too_long")
	case errors.Is(err, service.ErrVersionCommentInvalid):
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_comment")
	case errors.Is(err, service.ErrFileVersionNotFound):
		pkg.WriteJSONResponse(w, http.StatusNotFound, "", "version_not_found")
	case errors.Is(err, service.ErrWsForbidden):
		pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
	default:
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
	}
}

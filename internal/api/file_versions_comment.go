package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

// updatePersonalFileVersionComment updates mutable metadata on a retained personal version.
// @Summary Update personal file version comment
// @Description Sets or clears a comment without changing the version's content, number, or current marker. The comment is limited to 500 Unicode characters and cannot contain control characters.
// @Tags Files
// @Param file_id path int true "Personal file ID"
// @Param version_id path string true "Version ID"
// @Param request body UpdateFileVersionCommentRequest true "Comment update; an empty string clears the comment"
// @Produce json
// @Success 200 {object} APIResponse[service.FileVersionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/{file_id}/versions/{version_id} [patch]
func (s *CoreHandlers) updatePersonalFileVersionComment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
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
	comment, expected, ok := parseUpdateFileVersionComment(w, r)
	if !ok {
		return
	}
	result, err := s.versions.UpdatePersonalVersionComment(r.Context(), userID, fileID, versionID, comment, expected)
	if err != nil {
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "version_comment_updated", result)
}

// updateWorkspaceFileVersionComment updates mutable metadata on a retained workspace version.
// @Summary Update workspace file version comment
// @Description Sets or clears a comment without changing the version's content, number, or current marker. The comment is limited to 500 Unicode characters and cannot contain control characters.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param version_id path string true "Version ID"
// @Param request body UpdateFileVersionCommentRequest true "Comment update; an empty string clears the comment"
// @Produce json
// @Success 200 {object} APIResponse[service.FileVersionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/versions/{version_id} [patch]
func (s *CoreHandlers) updateWorkspaceFileVersionComment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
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
	comment, expected, ok := parseUpdateFileVersionComment(w, r)
	if !ok {
		return
	}
	result, err := s.versions.UpdateWorkspaceVersionComment(r.Context(), workspaceID, fileID, versionID, callerID, comment, expected)
	if err != nil {
		writeVersionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "version_comment_updated", result)
}

func parseUpdateFileVersionComment(w http.ResponseWriter, r *http.Request) (string, *uuid.UUID, bool) {
	if r.Body == nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_comment")
		return "", nil, false
	}
	var fields map[string]json.RawMessage
	var req UpdateFileVersionCommentRequest
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&fields); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_request")
		return "", nil, false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_request")
		return "", nil, false
	}
	commentJSON, ok := fields["comment"]
	if !ok || bytes.Equal(bytes.TrimSpace(commentJSON), []byte("null")) || json.Unmarshal(commentJSON, &req.Comment) != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_comment")
		return "", nil, false
	}
	if expectedJSON, ok := fields["expected_current_version_id"]; ok {
		if bytes.Equal(bytes.TrimSpace(expectedJSON), []byte("null")) || json.Unmarshal(expectedJSON, &req.ExpectedCurrentVersionID) != nil {
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_expected_current_version_id")
			return "", nil, false
		}
	}
	if req.ExpectedCurrentVersionID == "" {
		return req.Comment, nil, true
	}
	expected, err := uuid.Parse(req.ExpectedCurrentVersionID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_expected_current_version_id")
		return "", nil, false
	}
	return req.Comment, &expected, true
}

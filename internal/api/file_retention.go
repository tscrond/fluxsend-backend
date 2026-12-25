package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

var errInvalidFileRetentionRequest = errors.New("invalid file retention request")

// getPersonalFileRetention returns a personal file's effective age policy.
// @Summary Get personal file version retention
// @Description Returns the file override, effective age duration and source, and audit metadata for the personal-file owner.
// @Tags Files
// @Param file_id path int true "Personal file ID"
// @Produce json
// @Success 200 {object} APIResponse[service.PersonalFileRetentionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/{file_id}/retention [get]
func (s *CoreHandlers) getPersonalFileRetention(w http.ResponseWriter, r *http.Request) {
	_, callerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	fileID, ok := parseVersionFileID(w, chi.URLParam(r, "file_id"))
	if !ok {
		return
	}
	result, err := s.fileRetention.GetPersonalFileRetention(r.Context(), fileID, callerID)
	if err != nil {
		writeFileRetentionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", result)
}

// updatePersonalFileRetention sets or clears a personal file override.
// @Summary Update personal file version retention
// @Description Sets an explicit 3600–31536000 second override or clears it to inherit the plan. Changes are evaluated by a later retention run and never delete versions immediately.
// @Tags Files
// @Param file_id path int true "Personal file ID"
// @Param request body FileRetentionUpdateRequest true "File retention override update"
// @Produce json
// @Success 200 {object} APIResponse[service.PersonalFileRetentionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/{file_id}/retention [patch]
func (s *CoreHandlers) updatePersonalFileRetention(w http.ResponseWriter, r *http.Request) {
	_, callerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	fileID, ok := parseVersionFileID(w, chi.URLParam(r, "file_id"))
	if !ok {
		return
	}
	req, err := decodeFileRetentionUpdateRequest(r)
	if err != nil {
		writeFileRetentionError(w, err)
		return
	}
	result, err := s.fileRetention.UpdatePersonalFileRetention(r.Context(), fileID, callerID, req)
	if err != nil {
		writeFileRetentionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "file_retention_updated", result)
}

// getWorkspaceFileRetention returns a workspace file's effective age policy.
// @Summary Get workspace file version retention
// @Description Returns the file override, effective age duration and source, and audit metadata for workspace owners and admins.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Produce json
// @Success 200 {object} APIResponse[service.WorkspaceFileRetentionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/retention [get]
func (s *CoreHandlers) getWorkspaceFileRetention(w http.ResponseWriter, r *http.Request) {
	_, callerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, fileID, ok := parseWorkspaceRetentionIDs(w, r)
	if !ok {
		return
	}
	result, err := s.fileRetention.GetWorkspaceFileRetention(r.Context(), workspaceID, fileID, callerID)
	if err != nil {
		writeFileRetentionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", result)
}

// updateWorkspaceFileRetention sets or clears a workspace file override.
// @Summary Update workspace file version retention
// @Description Sets an explicit 3600–31536000 second override or clears it to inherit the workspace or plan policy. Only workspace owners and admins may update it, and changes never delete versions immediately.
// @Tags Workspace Files
// @Param workspace_id path string true "Workspace ID"
// @Param file_id path string true "Workspace file ID"
// @Param request body FileRetentionUpdateRequest true "File retention override update"
// @Produce json
// @Success 200 {object} APIResponse[service.WorkspaceFileRetentionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/files/{file_id}/retention [patch]
func (s *CoreHandlers) updateWorkspaceFileRetention(w http.ResponseWriter, r *http.Request) {
	_, callerID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, fileID, ok := parseWorkspaceRetentionIDs(w, r)
	if !ok {
		return
	}
	req, err := decodeFileRetentionUpdateRequest(r)
	if err != nil {
		writeFileRetentionError(w, err)
		return
	}
	result, err := s.fileRetention.UpdateWorkspaceFileRetention(r.Context(), workspaceID, fileID, callerID, req)
	if err != nil {
		writeFileRetentionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "file_retention_updated", result)
}

func parseWorkspaceRetentionIDs(w http.ResponseWriter, r *http.Request) (uuid.UUID, uuid.UUID, bool) {
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspace_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return uuid.Nil, uuid.Nil, false
	}
	fileID, err := uuid.Parse(chi.URLParam(r, "file_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_file_id")
		return uuid.Nil, uuid.Nil, false
	}
	return workspaceID, fileID, true
}

func decodeFileRetentionUpdateRequest(r *http.Request) (service.FileRetentionUpdateRequest, error) {
	var req service.FileRetentionUpdateRequest
	if r.Body == nil {
		return req, errInvalidFileRetentionRequest
	}
	decoder := json.NewDecoder(r.Body)
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil || fields == nil {
		return req, errInvalidFileRetentionRequest
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return req, errInvalidFileRetentionRequest
	}
	if _, ok := fields["version_retention_days"]; ok {
		return req, &service.PlanValidationError{
			Field: "version_retention_days",
			Rule:  "is no longer supported; use version_retention_seconds",
		}
	}
	raw, ok := fields["version_retention_seconds"]
	if !ok {
		return req, nil
	}
	if err := decodeNullableInt64(raw, "version_retention_seconds", &req.VersionRetentionSeconds); err != nil {
		return req, err
	}
	return req, nil
}

func writeFileRetentionError(w http.ResponseWriter, err error) {
	var validationErr *service.PlanValidationError
	switch {
	case errors.As(err, &validationErr):
		pkg.WriteJSONResponse(w, http.StatusBadRequest, validationErr.Error(), map[string]string{
			"field":   validationErr.Field,
			"message": validationErr.Error(),
		})
	case errors.Is(err, service.ErrAccessDenied), errors.Is(err, service.ErrWsForbidden):
		pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
	case errors.Is(err, service.ErrWsFileNotFound):
		pkg.WriteJSONResponse(w, http.StatusNotFound, "", "not_found")
	case errors.Is(err, errInvalidFileRetentionRequest):
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_request")
	default:
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
	}
}

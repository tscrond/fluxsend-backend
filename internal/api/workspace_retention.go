package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

var errInvalidWorkspaceRetentionRequest = errors.New("invalid workspace retention request")

// getWorkspaceRetention returns the effective retention policy for a workspace.
// @Summary Get workspace version retention
// @Description Returns the effective version count and age limits with the source of each value for workspace owners and admins. The count includes the current version; the age boundary is inclusive.
// @Tags Workspaces
// @Param workspace_id path string true "Workspace ID"
// @Produce json
// @Success 200 {object} APIResponse[service.WorkspaceRetentionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/retention [get]
func (s *CoreHandlers) getWorkspaceRetention(w http.ResponseWriter, r *http.Request) {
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
	result, err := s.retention.GetWorkspaceRetention(r.Context(), workspaceID, callerID)
	if err != nil {
		writeWorkspaceRetentionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", result)
}

// updateWorkspaceRetention changes optional workspace retention overrides.
// @Summary Update workspace version retention
// @Description Sets or clears workspace overrides. Omitted fields preserve their current override; JSON null inherits the plan value. Age overrides must be 3600–31536000 seconds and cannot exceed the plan bound. Changes never delete versions immediately.
// @Tags Workspaces
// @Param workspace_id path string true "Workspace ID"
// @Param request body WorkspaceRetentionUpdateRequest true "Retention override update"
// @Produce json
// @Success 200 {object} APIResponse[service.WorkspaceRetentionResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/retention [patch]
func (s *CoreHandlers) updateWorkspaceRetention(w http.ResponseWriter, r *http.Request) {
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
	req, err := decodeWorkspaceRetentionUpdateRequest(r)
	if err != nil {
		writeWorkspaceRetentionError(w, err)
		return
	}
	result, err := s.retention.UpdateWorkspaceRetention(r.Context(), workspaceID, callerID, req)
	if err != nil {
		writeWorkspaceRetentionError(w, err)
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "workspace_retention_updated", result)
}

func decodeWorkspaceRetentionUpdateRequest(r *http.Request) (service.WorkspaceRetentionUpdateRequest, error) {
	var req service.WorkspaceRetentionUpdateRequest
	if r.Body == nil {
		return req, errInvalidWorkspaceRetentionRequest
	}
	decoder := json.NewDecoder(r.Body)
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil {
		return req, errInvalidWorkspaceRetentionRequest
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return req, errInvalidWorkspaceRetentionRequest
	}
	if fields == nil {
		return req, errInvalidWorkspaceRetentionRequest
	}
	if _, ok := fields["version_retention_days"]; ok {
		return req, &service.PlanValidationError{
			Field: "version_retention_days",
			Rule:  "is no longer supported; use version_retention_seconds",
		}
	}
	if raw, ok := fields["max_file_versions"]; ok {
		if err := decodeNullableInt64(raw, "max_file_versions", &req.MaxFileVersions); err != nil {
			return req, err
		}
	}
	if raw, ok := fields["version_retention_seconds"]; ok {
		if err := decodeNullableInt64(raw, "version_retention_seconds", &req.VersionRetentionSeconds); err != nil {
			return req, err
		}
	}
	return req, nil
}

func decodeNullableInt64(raw json.RawMessage, field string, target *service.OptionalNullableInt64) error {
	target.Set = true
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		target.Value = nil
		return nil
	}
	var value int64
	if err := json.Unmarshal(raw, &value); err != nil {
		return &service.PlanValidationError{Field: field, Rule: "must be an integer or null"}
	}
	target.Value = &value
	return nil
}

func writeWorkspaceRetentionError(w http.ResponseWriter, err error) {
	var validationErr *service.PlanValidationError
	switch {
	case errors.As(err, &validationErr):
		pkg.WriteJSONResponse(w, http.StatusBadRequest, validationErr.Error(), map[string]string{
			"field":   validationErr.Field,
			"message": validationErr.Error(),
		})
	case errors.Is(err, service.ErrWsForbidden):
		pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
	case errors.Is(err, errInvalidWorkspaceRetentionRequest):
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_request")
	default:
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
	}
}

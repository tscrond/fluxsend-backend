package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

func writeWorkspaceShareError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, service.ErrWorkspaceShareNotFound):
		pkg.WriteJSONResponse(w, http.StatusNotFound, "token_does_not_exist", "")
	case errors.Is(err, service.ErrTokenExpired):
		pkg.WriteJSONResponse(w, http.StatusForbidden, "past_expiration_time_or_does_not_exist", "")
	case errors.Is(err, service.ErrPasswordRequired):
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "password_required", "")
	case errors.Is(err, service.ErrWrongPassword):
		pkg.WriteJSONResponse(w, http.StatusForbidden, "wrong_password", "")
	case errors.Is(err, service.ErrShareBlocked):
		pkg.WriteJSONResponse(w, http.StatusForbidden, "share_blocked", "")
	default:
		return false
	}
	return true
}

// publicWorkspaceShareInfo returns metadata for a public workspace share.
// @Summary Get public workspace share info
// @Description Returns metadata for a public workspace share. Targeted shares are never visible through this route.
// @Tags Workspace Sharing
// @Param token path string true "Workspace share token"
// @Produce json
// @Success 200 {object} APIResponse[service.WorkspaceShareInfo]
// @Failure 404 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Router /api/workspace-shares/info/{token} [get]
func (s *CoreHandlers) publicWorkspaceShareInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	token := chi.URLParam(r, "token")
	if token == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "empty_token", "")
		return
	}
	info, err := s.workspaceShares.GetPublicWorkspaceShareInfo(r.Context(), token)
	if err != nil {
		if writeWorkspaceShareError(w, err) {
			return
		}
		logger.FromContext(r.Context()).Errorw("getting public workspace share info", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", info)
}

// targetedWorkspaceShareInfo returns metadata to the authenticated recipient.
// @Summary Get targeted workspace share info
// @Description Returns metadata only when the authenticated user is the share recipient.
// @Tags Workspace Sharing
// @Param token path string true "Workspace share token"
// @Produce json
// @Success 200 {object} APIResponse[service.WorkspaceShareInfo]
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Router /api/workspace-shares/targeted/info/{token} [get]
func (s *CoreHandlers) targetedWorkspaceShareInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, recipientID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	token := chi.URLParam(r, "token")
	if token == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "empty_token", "")
		return
	}
	info, err := s.workspaceShares.GetTargetedWorkspaceShareInfo(r.Context(), recipientID, token)
	if err != nil {
		if writeWorkspaceShareError(w, err) {
			return
		}
		logger.FromContext(r.Context()).Errorw("getting targeted workspace share info", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", info)
}

func decodeWorkspaceSharePassword(r *http.Request) (string, bool) {
	var body SharePasswordRequest
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return "", false
	}
	return body.Password, true
}

func validWorkspaceDownloadMode(r *http.Request) (string, bool) {
	mode := r.URL.Query().Get("mode")
	return mode, mode == "" || mode == "inline" || mode == "download"
}

// resolvePublicWorkspaceShare validates a public token and returns a download URL.
// @Summary Resolve public workspace share
// @Description Resolves a public workspace share token, checking expiry, password, and failed-attempt state.
// @Tags Workspace Sharing
// @Accept json
// @Produce json
// @Param token path string true "Workspace share token"
// @Param mode query string false "inline or download"
// @Param request body SharePasswordRequest false "Optional password payload"
// @Success 200 {object} APIResponse[ShareResolveResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/workspace-shares/resolve/{token} [post]
func (s *CoreHandlers) resolvePublicWorkspaceShare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	token := chi.URLParam(r, "token")
	if token == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "empty_token", "")
		return
	}
	mode, ok := validWorkspaceDownloadMode(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_download_mode", "")
		return
	}
	password, ok := decodeWorkspaceSharePassword(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_json", "")
		return
	}
	result, err := s.workspaceShares.ResolvePublicWorkspaceShare(r.Context(), token, mode, password)
	if err != nil {
		s.metrics.RecordDownload("workspace", resolvedURLMechanism(s.cloudFrontSigner != nil), downloadOutcomeFromError(err))
		if writeWorkspaceShareError(w, err) {
			return
		}
		logger.FromContext(r.Context()).Errorw("resolving public workspace share", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		return
	}
	downloadURL := result.URL
	if s.proxyDownloads {
		downloadURL = s.workspacePublicDownloadURL(token, mode)
	}
	s.metrics.RecordDownload("workspace", resolvedURLMechanism(s.cloudFrontSigner != nil), "success")
	pkg.WriteJSONResponse(w, http.StatusOK, "", map[string]string{
		"url":       downloadURL,
		"file_name": result.FileName,
	})
}

// resolveTargetedWorkspaceShare validates a targeted token for its recipient.
// @Summary Resolve targeted workspace share
// @Description Resolves a targeted workspace share only for the authenticated recipient.
// @Tags Workspace Sharing
// @Accept json
// @Produce json
// @Param token path string true "Workspace share token"
// @Param mode query string false "inline or download"
// @Param request body SharePasswordRequest false "Optional password payload"
// @Success 200 {object} APIResponse[ShareResolveResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/workspace-shares/targeted/resolve/{token} [post]
func (s *CoreHandlers) resolveTargetedWorkspaceShare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, recipientID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	token := chi.URLParam(r, "token")
	if token == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "empty_token", "")
		return
	}
	mode, ok := validWorkspaceDownloadMode(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_download_mode", "")
		return
	}
	password, ok := decodeWorkspaceSharePassword(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_json", "")
		return
	}
	result, err := s.workspaceShares.ResolveTargetedWorkspaceShare(r.Context(), recipientID, token, mode, password)
	if err != nil {
		s.metrics.RecordDownload("workspace", resolvedURLMechanism(s.cloudFrontSigner != nil), downloadOutcomeFromError(err))
		if writeWorkspaceShareError(w, err) {
			return
		}
		logger.FromContext(r.Context()).Errorw("resolving targeted workspace share", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		return
	}
	downloadURL := result.URL
	if s.proxyDownloads {
		downloadURL = s.workspaceTargetedDownloadURL(token, mode)
	}
	s.metrics.RecordDownload("workspace", resolvedURLMechanism(s.cloudFrontSigner != nil), "success")
	pkg.WriteJSONResponse(w, http.StatusOK, "", map[string]string{
		"url":       downloadURL,
		"file_name": result.FileName,
	})
}

func (s *CoreHandlers) workspacePublicDownloadURL(token, mode string) string {
	return workspaceProxyURL(strings.TrimSuffix(s.backendConfig.BackendEndpoint, "/")+"/workspace-d/"+url.PathEscape(token), mode)
}

func (s *CoreHandlers) workspaceTargetedDownloadURL(token, mode string) string {
	return workspaceProxyURL(strings.TrimSuffix(s.backendConfig.BackendEndpoint, "/")+"/workspace-d/private/"+url.PathEscape(token), mode)
}

func workspaceProxyURL(target, mode string) string {
	if mode != "" {
		target += "?mode=" + url.QueryEscape(mode)
	}
	return target
}

// downloadThroughProxyWorkspace streams or redirects a public workspace share.
// @Summary Download public workspace share
// @Description Resolves a public workspace share and redirects or proxies the selected version.
// @Tags Workspace Sharing
// @Param token path string true "Workspace share token"
// @Param mode query string false "inline or download"
// @Success 302 "Redirect to the signed URL"
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/workspace-d/{token} [get]
func (s *CoreHandlers) downloadThroughProxyWorkspace(w http.ResponseWriter, r *http.Request) {
	s.downloadWorkspaceShare(w, r, nil)
}

// downloadThroughProxyWorkspaceTargeted streams or redirects a targeted workspace share.
// @Summary Download targeted workspace share
// @Description Resolves a targeted workspace share for its authenticated recipient and redirects or proxies the selected version.
// @Tags Workspace Sharing
// @Param token path string true "Workspace share token"
// @Param mode query string false "inline or download"
// @Success 302 "Redirect to the signed URL"
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Router /api/workspace-d/private/{token} [get]
func (s *CoreHandlers) downloadThroughProxyWorkspaceTargeted(w http.ResponseWriter, r *http.Request) {
	_, recipientID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	s.downloadWorkspaceShare(w, r, &recipientID)
}

func (s *CoreHandlers) downloadWorkspaceShare(w http.ResponseWriter, r *http.Request, recipientID *uuid.UUID) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	token := chi.URLParam(r, "token")
	if token == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "empty_token", "")
		return
	}
	mode, ok := validWorkspaceDownloadMode(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_download_mode", "")
		return
	}
	password, ok := decodeWorkspaceSharePassword(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_json", "")
		return
	}
	var (
		result *service.DownloadResult
		err    error
	)
	if recipientID == nil {
		result, err = s.workspaceShares.ResolvePublicWorkspaceShare(r.Context(), token, mode, password)
	} else {
		result, err = s.workspaceShares.ResolveTargetedWorkspaceShare(r.Context(), *recipientID, token, mode, password)
	}
	if err != nil {
		s.metrics.RecordDownload("workspace", servedDownloadMechanism(mode, mode == "download" && s.cloudFrontSigner != nil, s.cloudFrontSigner != nil), downloadOutcomeFromError(err))
		if writeWorkspaceShareError(w, err) {
			return
		}
		logger.FromContext(r.Context()).Errorw("resolving workspace share proxy download", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		return
	}
	mechanism, responseErr := s.handleDownloadResponse(w, r, result.URL, result.FileName, mode)
	s.metrics.RecordDownload("workspace", mechanism, downloadOutcomeFromError(responseErr))
}

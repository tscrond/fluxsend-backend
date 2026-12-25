package api

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

func writeSendMeLinkError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, service.ErrSendMeLinkNotFound):
		pkg.WriteJSONResponse(w, http.StatusNotFound, "send_me_link_not_found", "")
	case errors.Is(err, service.ErrSendMeLinkExpired):
		pkg.WriteJSONResponse(w, http.StatusGone, "send_me_link_expired", "")
	case errors.Is(err, service.ErrSendMeLinkRevoked):
		pkg.WriteJSONResponse(w, http.StatusGone, "send_me_link_revoked", "")
	default:
		return false
	}
	return true
}

func writeSendMeQuotaResponse(w http.ResponseWriter, err error) bool {
	var msg string
	switch {
	case errors.Is(err, service.ErrFileQuotaExceeded):
		msg = "You have reached the maximum number of files for your plan"
	case errors.Is(err, service.ErrStorageQuotaExceeded):
		msg = "You have reached the maximum storage quota for your plan"
	case errors.Is(err, service.ErrDailyUploadQuotaExceeded):
		msg = "You have reached the maximum number of daily uploads for your plan"
	case errors.Is(err, service.ErrWorkspaceFileQuotaExceeded):
		msg = "This workspace has reached the maximum number of files for your plan"
	case errors.Is(err, service.ErrWorkspaceStorageQuotaExceeded):
		msg = "This workspace has reached the maximum storage quota for your plan"
	default:
		return false
	}
	pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", map[string]any{"msg": msg})
	return true
}

// createSendMeLink creates a workspace-scoped public upload link.
// @Summary Create send-me link
// @Description Creates a shareable upload-only link for a workspace destination folder. Requires workspace share capability.
// @Tags Send-Me Links
// @Accept json
// @Produce json
// @Param workspace_id path string true "Workspace ID"
// @Param request body SendMeLinkCreateRequest true "Send-me link creation request"
// @Success 201 {object} APIResponse[service.SendMeLinkResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/send-me-links [post]
func (s *CoreHandlers) createSendMeLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	authUser, ok := parseAuthorizedUserWithPlan(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	actorID, err := uuid.Parse(authUser.UserID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspace_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}
	var body SendMeLinkCreateRequest
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_json")
		return
	}
	result, err := s.sendMe.CreateSendMeLink(r.Context(), service.SendMeLinkCreateInput{
		WorkspaceID:       workspaceID,
		ActorID:           actorID,
		ActorEmail:        authUser.Email,
		DestinationFolder: body.DestinationFolder,
		Duration:          body.Duration,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrSendMeLinkInvalidDestinationFolder):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_destination_folder", "")
		case errors.Is(err, service.ErrSendMeLinkInvalidDuration):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_duration", "")
		case errors.Is(err, service.ErrWsForbidden):
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
		default:
			logger.FromContext(r.Context()).Errorw("creating send-me link", "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}
	pkg.WriteJSONResponse(w, http.StatusCreated, "send_me_link_created", result)
}

// listSendMeLinks lists all send-me links for a workspace.
// @Summary List send-me links
// @Description Lists active, expired, and revoked send-me links in a workspace. Requires workspace share capability.
// @Tags Send-Me Links
// @Produce json
// @Param workspace_id path string true "Workspace ID"
// @Success 200 {object} APIResponse[[]service.SendMeLinkResult]
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/send-me-links [get]
func (s *CoreHandlers) listSendMeLinks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, actorID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspace_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}
	results, err := s.sendMe.ListSendMeLinks(r.Context(), workspaceID, actorID)
	if err != nil {
		if errors.Is(err, service.ErrWsForbidden) {
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
			return
		}
		logger.FromContext(r.Context()).Errorw("listing send-me links", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "ok", results)
}

// revokeSendMeLink revokes an active send-me link.
// @Summary Revoke send-me link
// @Description Revokes an active send-me link in a workspace. Requires workspace share capability.
// @Tags Send-Me Links
// @Produce json
// @Param workspace_id path string true "Workspace ID"
// @Param link_id path string true "Send-me link ID"
// @Success 200 {object} APIResponse[service.SendMeLinkResult]
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/send-me-links/{link_id}/revoke [post]
func (s *CoreHandlers) revokeSendMeLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, actorID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspace_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}
	linkID, err := uuid.Parse(chi.URLParam(r, "link_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_link_id")
		return
	}
	result, err := s.sendMe.RevokeSendMeLink(r.Context(), workspaceID, linkID, actorID)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrWsForbidden):
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
		case errors.Is(err, service.ErrSendMeLinkNotFound):
			pkg.WriteJSONResponse(w, http.StatusNotFound, "send_me_link_not_found", "")
		default:
			logger.FromContext(r.Context()).Errorw("revoking send-me link", "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "send_me_link_revoked", result)
}

// listSendMeLinkUploads returns upload history for a send-me link.
// @Summary List send-me link uploads
// @Description Returns completed uploads for a send-me link, newest first. Requires workspace share capability.
// @Tags Send-Me Links
// @Produce json
// @Param workspace_id path string true "Workspace ID"
// @Param link_id path string true "Send-me link ID"
// @Success 200 {object} APIResponse[[]service.SendMeLinkUploadResult]
// @Failure 401 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/workspaces/{workspace_id}/send-me-links/{link_id}/uploads [get]
func (s *CoreHandlers) listSendMeLinkUploads(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, actorID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspace_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_workspace_id")
		return
	}
	linkID, err := uuid.Parse(chi.URLParam(r, "link_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_link_id")
		return
	}
	results, err := s.sendMe.ListSendMeLinkUploads(r.Context(), workspaceID, linkID, actorID)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrWsForbidden):
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
		case errors.Is(err, service.ErrSendMeLinkNotFound):
			pkg.WriteJSONResponse(w, http.StatusNotFound, "send_me_link_not_found", "")
		default:
			logger.FromContext(r.Context()).Errorw("listing send-me link uploads", "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "ok", results)
}

// createPersonalSendMeLink creates a personal-storage public upload link.
// @Summary Create personal send-me link
// @Description Creates a shareable upload-only link into the authenticated user's personal storage destination folder.
// @Tags Send-Me Links
// @Accept json
// @Produce json
// @Param request body SendMeLinkCreateRequest true "Send-me link creation request"
// @Success 201 {object} APIResponse[service.SendMeLinkResult]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/send-me-links [post]
func (s *CoreHandlers) createPersonalSendMeLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	authUser, ok := parseAuthorizedUserWithPlan(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	actorID, err := uuid.Parse(authUser.UserID)
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	var body SendMeLinkCreateRequest
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_json")
		return
	}
	result, err := s.sendMe.CreatePersonalSendMeLink(
		r.Context(),
		actorID,
		authUser.Email,
		body.DestinationFolder,
		body.Duration,
	)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrSendMeLinkInvalidDestinationFolder):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_destination_folder", "")
		case errors.Is(err, service.ErrSendMeLinkInvalidDuration):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_duration", "")
		default:
			logger.FromContext(r.Context()).Errorw("creating personal send-me link", "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}
	pkg.WriteJSONResponse(w, http.StatusCreated, "send_me_link_created", result)
}

// listPersonalSendMeLinks lists all personal send-me links for the caller.
// @Summary List personal send-me links
// @Description Lists active, expired, and revoked personal send-me links owned by the authenticated user.
// @Tags Send-Me Links
// @Produce json
// @Success 200 {object} APIResponse[[]service.SendMeLinkResult]
// @Failure 401 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/send-me-links [get]
func (s *CoreHandlers) listPersonalSendMeLinks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, actorID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	results, err := s.sendMe.ListPersonalSendMeLinks(r.Context(), actorID)
	if err != nil {
		logger.FromContext(r.Context()).Errorw("listing personal send-me links", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "ok", results)
}

// revokePersonalSendMeLink revokes an active personal send-me link.
// @Summary Revoke personal send-me link
// @Description Revokes an active personal send-me link owned by the authenticated user.
// @Tags Send-Me Links
// @Produce json
// @Param link_id path string true "Send-me link ID"
// @Success 200 {object} APIResponse[service.SendMeLinkResult]
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/send-me-links/{link_id}/revoke [post]
func (s *CoreHandlers) revokePersonalSendMeLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, actorID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	linkID, err := uuid.Parse(chi.URLParam(r, "link_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_link_id")
		return
	}
	result, err := s.sendMe.RevokePersonalSendMeLink(r.Context(), linkID, actorID)
	if err != nil {
		if errors.Is(err, service.ErrSendMeLinkNotFound) {
			pkg.WriteJSONResponse(w, http.StatusNotFound, "send_me_link_not_found", "")
			return
		}
		logger.FromContext(r.Context()).Errorw("revoking personal send-me link", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "send_me_link_revoked", result)
}

// listPersonalSendMeLinkUploads returns upload history for a personal send-me link.
// @Summary List personal send-me link uploads
// @Description Returns completed uploads for a caller-owned personal send-me link, newest first.
// @Tags Send-Me Links
// @Produce json
// @Param link_id path string true "Send-me link ID"
// @Success 200 {object} APIResponse[[]service.SendMeLinkUploadResult]
// @Failure 401 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/send-me-links/{link_id}/uploads [get]
func (s *CoreHandlers) listPersonalSendMeLinkUploads(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	_, actorID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusUnauthorized, "", "unauthorized")
		return
	}
	linkID, err := uuid.Parse(chi.URLParam(r, "link_id"))
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "", "invalid_link_id")
		return
	}
	results, err := s.sendMe.ListPersonalSendMeLinkUploads(r.Context(), linkID, actorID)
	if err != nil {
		if errors.Is(err, service.ErrSendMeLinkNotFound) {
			pkg.WriteJSONResponse(w, http.StatusNotFound, "send_me_link_not_found", "")
			return
		}
		logger.FromContext(r.Context()).Errorw("listing personal send-me link uploads", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "ok", results)
}

// publicSendMeInfo returns public metadata for a send-me link token.
// @Summary Get public send-me link info
// @Description Returns upload-link status, scope, and destination metadata without authentication. Never exposes files or members.
// @Tags Send-Me Links
// @Produce json
// @Param token path string true "Send-me link token"
// @Success 200 {object} APIResponse[service.SendMePublicInfo]
// @Failure 404 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/send-me/info/{token} [get]
func (s *CoreHandlers) publicSendMeInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	info, err := s.sendMe.GetPublicSendMeInfo(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		if writeSendMeLinkError(w, err) {
			return
		}
		logger.FromContext(r.Context()).Errorw("getting public send-me link info", "error", err)
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "", info)
}

// publicSendMeUploadInit initializes a public send-me multipart upload.
// @Summary Initialize send-me upload
// @Description Creates a resumable multipart upload through an active send-me link. The link destination folder is always used.
// @Tags Send-Me Links
// @Accept json
// @Produce json
// @Param token path string true "Send-me link token"
// @Param request body CreateUploadRequest true "Multipart upload initialization request"
// @Success 200 {object} APIResponse[MultipartUploadInitResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 410 {object} ErrorResponse
// @Failure 413 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/send-me/{token}/uploads [post]
func (s *CoreHandlers) publicSendMeUploadInit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	var req CreateUploadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_request", "")
		return
	}
	result, err := s.sendMe.InitSendMeUpload(r.Context(), chi.URLParam(r, "token"), service.SendMeUploadInitInput{
		FileName:    req.Filename,
		ContentType: req.ContentType,
		Size:        req.Size,
	})
	if err != nil {
		if writeSendMeLinkError(w, err) {
			return
		}
		var tooLarge *service.SendMeFileTooLargeError
		switch {
		case errors.Is(err, service.ErrSendMeLinkInvalidFileSize):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_file_size", "")
		case errors.Is(err, service.ErrSendMeLinkInvalidFileName):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_file_name", "")
		case errors.As(err, &tooLarge):
			pkg.WriteJSONResponse(w, http.StatusRequestEntityTooLarge, "file_too_large", map[string]any{
				"msg":                 "File exceeds the maximum allowed size for your plan",
				"max_file_size_bytes": tooLarge.MaxFileSizeBytes,
			})
		case writeSendMeQuotaResponse(w, err):
			return
		default:
			logger.FromContext(r.Context()).Errorw("initializing send-me upload", "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "", "internal_error")
		}
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "created_upload_id", map[string]any{
		"upload_id":  result.UploadId,
		"chunk_size": result.ChunkSize,
	})
}

// publicSendMeUploadPart uploads one chunk of a public send-me multipart upload.
// @Summary Upload send-me multipart part
// @Description Uploads one raw chunk for a send-me multipart upload. POST is the canonical method; PUT is also accepted.
// @Tags Send-Me Links
// @Accept application/octet-stream
// @Produce json
// @Param token path string true "Send-me link token"
// @Param upload_id path string true "Multipart upload ID"
// @Param part_id path int true "Part number starting at 1"
// @Param part body string true "Raw chunk bytes" Format(binary)
// @Success 200 {object} APIResponse[MultipartUploadPartResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 410 {object} ErrorResponse
// @Router /api/send-me/{token}/uploads/{upload_id}/parts/{part_id} [post]
func (s *CoreHandlers) publicSendMeUploadPart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	uploadID := strings.TrimSpace(chi.URLParam(r, "upload_id"))
	if uploadID == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		return
	}
	if r.ContentLength <= 0 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_part_size", "")
		return
	}
	partID, err := strconv.Atoi(chi.URLParam(r, "part_id"))
	if err != nil || partID <= 0 || partID > math.MaxInt32 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_part_number", "")
		return
	}
	result, err := s.sendMe.UploadSendMePart(r.Context(), chi.URLParam(r, "token"), uploadID, int32(partID), r.Body, r.ContentLength)
	if err != nil {
		if writeSendMeLinkError(w, err) {
			return
		}
		switch {
		case errors.Is(err, service.ErrSendMeLinkUploadNotFound):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		case errors.Is(err, service.ErrSendMeLinkInvalidPartNumber):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_part_number", "")
		case errors.Is(err, service.ErrSendMeLinkInvalidPartSize):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_part_size", "")
		default:
			logger.FromContext(r.Context()).Errorw("uploading send-me multipart part", "upload_id", uploadID, "error", err)
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "error_uploading_part", "")
		}
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "uploaded_chunk", result)
}

// publicSendMeCompleteUpload completes a public send-me multipart upload.
// @Summary Complete send-me upload
// @Description Finalizes a send-me multipart upload, publishes a file version in the link destination folder (workspace or personal storage), and records upload history.
// @Tags Send-Me Links
// @Produce json
// @Param token path string true "Send-me link token"
// @Param upload_id path string true "Multipart upload ID"
// @Success 200 {object} APIResponse[MultipartUploadCompleteResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 410 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Failure 501 {object} ErrorResponse
// @Router /api/send-me/{token}/uploads/{upload_id}/complete [post]
func (s *CoreHandlers) publicSendMeCompleteUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	uploadID := strings.TrimSpace(chi.URLParam(r, "upload_id"))
	if uploadID == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		return
	}
	result, err := s.sendMe.CompleteSendMeUpload(r.Context(), chi.URLParam(r, "token"), uploadID)
	if err != nil {
		if writeSendMeLinkError(w, err) {
			return
		}
		if writeSendMeQuotaResponse(w, err) {
			return
		}
		switch {
		case errors.Is(err, service.ErrSendMeLinkUploadNotFound):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		case errors.Is(err, service.ErrMultipartUploadIncomplete):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "multipart_upload_incomplete", "")
		case errors.Is(err, service.ErrMultipartUploadClosed):
			pkg.WriteJSONResponse(w, http.StatusConflict, "multipart_upload_closed", "")
		case errors.Is(err, service.ErrMultipartUploadUnsupported):
			pkg.WriteJSONResponse(w, http.StatusNotImplemented, "multipart_upload_not_supported", "")
		case errors.Is(err, storagetypes.ErrFileAlreadyExists):
			pkg.WriteJSONResponse(w, http.StatusConflict, "file_already_exists", "")
		case errors.Is(err, service.ErrWsForbidden):
			pkg.WriteJSONResponse(w, http.StatusForbidden, "", "forbidden")
		default:
			logger.FromContext(r.Context()).Errorw("completing send-me upload", "upload_id", uploadID, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "error_completing_upload", "")
		}
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "upload_completed", result)
}

// publicSendMeAbortUpload aborts a public send-me multipart upload.
// @Summary Abort send-me upload
// @Description Aborts an incomplete send-me multipart upload and releases its uploaded parts.
// @Tags Send-Me Links
// @Produce json
// @Param token path string true "Send-me link token"
// @Param upload_id path string true "Multipart upload ID"
// @Success 200 {object} APIResponse[MultipartUploadAbortResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 404 {object} ErrorResponse
// @Failure 410 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Failure 501 {object} ErrorResponse
// @Router /api/send-me/{token}/uploads/{upload_id} [delete]
func (s *CoreHandlers) publicSendMeAbortUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		pkg.WriteJSONResponse(w, http.StatusMethodNotAllowed, "", "method_not_allowed")
		return
	}
	uploadID := strings.TrimSpace(chi.URLParam(r, "upload_id"))
	if uploadID == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		return
	}
	result, err := s.sendMe.AbortSendMeUpload(r.Context(), chi.URLParam(r, "token"), uploadID)
	if err != nil {
		if writeSendMeLinkError(w, err) {
			return
		}
		switch {
		case errors.Is(err, service.ErrSendMeLinkUploadNotFound):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		case errors.Is(err, service.ErrMultipartUploadUnsupported):
			pkg.WriteJSONResponse(w, http.StatusNotImplemented, "multipart_upload_not_supported", "")
		default:
			logger.FromContext(r.Context()).Errorw("aborting send-me upload", "upload_id", uploadID, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "error_aborting_upload", "")
		}
		return
	}
	pkg.WriteJSONResponse(w, http.StatusOK, "upload_aborted", result)
}

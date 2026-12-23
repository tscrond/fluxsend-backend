package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/service"
	pkg "github.com/tscrond/fluxsend-backend/pkg"
)

type CreateUploadRequest struct {
	Filename    string `json:"filename" binding:"required" example:"report.pdf"`
	Size        int64  `json:"size" binding:"required" example:"104857600"`
	ContentType string `json:"content_type" example:"application/pdf"`
	Folder      string `json:"folder" example:"documents"`
}

func (s *CoreHandlers) ensureUploadBucket(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, userID, ok := parseAuthorizedUserUUID(r); ok {
			if err := s.bucketHandler.CreateBucketIfNotExists(r.Context(), userID.String()); err != nil {
				logger.FromContext(r.Context()).Warnw("failed to ensure storage bucket before upload", "user", userID, "error", err)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// uploadInitHandler initializes a resumable multipart upload.
// @Summary Initialize personal file multipart upload
// @Description Creates an upload session for a personal file and returns the upload ID and recommended chunk size.
// @Tags Files
// @Accept json
// @Produce json
// @Param request body CreateUploadRequest true "Multipart upload initialization request"
// @Success 200 {object} APIResponse[MultipartUploadInitResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 413 {object} ErrorResponse
// @Failure 429 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Router /api/files/uploads [post]
func (s *CoreHandlers) uploadInitHandler(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "bad_request", "")
		return
	}

	var req CreateUploadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_request", "")
		return
	}

	if req.Size <= 0 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_file_size", "")
		return
	}

	authUserWithPlan, ok := parseAuthorizedUserWithPlan(r)
	if !ok {
		log.Errorw("failed to retrieve user data")
		pkg.WriteJSONResponse(w, http.StatusForbidden, "forbidden", "")
		return
	}

	// Enforce per-file size limit
	if authUserWithPlan.UserPlan.MaxFileSizeBytes > 0 && req.Size > authUserWithPlan.UserPlan.MaxFileSizeBytes {
		s.metrics.RecordUploadSession("private", "failed")
		log.Warnw("plan limit: file too large",
			"user", authUserWithPlan.AuthorizedUserInfo.UserID,
			"plan", authUserWithPlan.UserPlan.PlanName,
			"limit", authUserWithPlan.UserPlan.MaxFileSizeBytes,
			"file", req.Filename,
			"size", req.Size,
		)
		pkg.WriteJSONResponse(w, http.StatusRequestEntityTooLarge, "file_too_large", map[string]any{
			"msg":                 "File exceeds the maximum allowed size for your plan",
			"max_file_size_bytes": authUserWithPlan.UserPlan.MaxFileSizeBytes,
		})
		return
	}

	userUUID := uuid.MustParse(authUserWithPlan.AuthorizedUserInfo.UserID)
	fileName := req.Filename
	if req.Folder != "" {
		fileName = req.Folder + "/" + req.Filename
	}
	// enforce plan limits on uploads
	if exceedInfo, err := s.validateClassicUploadPlan(r.Context(), userUUID, authUserWithPlan.UserPlan, fileName, req.Size); err != nil {
		if writeStorageQuotaResponse(w, err) {
			s.metrics.RecordUploadSession("private", "failed")
			return
		}
		if errors.Is(err, ErrFileLimitExceeded) || errors.Is(err, ErrStorageQuotaExceeded) || errors.Is(err, ErrDailyUploadLimitExceeded) {
			s.metrics.RecordUploadSession("private", "failed")
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", exceedInfo)
		} else {
			s.metrics.RecordUploadSession("private", "failed")
			log.Errorw("upload quota check failed", "user", userUUID, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		}
		return
	}

	// CreateUploadIdParams object
	params := &filedata.CreateUploadIdParams{
		OwnerUserID: uuid.MustParse(authUserWithPlan.UserID),
		FileName:    req.Filename,
		Folder:      req.Folder,
		ContentType: req.ContentType,
		Size:        req.Size,
	}
	uploadResponse, err := s.files.CreateUploadWithId(r.Context(), params)
	if err != nil {
		s.metrics.RecordUploadSession("private", "failed")
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "failed_creating_upload_id", "")
		return
	}
	s.metrics.RecordUploadSession("private", "initiated")

	pkg.WriteJSONResponse(w, http.StatusOK, "created_upload_id", map[string]any{
		"upload_id":  uploadResponse.UploadId,
		"chunk_size": uploadResponse.ChunkSize,
	})
}

// uploadPartHandler uploads one chunk of a resumable multipart upload.
// @Summary Upload personal file multipart part
// @Description Uploads one raw chunk for a personal multipart upload. Chunks may be uploaded concurrently and must use part numbers starting at 1. POST is the canonical method; PUT is also accepted.
// @Tags Files
// @Accept application/octet-stream
// @Produce json
// @Param upload_id path string true "Multipart upload ID"
// @Param part_id path int true "Part number starting at 1"
// @Param part body string true "Raw chunk bytes" Format(binary)
// @Success 200 {object} APIResponse[MultipartUploadPartResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Router /api/files/uploads/{upload_id}/parts/{part_id} [post]
func (s *CoreHandlers) uploadPartHandler(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "bad_request", "")
		return
	}

	_, userID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusForbidden, "authorization_failed", "")
		return
	}

	uploadId := strings.TrimSpace(chi.URLParam(r, "upload_id"))
	if uploadId == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		return
	}

	if r.ContentLength <= 0 {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_part_size", "")
		return
	}

	partIdStr := chi.URLParam(r, "part_id")
	partId, err := strconv.Atoi(partIdStr)
	if err != nil || partId <= 0 {
		log.Errorw("invalid part number", "part_id", partIdStr, "error", err)
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_part_number", "")
		return
	}

	result, err := s.files.UploadPart(
		r.Context(),
		uploadId,
		userID,
		int32(partId),
		r.Body,
		r.ContentLength,
	)
	if err != nil {
		s.metrics.RecordUploadPart("private", "failed")
		if errors.Is(err, service.ErrAccessDenied) {
			pkg.WriteJSONResponse(w, http.StatusForbidden, "access_denied", "")
			return
		}
		pkg.WriteJSONResponse(
			w,
			http.StatusBadRequest,
			"error_uploading_part",
			"",
		)
		return
	}
	s.metrics.RecordUploadPart("private", "completed")
	s.metrics.AddUploadBytes("private", r.ContentLength)

	pkg.WriteJSONResponse(w, http.StatusOK, "uploaded_chunk", result)
}

// completeUploadHandler finalizes a resumable multipart upload.
// @Summary Complete personal file multipart upload
// @Description Finalizes a personal multipart upload after all parts have been uploaded and creates the file.
// @Tags Files
// @Produce json
// @Param upload_id path string true "Multipart upload ID"
// @Success 200 {object} APIResponse[MultipartUploadCompleteResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Failure 501 {object} ErrorResponse
// @Router /api/files/uploads/{upload_id}/complete [post]
func (s *CoreHandlers) completeUploadHandler(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "bad_request", "")
		return
	}

	_, userID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusForbidden, "authorization_failed", "")
		return
	}

	uploadId := chi.URLParam(r, "upload_id")
	if strings.TrimSpace(uploadId) == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		return
	}

	result, err := s.files.CompleteUpload(r.Context(), uploadId, userID)
	if err != nil {
		s.metrics.RecordUploadSession("private", "failed")
		if writeServiceQuotaResponse(w, err) {
			return
		}
		switch {
		case errors.Is(err, service.ErrAccessDenied):
			pkg.WriteJSONResponse(w, http.StatusForbidden, "access_denied", "")
		case errors.Is(err, service.ErrMultipartUploadIncomplete):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "multipart_upload_incomplete", "")
		case errors.Is(err, service.ErrMultipartUploadClosed):
			pkg.WriteJSONResponse(w, http.StatusConflict, "multipart_upload_closed", "")
		case errors.Is(err, service.ErrMultipartUploadUnsupported):
			pkg.WriteJSONResponse(w, http.StatusNotImplemented, "multipart_upload_not_supported", "")
		case errors.Is(err, storagetypes.ErrFileAlreadyExists):
			pkg.WriteJSONResponse(w, http.StatusConflict, "file_already_exists", "")
		case strings.Contains(err.Error(), "invalid_upload_id"):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		default:
			log.Errorw("error completing multipart upload", "upload_id", uploadId, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "error_completing_upload", "")
		}
		return
	}
	s.metrics.RecordUploadSession("private", "completed")
	s.metrics.RecordFileUploaded("private")

	pkg.WriteJSONResponse(w, http.StatusOK, "upload_completed", result)
}

// abortUploadHandler aborts a resumable multipart upload.
// @Summary Abort personal file multipart upload
// @Description Aborts an incomplete personal multipart upload and releases its uploaded parts.
// @Tags Files
// @Produce json
// @Param upload_id path string true "Multipart upload ID"
// @Success 200 {object} APIResponse[MultipartUploadAbortResponseData]
// @Failure 400 {object} ErrorResponse
// @Failure 403 {object} ErrorResponse
// @Failure 500 {object} ErrorResponse
// @Failure 501 {object} ErrorResponse
// @Router /api/files/uploads/{upload_id} [delete]
func (s *CoreHandlers) abortUploadHandler(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodDelete {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "bad_request", "")
		return
	}

	_, userID, ok := parseAuthorizedUserUUID(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusForbidden, "authorization_failed", "")
		return
	}

	uploadId := strings.TrimSpace(chi.URLParam(r, "upload_id"))
	if uploadId == "" {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		return
	}

	result, err := s.files.AbortUpload(r.Context(), uploadId, userID)
	if err != nil {
		s.metrics.RecordUploadSession("private", "failed")
		switch {
		case errors.Is(err, service.ErrAccessDenied):
			pkg.WriteJSONResponse(w, http.StatusForbidden, "access_denied", "")
		case errors.Is(err, service.ErrMultipartUploadUnsupported):
			pkg.WriteJSONResponse(w, http.StatusNotImplemented, "multipart_upload_not_supported", "")
		case strings.Contains(err.Error(), "invalid_upload_id"):
			pkg.WriteJSONResponse(w, http.StatusBadRequest, "invalid_upload_id", "")
		default:
			log.Errorw("error aborting multipart upload", "upload_id", uploadId, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "error_aborting_upload", "")
		}
		return
	}
	s.metrics.RecordUploadSession("private", "aborted")

	pkg.WriteJSONResponse(w, http.StatusOK, "upload_aborted", result)
}

// uploadHandler uploads a file to the user's personal storage.
// @Summary Upload a file
// @Description Uploads a file to the current user's personal storage and optionally stores it in a folder.
// @Tags Files
// @Accept multipart/form-data
// @Produce json
// @Param file formData file true "File to upload"
// @Param folder formData string false "Destination folder"
// @Success 200 {object} APIResponse[string]
// @Failure 400 {object} ErrorResponse
// @Failure 401 {object} ErrorResponse
// @Failure 409 {object} ErrorResponse
// @Router /api/files/upload [post]
func (s *CoreHandlers) uploadHandler(w http.ResponseWriter, r *http.Request) {
	log := logger.FromContext(r.Context())
	if r.Method != http.MethodPost {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "bad_request", "")
		return
	}

	authUserWithPlan, ok := parseAuthorizedUserWithPlan(r)
	if !ok {
		pkg.WriteJSONResponse(w, http.StatusForbidden, "failed_to_retrieve_user_data", "")
		return
	}

	authUser := authUserWithPlan.AuthorizedUserInfo
	userPlan := authUserWithPlan.UserPlan
	userUUID := authUser.UserID

	// Get file from request
	file, header, err := r.FormFile("file")
	if err != nil {
		pkg.WriteJSONResponse(w, http.StatusBadRequest, "failed_parsing_files", "")
		log.Errorw("failed to parse form file", "error", err)
		return
	}
	defer file.Close()

	// Enforce per-file size limit
	if userPlan.MaxFileSizeBytes > 0 && header.Size > userPlan.MaxFileSizeBytes {
		log.Warnw("plan limit: file too large",
			"user", userUUID,
			"plan", userPlan.PlanName,
			"limit", userPlan.MaxFileSizeBytes,
			"file", header.Filename,
			"size", header.Size,
		)
		pkg.WriteJSONResponse(w, http.StatusRequestEntityTooLarge, "file_too_large", map[string]any{
			"msg":                 "File exceeds the maximum allowed size for your plan",
			"max_file_size_bytes": userPlan.MaxFileSizeBytes,
		})
		return
	}

	// Get folder from request if provided
	folder := r.FormValue("folder")

	// Create fileData object
	fileData := filedata.NewFileData(file, header, folder)
	if fileData == nil {
		pkg.WriteJSONResponse(w, http.StatusInternalServerError, "invalid_file_data", "")
		return
	}
	fileData.OwnerUserID = uuid.MustParse(userUUID)

	fileName := header.Filename
	if folder != "" {
		fileName = folder + "/" + header.Filename
	}
	if exceedInfo, err := s.validateClassicUploadPlan(r.Context(), uuid.MustParse(userUUID), userPlan, fileName, header.Size); err != nil {
		if writeStorageQuotaResponse(w, err) {
			return
		}
		if errors.Is(err, ErrFileLimitExceeded) || errors.Is(err, ErrStorageQuotaExceeded) || errors.Is(err, ErrDailyUploadLimitExceeded) {
			pkg.WriteJSONResponse(w, http.StatusTooManyRequests, "exceeded_plan_limits", exceedInfo)
		} else {
			log.Errorw("upload quota check failed", "user", userUUID, "error", err)
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "internal_error", "")
		}
		return
	}

	if err := s.files.Upload(r.Context(), fileData); err != nil {
		if writeServiceQuotaResponse(w, err) {
			return
		}
		switch {
		case errors.Is(err, storagetypes.ErrFileAlreadyExists):
			pkg.WriteJSONResponse(w, http.StatusConflict, "File already exists", "")
		case errors.Is(err, storagetypes.ErrStorageUnavailable):
			pkg.WriteJSONResponse(w, http.StatusServiceUnavailable, "Storage unreachable", "")
		default:
			pkg.WriteJSONResponse(w, http.StatusInternalServerError, "Upload failed", "")
		}
		return
	}
	s.metrics.AddUploadBytes("private", header.Size)
	s.metrics.RecordFileUploaded("private")

	msg := fmt.Sprintf("Files uploaded successfully: %+v\n", fileData.RequestHeaders.Filename)

	pkg.WriteJSONResponse(w, http.StatusOK, "", msg)
}

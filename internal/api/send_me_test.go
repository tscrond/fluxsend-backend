package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/service"
)

func TestSendMeManagementHandlers_CreateListRevokeUploads(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	workspaceID, actorID, linkID := uuid.New(), uuid.New(), uuid.New()

	createReq := workspaceShareRouteRequest(http.MethodPost, "/workspaces", `{"destination_folder":"/Inbox","duration":"24h"}`,
		map[string]string{"workspace_id": workspaceID.String()})
	createReq = injectAuth(createReq, "owner@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.sendMe.EXPECT().CreateSendMeLink(gomock.Any(), service.SendMeLinkCreateInput{
		WorkspaceID: workspaceID, ActorID: actorID, ActorEmail: "owner@example.test",
		DestinationFolder: "/Inbox", Duration: "24h",
	}).Return(&service.SendMeLinkResult{
		ID: linkID, Scope: "workspace", WorkspaceID: &workspaceID, CreatedBy: actorID, CreatedByEmail: "owner@example.test",
		DestinationFolder: "/Inbox", SharingToken: "link-token", SharingLink: "https://app.example.test/send/link-token",
		Status: "active", UploadCount: 0,
	}, nil)
	createRec := httptest.NewRecorder()
	srv.createSendMeLink(createRec, createReq)
	assert.Equal(t, http.StatusCreated, createRec.Code)
	assert.Contains(t, createRec.Body.String(), `"sharing_token":"link-token"`)
	assert.Contains(t, createRec.Body.String(), `"status":"active"`)
	assert.Contains(t, createRec.Body.String(), `"scope":"workspace"`)

	listReq := workspaceShareRouteRequest(http.MethodGet, "/workspaces", "", map[string]string{"workspace_id": workspaceID.String()})
	listReq = injectAuth(listReq, "owner@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.sendMe.EXPECT().ListSendMeLinks(gomock.Any(), workspaceID, actorID).Return([]service.SendMeLinkResult{{
		ID: linkID, Scope: "workspace", WorkspaceID: &workspaceID, Status: "expired", UploadCount: 2,
	}}, nil)
	listRec := httptest.NewRecorder()
	srv.listSendMeLinks(listRec, listReq)
	assert.Equal(t, http.StatusOK, listRec.Code)
	assert.Contains(t, listRec.Body.String(), `"status":"expired"`)
	assert.Contains(t, listRec.Body.String(), `"upload_count":2`)

	revokeReq := workspaceShareRouteRequest(http.MethodPost, "/workspaces", "", map[string]string{
		"workspace_id": workspaceID.String(), "link_id": linkID.String(),
	})
	revokeReq = injectAuth(revokeReq, "owner@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.sendMe.EXPECT().RevokeSendMeLink(gomock.Any(), workspaceID, linkID, actorID).
		Return(&service.SendMeLinkResult{ID: linkID, Scope: "workspace", WorkspaceID: &workspaceID, Status: "revoked"}, nil)
	revokeRec := httptest.NewRecorder()
	srv.revokeSendMeLink(revokeRec, revokeReq)
	assert.Equal(t, http.StatusOK, revokeRec.Code)
	assert.Contains(t, revokeRec.Body.String(), "send_me_link_revoked")
	assert.Contains(t, revokeRec.Body.String(), `"status":"revoked"`)

	uploadsReq := workspaceShareRouteRequest(http.MethodGet, "/workspaces", "", map[string]string{
		"workspace_id": workspaceID.String(), "link_id": linkID.String(),
	})
	uploadsReq = injectAuth(uploadsReq, "owner@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.sendMe.EXPECT().ListSendMeLinkUploads(gomock.Any(), workspaceID, linkID, actorID).
		Return([]service.SendMeLinkUploadResult{{
			ID: uuid.New(), LinkID: linkID, FileName: "report.pdf", Size: 12,
			WorkspaceFileID: uuid.NewString(), FileVersionID: uuid.NewString(),
		}}, nil)
	uploadsRec := httptest.NewRecorder()
	srv.listSendMeLinkUploads(uploadsRec, uploadsReq)
	assert.Equal(t, http.StatusOK, uploadsRec.Code)
	assert.Contains(t, uploadsRec.Body.String(), `"file_name":"report.pdf"`)
}

func TestSendMeManagementHandlers_ErrorMappings(t *testing.T) {
	workspaceID, actorID, linkID := uuid.New(), uuid.New(), uuid.New()

	t.Run("create invalid folder", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/workspaces", `{"destination_folder":"bad"}`,
			map[string]string{"workspace_id": workspaceID.String()})
		req = injectAuth(req, "owner@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().CreateSendMeLink(gomock.Any(), gomock.Any()).Return(nil, service.ErrSendMeLinkInvalidDestinationFolder)
		rec := httptest.NewRecorder()
		srv.createSendMeLink(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid_destination_folder")
	})

	t.Run("create invalid duration", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/workspaces", `{"duration":"-1h"}`,
			map[string]string{"workspace_id": workspaceID.String()})
		req = injectAuth(req, "owner@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().CreateSendMeLink(gomock.Any(), gomock.Any()).Return(nil, service.ErrSendMeLinkInvalidDuration)
		rec := httptest.NewRecorder()
		srv.createSendMeLink(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid_duration")
	})

	t.Run("create forbidden", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/workspaces", `{}`,
			map[string]string{"workspace_id": workspaceID.String()})
		req = injectAuth(req, "viewer@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().CreateSendMeLink(gomock.Any(), gomock.Any()).Return(nil, service.ErrWsForbidden)
		rec := httptest.NewRecorder()
		srv.createSendMeLink(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code)
	})

	t.Run("list forbidden", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodGet, "/workspaces", "", map[string]string{"workspace_id": workspaceID.String()})
		req = injectAuth(req, "viewer@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().ListSendMeLinks(gomock.Any(), workspaceID, actorID).Return(nil, service.ErrWsForbidden)
		rec := httptest.NewRecorder()
		srv.listSendMeLinks(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code)
	})

	t.Run("revoke not found and forbidden", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
			code int
		}{
			{name: "not found", err: service.ErrSendMeLinkNotFound, code: http.StatusNotFound},
			{name: "forbidden", err: service.ErrWsForbidden, code: http.StatusForbidden},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				srv, deps := newTestServer(ctrl)
				req := workspaceShareRouteRequest(http.MethodPost, "/workspaces", "", map[string]string{
					"workspace_id": workspaceID.String(), "link_id": linkID.String(),
				})
				req = injectAuth(req, "owner@example.test", actorID.String(), defaultPlan(uuid.NewString()))
				deps.sendMe.EXPECT().RevokeSendMeLink(gomock.Any(), workspaceID, linkID, actorID).Return(nil, tc.err)
				rec := httptest.NewRecorder()
				srv.revokeSendMeLink(rec, req)
				assert.Equal(t, tc.code, rec.Code)
				if tc.code == http.StatusNotFound {
					assert.Contains(t, rec.Body.String(), "send_me_link_not_found")
				}
			})
		}
	})

	t.Run("uploads not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodGet, "/workspaces", "", map[string]string{
			"workspace_id": workspaceID.String(), "link_id": linkID.String(),
		})
		req = injectAuth(req, "owner@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().ListSendMeLinkUploads(gomock.Any(), workspaceID, linkID, actorID).Return(nil, service.ErrSendMeLinkNotFound)
		rec := httptest.NewRecorder()
		srv.listSendMeLinkUploads(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Contains(t, rec.Body.String(), "send_me_link_not_found")
	})
}

func TestPublicSendMeHandlers_InfoAndUploadFlow(t *testing.T) {
	t.Run("info success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodGet, "/send-me/info/token", "", map[string]string{"token": "token"})
		deps.sendMe.EXPECT().GetPublicSendMeInfo(gomock.Any(), "token").Return(&service.SendMePublicInfo{
			Status: "active", Scope: "workspace", DestinationFolder: "/Inbox", WorkspaceName: "Team", MaxFileSizeBytes: 1024,
		}, nil)
		rec := httptest.NewRecorder()
		srv.publicSendMeInfo(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), `"scope":"workspace"`)
		assert.Contains(t, rec.Body.String(), `"destination_folder":"/Inbox"`)
		assert.Contains(t, rec.Body.String(), `"max_file_size_bytes":1024`)
		assert.NotContains(t, rec.Body.String(), "files")
	})

	t.Run("info unknown token", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodGet, "/send-me/info/missing", "", map[string]string{"token": "missing"})
		deps.sendMe.EXPECT().GetPublicSendMeInfo(gomock.Any(), "missing").Return(nil, service.ErrSendMeLinkNotFound)
		rec := httptest.NewRecorder()
		srv.publicSendMeInfo(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Contains(t, rec.Body.String(), "send_me_link_not_found")
	})

	t.Run("upload init ignores client folder", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads",
			`{"filename":"photo.png","size":10,"content_type":"image/png","folder":"/evil"}`,
			map[string]string{"token": "token"})
		deps.sendMe.EXPECT().InitSendMeUpload(gomock.Any(), "token", service.SendMeUploadInitInput{
			FileName: "photo.png", ContentType: "image/png", Size: 10,
		}).Return(&filedata.CreateUploadIdResponse{UploadId: "upload-1", ChunkSize: 8}, nil)
		rec := httptest.NewRecorder()
		srv.publicSendMeUploadInit(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "created_upload_id")
		assert.Contains(t, rec.Body.String(), `"upload_id":"upload-1"`)
		assert.Contains(t, rec.Body.String(), `"chunk_size":8`)
	})

	initErrors := []struct {
		name string
		err  error
		code int
		msg  string
	}{
		{name: "unknown link", err: service.ErrSendMeLinkNotFound, code: http.StatusNotFound, msg: "send_me_link_not_found"},
		{name: "expired link", err: service.ErrSendMeLinkExpired, code: http.StatusGone, msg: "send_me_link_expired"},
		{name: "revoked link", err: service.ErrSendMeLinkRevoked, code: http.StatusGone, msg: "send_me_link_revoked"},
		{name: "invalid size", err: service.ErrSendMeLinkInvalidFileSize, code: http.StatusBadRequest, msg: "invalid_file_size"},
		{name: "invalid name", err: service.ErrSendMeLinkInvalidFileName, code: http.StatusBadRequest, msg: "invalid_file_name"},
		{name: "file too large", err: &service.SendMeFileTooLargeError{MaxFileSizeBytes: 100}, code: http.StatusRequestEntityTooLarge, msg: "file_too_large"},
		{name: "file quota", err: service.ErrWorkspaceFileQuotaExceeded, code: http.StatusTooManyRequests, msg: "exceeded_plan_limits"},
		{name: "storage quota", err: service.ErrWorkspaceStorageQuotaExceeded, code: http.StatusTooManyRequests, msg: "exceeded_plan_limits"},
	}
	for _, tc := range initErrors {
		t.Run("upload init "+tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads",
				`{"filename":"photo.png","size":10}`, map[string]string{"token": "token"})
			deps.sendMe.EXPECT().InitSendMeUpload(gomock.Any(), "token", gomock.Any()).Return(nil, tc.err)
			rec := httptest.NewRecorder()
			srv.publicSendMeUploadInit(rec, req)
			assert.Equal(t, tc.code, rec.Code)
			assert.Contains(t, rec.Body.String(), `"msg":"`+tc.msg+`"`)
			if tc.msg == "file_too_large" {
				assert.Contains(t, rec.Body.String(), `"max_file_size_bytes":100`)
			}
			if tc.msg == "exceeded_plan_limits" {
				assert.Contains(t, rec.Body.String(), `"msg":"`)
			}
		})
	}
}

func TestPublicSendMeHandlers_PartCompleteAbort(t *testing.T) {
	t.Run("part success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		uploadID := uuid.NewString()
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads/"+uploadID+"/parts/1",
			"part", map[string]string{"token": "token", "upload_id": uploadID, "part_id": "1"})
		deps.sendMe.EXPECT().UploadSendMePart(gomock.Any(), "token", uploadID, int32(1), gomock.Any(), int64(4)).
			Return(&filedata.UploadPartResult{PartNumber: 1, Size: 4, StorageMetadata: map[string]any{"etag": "e"}}, nil)
		rec := httptest.NewRecorder()
		srv.publicSendMeUploadPart(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "uploaded_chunk")
		assert.Contains(t, rec.Body.String(), `"part_number":1`)
	})

	t.Run("part pre-validation", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, _ := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads/u/parts/0",
			"part", map[string]string{"token": "token", "upload_id": "u", "part_id": "0"})
		rec := httptest.NewRecorder()
		srv.publicSendMeUploadPart(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid_part_number")

		emptyBodyReq := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads/u/parts/1",
			"", map[string]string{"token": "token", "upload_id": "u", "part_id": "1"})
		emptyRec := httptest.NewRecorder()
		srv.publicSendMeUploadPart(emptyRec, emptyBodyReq)
		assert.Equal(t, http.StatusBadRequest, emptyRec.Code)
		assert.Contains(t, emptyRec.Body.String(), "invalid_part_size")

		noUploadReq := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads//parts/1",
			"part", map[string]string{"token": "token", "upload_id": "", "part_id": "1"})
		noUploadRec := httptest.NewRecorder()
		srv.publicSendMeUploadPart(noUploadRec, noUploadReq)
		assert.Equal(t, http.StatusBadRequest, noUploadRec.Code)
		assert.Contains(t, noUploadRec.Body.String(), "invalid_upload_id")
	})

	partErrors := []struct {
		name string
		err  error
		code int
		msg  string
	}{
		{name: "unknown link", err: service.ErrSendMeLinkNotFound, code: http.StatusNotFound, msg: "send_me_link_not_found"},
		{name: "expired link", err: service.ErrSendMeLinkExpired, code: http.StatusGone, msg: "send_me_link_expired"},
		{name: "revoked link", err: service.ErrSendMeLinkRevoked, code: http.StatusGone, msg: "send_me_link_revoked"},
		{name: "invalid upload", err: service.ErrSendMeLinkUploadNotFound, code: http.StatusBadRequest, msg: "invalid_upload_id"},
		{name: "invalid part number", err: service.ErrSendMeLinkInvalidPartNumber, code: http.StatusBadRequest, msg: "invalid_part_number"},
		{name: "invalid part size", err: service.ErrSendMeLinkInvalidPartSize, code: http.StatusBadRequest, msg: "invalid_part_size"},
		{name: "part upload failed", err: service.ErrMultipartUploadClosed, code: http.StatusBadRequest, msg: "error_uploading_part"},
	}
	for _, tc := range partErrors {
		t.Run("part "+tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			req := workspaceShareRouteRequest(http.MethodPut, "/send-me/token/uploads/u/parts/1",
				"part", map[string]string{"token": "token", "upload_id": "u", "part_id": "1"})
			deps.sendMe.EXPECT().UploadSendMePart(gomock.Any(), "token", "u", int32(1), gomock.Any(), int64(4)).
				Return(nil, tc.err)
			rec := httptest.NewRecorder()
			srv.publicSendMeUploadPart(rec, req)
			assert.Equal(t, tc.code, rec.Code)
			assert.Contains(t, rec.Body.String(), `"msg":"`+tc.msg+`"`)
		})
	}

	t.Run("complete success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads/upload-1/complete",
			"", map[string]string{"token": "token", "upload_id": "upload-1"})
		deps.sendMe.EXPECT().CompleteSendMeUpload(gomock.Any(), "token", "upload-1").
			Return(&filedata.CompleteUploadResult{UploadId: "upload-1", FileName: "report.pdf", Md5Checksum: "abc", Size: 12}, nil)
		rec := httptest.NewRecorder()
		srv.publicSendMeCompleteUpload(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "upload_completed")
		assert.Contains(t, rec.Body.String(), `"file_name":"report.pdf"`)
	})

	completeErrors := []struct {
		name string
		err  error
		code int
		msg  string
	}{
		{name: "unknown link", err: service.ErrSendMeLinkNotFound, code: http.StatusNotFound, msg: "send_me_link_not_found"},
		{name: "expired link", err: service.ErrSendMeLinkExpired, code: http.StatusGone, msg: "send_me_link_expired"},
		{name: "revoked link", err: service.ErrSendMeLinkRevoked, code: http.StatusGone, msg: "send_me_link_revoked"},
		{name: "invalid upload", err: service.ErrSendMeLinkUploadNotFound, code: http.StatusBadRequest, msg: "invalid_upload_id"},
		{name: "incomplete", err: service.ErrMultipartUploadIncomplete, code: http.StatusBadRequest, msg: "multipart_upload_incomplete"},
		{name: "closed", err: service.ErrMultipartUploadClosed, code: http.StatusConflict, msg: "multipart_upload_closed"},
		{name: "unsupported", err: service.ErrMultipartUploadUnsupported, code: http.StatusNotImplemented, msg: "multipart_upload_not_supported"},
		{name: "file quota", err: service.ErrWorkspaceFileQuotaExceeded, code: http.StatusTooManyRequests, msg: "exceeded_plan_limits"},
		{name: "storage quota", err: service.ErrWorkspaceStorageQuotaExceeded, code: http.StatusTooManyRequests, msg: "exceeded_plan_limits"},
	}
	for _, tc := range completeErrors {
		t.Run("complete "+tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads/upload-1/complete",
				"", map[string]string{"token": "token", "upload_id": "upload-1"})
			deps.sendMe.EXPECT().CompleteSendMeUpload(gomock.Any(), "token", "upload-1").Return(nil, tc.err)
			rec := httptest.NewRecorder()
			srv.publicSendMeCompleteUpload(rec, req)
			assert.Equal(t, tc.code, rec.Code)
			assert.Contains(t, rec.Body.String(), `"msg":"`+tc.msg+`"`)
		})
	}

	t.Run("abort success", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodDelete, "/send-me/token/uploads/upload-1",
			"", map[string]string{"token": "token", "upload_id": "upload-1"})
		deps.sendMe.EXPECT().AbortSendMeUpload(gomock.Any(), "token", "upload-1").
			Return(&filedata.AbortUploadResult{UploadId: "upload-1", Status: "aborted", UploadedSize: 4}, nil)
		rec := httptest.NewRecorder()
		srv.publicSendMeAbortUpload(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "upload_aborted")
		assert.Contains(t, rec.Body.String(), `"status":"aborted"`)
	})

	abortErrors := []struct {
		name string
		err  error
		code int
		msg  string
	}{
		{name: "expired link", err: service.ErrSendMeLinkExpired, code: http.StatusGone, msg: "send_me_link_expired"},
		{name: "invalid upload", err: service.ErrSendMeLinkUploadNotFound, code: http.StatusBadRequest, msg: "invalid_upload_id"},
		{name: "unsupported", err: service.ErrMultipartUploadUnsupported, code: http.StatusNotImplemented, msg: "multipart_upload_not_supported"},
		{name: "unexpected", err: errors.New("boom"), code: http.StatusInternalServerError, msg: "error_aborting_upload"},
	}
	for _, tc := range abortErrors {
		t.Run("abort "+tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			req := workspaceShareRouteRequest(http.MethodDelete, "/send-me/token/uploads/upload-1",
				"", map[string]string{"token": "token", "upload_id": "upload-1"})
			deps.sendMe.EXPECT().AbortSendMeUpload(gomock.Any(), "token", "upload-1").Return(nil, tc.err)
			rec := httptest.NewRecorder()
			srv.publicSendMeAbortUpload(rec, req)
			assert.Equal(t, tc.code, rec.Code)
			assert.Contains(t, rec.Body.String(), `"msg":"`+tc.msg+`"`)
		})
	}
}

func TestSendMeRoutes_PublicBypassAuthAndManagementProtected(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	deps.sendMe.EXPECT().GetPublicSendMeInfo(gomock.Any(), "token").
		Return(&service.SendMePublicInfo{Status: "active", DestinationFolder: "/"}, nil)

	req := httptest.NewRequest(http.MethodGet, "/send-me/info/token", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Response service.SendMePublicInfo `json:"response"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "active", body.Response.Status)

	protectedReq := httptest.NewRequest(http.MethodGet, "/workspaces/"+uuid.NewString()+"/send-me-links", nil)
	protectedRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(protectedRec, protectedReq)
	assert.Equal(t, http.StatusForbidden, protectedRec.Code)

	// Part routes accept both POST and PUT without authentication.
	deps.sendMe.EXPECT().UploadSendMePart(gomock.Any(), "token", "u", int32(1), gomock.Any(), int64(4)).
		Return(nil, service.ErrSendMeLinkExpired)
	putReq := httptest.NewRequest(http.MethodPut, "/send-me/token/uploads/u/parts/1", strings.NewReader("part"))
	putRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(putRec, putReq)
	assert.Equal(t, http.StatusGone, putRec.Code)
	assert.Contains(t, putRec.Body.String(), "send_me_link_expired")
}

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/service"
)

func personalFileIDPtr(id int32) *int32 {
	return &id
}

func TestPersonalSendMeManagementHandlers_CreateListRevokeUploads(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	actorID, linkID := uuid.New(), uuid.New()

	createReq := workspaceShareRouteRequest(http.MethodPost, "/send-me-links",
		`{"destination_folder":"/Inbox","duration":"24h"}`, nil)
	createReq = injectAuth(createReq, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.sendMe.EXPECT().CreatePersonalSendMeLink(
		gomock.Any(), actorID, "me@example.test", "/Inbox", "24h",
	).Return(&service.SendMeLinkResult{
		ID: linkID, Scope: "personal", CreatedBy: actorID, CreatedByEmail: "me@example.test",
		DestinationFolder: "/Inbox", SharingToken: "token",
		SharingLink: "https://app.example.test/send/token", Status: "active", UploadCount: 0,
	}, nil)
	createRec := httptest.NewRecorder()
	srv.createPersonalSendMeLink(createRec, createReq)
	assert.Equal(t, http.StatusCreated, createRec.Code)
	assert.Contains(t, createRec.Body.String(), `"scope":"personal"`)
	assert.Contains(t, createRec.Body.String(), `"sharing_token":"token"`)
	assert.Contains(t, createRec.Body.String(), `"upload_count":0`)
	assert.NotContains(t, createRec.Body.String(), `"workspace_id"`)

	listReq := workspaceShareRouteRequest(http.MethodGet, "/send-me-links", "", nil)
	listReq = injectAuth(listReq, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.sendMe.EXPECT().ListPersonalSendMeLinks(gomock.Any(), actorID).Return([]service.SendMeLinkResult{
		{ID: linkID, Scope: "personal", Status: "expired", UploadCount: 2},
	}, nil)
	listRec := httptest.NewRecorder()
	srv.listPersonalSendMeLinks(listRec, listReq)
	assert.Equal(t, http.StatusOK, listRec.Code)
	assert.Contains(t, listRec.Body.String(), `"scope":"personal"`)
	assert.Contains(t, listRec.Body.String(), `"status":"expired"`)
	assert.Contains(t, listRec.Body.String(), `"upload_count":2`)
	assert.NotContains(t, listRec.Body.String(), `"workspace_id"`)

	revokeReq := workspaceShareRouteRequest(http.MethodPost, "/send-me-links", "",
		map[string]string{"link_id": linkID.String()})
	revokeReq = injectAuth(revokeReq, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.sendMe.EXPECT().RevokePersonalSendMeLink(gomock.Any(), linkID, actorID).
		Return(&service.SendMeLinkResult{ID: linkID, Scope: "personal", Status: "revoked"}, nil)
	revokeRec := httptest.NewRecorder()
	srv.revokePersonalSendMeLink(revokeRec, revokeReq)
	assert.Equal(t, http.StatusOK, revokeRec.Code)
	assert.Contains(t, revokeRec.Body.String(), "send_me_link_revoked")
	assert.Contains(t, revokeRec.Body.String(), `"status":"revoked"`)

	uploadsReq := workspaceShareRouteRequest(http.MethodGet, "/send-me-links", "",
		map[string]string{"link_id": linkID.String()})
	uploadsReq = injectAuth(uploadsReq, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.sendMe.EXPECT().ListPersonalSendMeLinkUploads(gomock.Any(), linkID, actorID).
		Return([]service.SendMeLinkUploadResult{{
			ID: uuid.New(), LinkID: linkID, FileName: "report.pdf", Size: 12,
			PersonalFileID: personalFileIDPtr(7), FileVersionID: uuid.NewString(),
		}}, nil)
	uploadsRec := httptest.NewRecorder()
	srv.listPersonalSendMeLinkUploads(uploadsRec, uploadsReq)
	assert.Equal(t, http.StatusOK, uploadsRec.Code)
	assert.Contains(t, uploadsRec.Body.String(), `"file_name":"report.pdf"`)
	assert.Contains(t, uploadsRec.Body.String(), `"personal_file_id":7`)
	assert.NotContains(t, uploadsRec.Body.String(), `"workspace_file_id"`)
}

func TestPersonalSendMeManagementHandlers_ErrorMappings(t *testing.T) {
	actorID, linkID := uuid.New(), uuid.New()

	t.Run("create invalid folder", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me-links", `{"destination_folder":"bad"}`, nil)
		req = injectAuth(req, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().CreatePersonalSendMeLink(gomock.Any(), actorID, "me@example.test", "bad", "").
			Return(nil, service.ErrSendMeLinkInvalidDestinationFolder)
		rec := httptest.NewRecorder()
		srv.createPersonalSendMeLink(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid_destination_folder")
	})

	t.Run("create invalid duration", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me-links", `{"duration":"-1h"}`, nil)
		req = injectAuth(req, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().CreatePersonalSendMeLink(gomock.Any(), actorID, "me@example.test", "", "-1h").
			Return(nil, service.ErrSendMeLinkInvalidDuration)
		rec := httptest.NewRecorder()
		srv.createPersonalSendMeLink(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid_duration")
	})

	t.Run("create unauthorized", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, _ := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me-links", `{}`, nil)
		rec := httptest.NewRecorder()
		srv.createPersonalSendMeLink(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Contains(t, rec.Body.String(), "unauthorized")
	})

	t.Run("list unauthorized", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, _ := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodGet, "/send-me-links", "", nil)
		rec := httptest.NewRecorder()
		srv.listPersonalSendMeLinks(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("revoke not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me-links", "",
			map[string]string{"link_id": linkID.String()})
		req = injectAuth(req, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().RevokePersonalSendMeLink(gomock.Any(), linkID, actorID).
			Return(nil, service.ErrSendMeLinkNotFound)
		rec := httptest.NewRecorder()
		srv.revokePersonalSendMeLink(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Contains(t, rec.Body.String(), "send_me_link_not_found")
	})

	t.Run("revoke invalid link id", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, _ := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me-links", "",
			map[string]string{"link_id": "not-a-uuid"})
		req = injectAuth(req, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		rec := httptest.NewRecorder()
		srv.revokePersonalSendMeLink(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid_link_id")
	})

	t.Run("uploads not found", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodGet, "/send-me-links", "",
			map[string]string{"link_id": linkID.String()})
		req = injectAuth(req, "me@example.test", actorID.String(), defaultPlan(uuid.NewString()))
		deps.sendMe.EXPECT().ListPersonalSendMeLinkUploads(gomock.Any(), linkID, actorID).
			Return(nil, service.ErrSendMeLinkNotFound)
		rec := httptest.NewRecorder()
		srv.listPersonalSendMeLinkUploads(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Contains(t, rec.Body.String(), "send_me_link_not_found")
	})
}

func TestPersonalSendMeRoutes_ProtectedAndCLI(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "/send-me-links", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		assert.Equal(t, http.StatusForbidden, rec.Code)
	}

	ctrl = gomock.NewController(t)
	cliSrv, _ := newTestCLIServer(ctrl, "/api")
	req := httptest.NewRequest(http.MethodGet, "/api/send-me-links", nil)
	rec := httptest.NewRecorder()
	cliSrv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing_api_key")
}

func TestPublicSendMeHandlers_PersonalInfoAndQuotaErrors(t *testing.T) {
	t.Run("personal info includes scope and empty workspace name", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodGet, "/send-me/info/token", "",
			map[string]string{"token": "token"})
		deps.sendMe.EXPECT().GetPublicSendMeInfo(gomock.Any(), "token").Return(&service.SendMePublicInfo{
			Status: "active", Scope: "personal", DestinationFolder: "/Inbox",
			WorkspaceName: "", MaxFileSizeBytes: 2048,
		}, nil)
		rec := httptest.NewRecorder()
		srv.publicSendMeInfo(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), `"scope":"personal"`)
		assert.Contains(t, rec.Body.String(), `"destination_folder":"/Inbox"`)
		assert.Contains(t, rec.Body.String(), `"workspace_name":""`)
		assert.Contains(t, rec.Body.String(), `"max_file_size_bytes":2048`)
	})

	quotaCases := []struct {
		name string
		err  error
		msg  string
	}{
		{
			name: "file quota", err: service.ErrFileQuotaExceeded,
			msg: "You have reached the maximum number of files for your plan",
		},
		{
			name: "storage quota", err: service.ErrStorageQuotaExceeded,
			msg: "You have reached the maximum storage quota for your plan",
		},
		{
			name: "daily upload quota", err: service.ErrDailyUploadQuotaExceeded,
			msg: "You have reached the maximum number of daily uploads for your plan",
		},
	}
	for _, tc := range quotaCases {
		t.Run("init "+tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads",
				`{"filename":"photo.png","size":10}`, map[string]string{"token": "token"})
			deps.sendMe.EXPECT().InitSendMeUpload(gomock.Any(), "token", gomock.Any()).Return(nil, tc.err)
			rec := httptest.NewRecorder()
			srv.publicSendMeUploadInit(rec, req)
			assert.Equal(t, http.StatusTooManyRequests, rec.Code)
			assert.Contains(t, rec.Body.String(), `"msg":"exceeded_plan_limits"`)
			assert.Contains(t, rec.Body.String(), tc.msg)
		})

		t.Run("complete "+tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads/upload-1/complete",
				"", map[string]string{"token": "token", "upload_id": "upload-1"})
			deps.sendMe.EXPECT().CompleteSendMeUpload(gomock.Any(), "token", "upload-1").Return(nil, tc.err)
			rec := httptest.NewRecorder()
			srv.publicSendMeCompleteUpload(rec, req)
			assert.Equal(t, http.StatusTooManyRequests, rec.Code)
			assert.Contains(t, rec.Body.String(), `"msg":"exceeded_plan_limits"`)
			assert.Contains(t, rec.Body.String(), tc.msg)
		})
	}

	t.Run("personal completion response still uses public upload success shape", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		srv, deps := newTestServer(ctrl)
		req := workspaceShareRouteRequest(http.MethodPost, "/send-me/token/uploads/upload-1/complete",
			"", map[string]string{"token": "token", "upload_id": "upload-1"})
		deps.sendMe.EXPECT().CompleteSendMeUpload(gomock.Any(), "token", "upload-1").
			Return(&filedata.CompleteUploadResult{
				UploadId: "upload-1", FileName: "Inbox/report.pdf", Md5Checksum: "abc", Size: 12,
			}, nil)
		rec := httptest.NewRecorder()
		srv.publicSendMeCompleteUpload(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "upload_completed")
		assert.Contains(t, rec.Body.String(), `"file_name":"Inbox/report.pdf"`)
	})
}

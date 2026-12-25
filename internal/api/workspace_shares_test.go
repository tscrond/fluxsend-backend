package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/service"
)

func workspaceShareRouteRequest(method, target, body string, params map[string]string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	routeContext := chi.NewRouteContext()
	for key, value := range params {
		routeContext.URLParams.Add(key, value)
	}
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeContext))
}

func TestCreateWorkspaceShareHandler_PinnedTargetedRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	actorID, workspaceID, fileID, versionID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	req := workspaceShareRouteRequest(http.MethodPost, "/workspaces", `{
		"email":"recipient@example.test",
		"duration":"24h",
		"password":"secret",
		"version_id":"`+versionID.String()+`"
	}`, map[string]string{"workspace_id": workspaceID.String(), "file_id": fileID.String()})
	req = injectAuth(req, "actor@example.test", actorID.String(), defaultPlan(uuid.NewString()))

	deps.wsShares.EXPECT().CreateWorkspaceShare(gomock.Any(), service.WorkspaceShareCreateInput{
		WorkspaceID: workspaceID, FileID: fileID, ActorID: actorID, ActorEmail: "actor@example.test",
		RecipientEmail: "recipient@example.test", Duration: "24h", Password: "secret",
		PinnedVersionID: &versionID,
	}).Return(&service.WorkspaceShareResult{
		ID: uuid.New(), WorkspaceID: workspaceID, FileID: fileID, RecipientEmail: "recipient@example.test",
		SharingToken: "opaque-token", SharingLink: "https://app/workspace-share/opaque-token",
		Target: "pinned", PinnedVersionID: versionID.String(), ExpiresAt: time.Now().Add(24 * time.Hour),
	}, nil)

	rec := httptest.NewRecorder()
	srv.createWorkspaceShare(rec, req)
	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Contains(t, rec.Body.String(), `"target":"pinned"`)
	assert.Contains(t, rec.Body.String(), `"sharing_token":"opaque-token"`)
}

func TestCreateWorkspaceShareHandler_MapsAuthorizationAndQuota(t *testing.T) {
	tests := []struct {
		name string
		err  error
		code int
	}{
		{name: "viewer or missing membership", err: service.ErrWsForbidden, code: http.StatusForbidden},
		{name: "other workspace file", err: service.ErrWsFileNotFound, code: http.StatusNotFound},
		{name: "other workspace version", err: service.ErrFileVersionNotFound, code: http.StatusNotFound},
		{name: "unknown recipient", err: service.ErrWorkspaceShareRecipientMissing, code: http.StatusNotFound},
		{name: "quota", err: service.ErrShareQuotaExceeded, code: http.StatusTooManyRequests},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			actorID, workspaceID, fileID := uuid.New(), uuid.New(), uuid.New()
			req := workspaceShareRouteRequest(http.MethodPost, "/workspaces", `{"duration":"1h"}`,
				map[string]string{"workspace_id": workspaceID.String(), "file_id": fileID.String()})
			req = injectAuth(req, "viewer@example.test", actorID.String(), defaultPlan(uuid.NewString()))
			deps.wsShares.EXPECT().CreateWorkspaceShare(gomock.Any(), gomock.Any()).Return(nil, tc.err)
			rec := httptest.NewRecorder()
			srv.createWorkspaceShare(rec, req)
			assert.Equal(t, tc.code, rec.Code)
		})
	}
}

func TestWorkspaceShareHandlers_ListAndRevoke(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	actorID, workspaceID, shareID := uuid.New(), uuid.New(), uuid.New()
	listReq := workspaceShareRouteRequest(http.MethodGet, "/workspaces", "", map[string]string{"workspace_id": workspaceID.String()})
	listReq = injectAuth(listReq, "editor@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.wsShares.EXPECT().ListWorkspaceShares(gomock.Any(), workspaceID, actorID).Return([]service.WorkspaceShareResult{{
		ID: shareID, WorkspaceID: workspaceID, FileName: "report.pdf", Target: "current",
	}}, nil)
	listRec := httptest.NewRecorder()
	srv.listWorkspaceShares(listRec, listReq)
	assert.Equal(t, http.StatusOK, listRec.Code)
	assert.Contains(t, listRec.Body.String(), `"file_name":"report.pdf"`)

	revokeReq := workspaceShareRouteRequest(http.MethodPost, "/workspaces", "", map[string]string{
		"workspace_id": workspaceID.String(), "share_id": shareID.String(),
	})
	revokeReq = injectAuth(revokeReq, "editor@example.test", actorID.String(), defaultPlan(uuid.NewString()))
	deps.wsShares.EXPECT().RevokeWorkspaceShare(gomock.Any(), workspaceID, shareID, actorID).
		Return(&service.WorkspaceShareResult{ID: shareID, Target: "current"}, nil)
	revokeRec := httptest.NewRecorder()
	srv.revokeWorkspaceShare(revokeRec, revokeReq)
	assert.Equal(t, http.StatusOK, revokeRec.Code)
	assert.Contains(t, revokeRec.Body.String(), "workspace_share_revoked")
}

func TestWorkspaceMemberSharePermissionHandler(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	callerID, workspaceID, targetID := uuid.New(), uuid.New(), uuid.New()
	req := httptest.NewRequest(http.MethodPatch, "/workspaces/members/share-permission", bytes.NewBufferString(`{
		"workspace_id":"`+workspaceID.String()+`",
		"user_id":"`+targetID.String()+`",
		"share_permission_override":false
	}`))
	req = injectAuth(req, "owner@example.test", callerID.String(), defaultPlan(uuid.NewString()))
	deps.workspaces.EXPECT().UpdateMemberSharePermission(gomock.Any(), callerID, workspaceID, targetID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ uuid.UUID, _ uuid.UUID, _ uuid.UUID, override *bool) error {
			require.NotNil(t, override)
			assert.False(t, *override)
			return nil
		})
	deps.workspaces.EXPECT().GetWorkspaceSharePermission(gomock.Any(), workspaceID, targetID).Return(false, nil)
	rec := httptest.NewRecorder()
	srv.changeMemberSharePermission(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"can_share":false`)

	clearReq := httptest.NewRequest(http.MethodPatch, "/workspaces/members/share-permission", bytes.NewBufferString(`{
		"workspace_id":"`+workspaceID.String()+`",
		"user_id":"`+targetID.String()+`",
		"share_permission_override":null
	}`))
	clearReq = injectAuth(clearReq, "owner@example.test", callerID.String(), defaultPlan(uuid.NewString()))
	deps.workspaces.EXPECT().UpdateMemberSharePermission(gomock.Any(), callerID, workspaceID, targetID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ uuid.UUID, _ uuid.UUID, _ uuid.UUID, override *bool) error {
			assert.Nil(t, override)
			return nil
		})
	deps.workspaces.EXPECT().GetWorkspaceSharePermission(gomock.Any(), workspaceID, targetID).Return(true, nil)
	clearRec := httptest.NewRecorder()
	srv.changeMemberSharePermission(clearRec, clearReq)
	assert.Equal(t, http.StatusOK, clearRec.Code)
	assert.Contains(t, clearRec.Body.String(), `"can_share":true`)
}

func TestWorkspaceShareResolutionHandlers_PasswordAndRecipientBoundaries(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	recipientID := uuid.New()
	req := workspaceShareRouteRequest(http.MethodGet, "/workspace-shares/targeted/info/token", "", map[string]string{"token": "token"})
	req = injectAuth(req, "recipient@example.test", recipientID.String(), defaultPlan(uuid.NewString()))
	deps.wsShares.EXPECT().GetTargetedWorkspaceShareInfo(gomock.Any(), recipientID, "token").
		Return(nil, service.ErrWorkspaceShareNotFound)
	rec := httptest.NewRecorder()
	srv.targetedWorkspaceShareInfo(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	resolveReq := workspaceShareRouteRequest(http.MethodPost, "/workspace-shares/resolve/token", `{"password":"wrong"}`, map[string]string{"token": "token"})
	deps.wsShares.EXPECT().ResolvePublicWorkspaceShare(gomock.Any(), "token", "", "wrong").
		Return(nil, service.ErrWrongPassword)
	resolveRec := httptest.NewRecorder()
	srv.resolvePublicWorkspaceShare(resolveRec, resolveReq)
	assert.Equal(t, http.StatusForbidden, resolveRec.Code)
	assert.Contains(t, resolveRec.Body.String(), "wrong_password")
}

func TestWorkspaceShareResolve_UsesDistinctProxyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	srv.backendConfig.BackendEndpoint = "https://api.example.test"
	srv.proxyDownloads = true
	req := workspaceShareRouteRequest(http.MethodPost, "/workspace-shares/resolve/token?mode=download", "", map[string]string{"token": "opaque-token"})
	deps.wsShares.EXPECT().ResolvePublicWorkspaceShare(gomock.Any(), "opaque-token", "download", "").
		Return(&service.DownloadResult{URL: "https://storage.example/signed", FileName: "report.pdf"}, nil)
	rec := httptest.NewRecorder()
	srv.resolvePublicWorkspaceShare(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "https://api.example.test/workspace-d/opaque-token?mode=download")
	assert.NotContains(t, rec.Body.String(), "/share/opaque-token")
}

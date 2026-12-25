package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/apimocks"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/config"
	"github.com/tscrond/fluxsend-backend/internal/filedata"
	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
	"github.com/tscrond/fluxsend-backend/internal/service"
	"github.com/tscrond/fluxsend-backend/internal/userdata"
)

// ── helpers ───────────────────────────────────────────────────────────────────

type testDeps struct {
	files      *apimocks.MockFileService
	shares     *apimocks.MockShareService
	workspaces *apimocks.MockWorkspaceService
	users      *apimocks.MockUserService
	wsFiles    *apimocks.MockWorkspaceFileService
	wsShares   *apimocks.MockWorkspaceShareService
	sendMe     *apimocks.MockSendMeService
	apiKeys    *apimocks.MockAPIKeyService
	repo       *mocks.MockRepository
	stor       *mocks.MockObjectStorage
}

func newTestServer(ctrl *gomock.Controller) (*APIServer, *testDeps) {
	deps := &testDeps{
		files:      apimocks.NewMockFileService(ctrl),
		shares:     apimocks.NewMockShareService(ctrl),
		workspaces: apimocks.NewMockWorkspaceService(ctrl),
		users:      apimocks.NewMockUserService(ctrl),
		wsFiles:    apimocks.NewMockWorkspaceFileService(ctrl),
		wsShares:   apimocks.NewMockWorkspaceShareService(ctrl),
		sendMe:     apimocks.NewMockSendMeService(ctrl),
		apiKeys:    apimocks.NewMockAPIKeyService(ctrl),
		repo:       mocks.NewMockRepository(ctrl),
		stor:       mocks.NewMockObjectStorage(ctrl),
	}

	srv := NewAPIServer(config.BackendConfig{}, APIServerDependencies{
		CoreHandlersDependencies: CoreHandlersDependencies{
			Log:             zap.NewNop().Sugar(),
			BucketHandler:   deps.stor,
			Repository:      deps.repo,
			Files:           deps.files,
			Shares:          deps.shares,
			Users:           deps.users,
			Workspaces:      deps.workspaces,
			WorkspaceFiles:  deps.wsFiles,
			WorkspaceShares: deps.wsShares,
			SendMe:          deps.sendMe,
			ApiKeys:         deps.apiKeys,
		},
	})
	return srv, deps
}

func newTestCLIServer(ctrl *gomock.Controller, routePrefix string) (*CLIServer, *testDeps) {
	deps := &testDeps{
		files:      apimocks.NewMockFileService(ctrl),
		shares:     apimocks.NewMockShareService(ctrl),
		workspaces: apimocks.NewMockWorkspaceService(ctrl),
		users:      apimocks.NewMockUserService(ctrl),
		wsFiles:    apimocks.NewMockWorkspaceFileService(ctrl),
		wsShares:   apimocks.NewMockWorkspaceShareService(ctrl),
		sendMe:     apimocks.NewMockSendMeService(ctrl),
		apiKeys:    apimocks.NewMockAPIKeyService(ctrl),
		repo:       mocks.NewMockRepository(ctrl),
		stor:       mocks.NewMockObjectStorage(ctrl),
	}

	srv := NewCLIServer(config.BackendConfig{}, routePrefix, CLIServerDependencies{
		CoreHandlersDependencies: CoreHandlersDependencies{
			Log:             zap.NewNop().Sugar(),
			BucketHandler:   deps.stor,
			Repository:      deps.repo,
			Files:           deps.files,
			Shares:          deps.shares,
			Users:           deps.users,
			Workspaces:      deps.workspaces,
			WorkspaceFiles:  deps.wsFiles,
			WorkspaceShares: deps.wsShares,
			SendMe:          deps.sendMe,
			ApiKeys:         deps.apiKeys,
		},
	})
	return srv, deps
}

// injectAuth returns an *http.Request with an AuthorizedUserWithPlan in its context.
func injectAuth(r *http.Request, email, internalID string, plan userdata.UserPlan) *http.Request {
	uwp := &userdata.AuthorizedUserWithPlan{
		AuthorizedUserInfo: userdata.AuthorizedUserInfo{
			UserID: internalID,
			Email:  email,
			Name:   "Test User",
		},
		UserPlan: plan,
	}
	return r.WithContext(context.WithValue(r.Context(), userdata.AuthorizedUserWithPlanContextKey, uwp))
}

// defaultPlan returns an unlimited plan suitable for most happy-path tests.
func defaultPlan(planID string) userdata.UserPlan {
	return userdata.UserPlan{
		PlanID:             planID,
		PlanName:           "unlimited",
		MaxFileSizeBytes:   0, // 0 = no limit
		MaxFiles:           0,
		MaxFilesSentPerDay: 0,
		MaxSharesPerDay:    0,
	}
}

// ── uploadHandler tests ───────────────────────────────────────────────────────

func TestUploadHandler_WrongMethod(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodGet, "/files/upload", nil)
	w := httptest.NewRecorder()
	srv.uploadHandler(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUploadHandler_NoAuth(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodPost, "/files/upload", nil)
	w := httptest.NewRecorder()
	srv.uploadHandler(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServerHandlers_ProtectedRoutesRequireAuth(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		handler    func(*gomock.Controller) http.Handler
		path       string
		statusCode int
	}{
		{
			name:   "api server",
			method: http.MethodGet,
			handler: func(ctrl *gomock.Controller) http.Handler {
				srv, _ := newTestServer(ctrl)
				return srv.Handler()
			},
			path:       "/files/tree",
			statusCode: http.StatusForbidden,
		},
		{
			name:   "cli server",
			method: http.MethodGet,
			handler: func(ctrl *gomock.Controller) http.Handler {
				srv, _ := newTestCLIServer(ctrl, "/api")
				return srv.Handler()
			},
			path:       "/api/files/tree",
			statusCode: http.StatusForbidden,
		},
		{
			name:   "api retention update",
			method: http.MethodPatch,
			handler: func(ctrl *gomock.Controller) http.Handler {
				srv, _ := newTestServer(ctrl)
				return srv.Handler()
			},
			path:       "/workspaces/" + uuid.NewString() + "/retention",
			statusCode: http.StatusForbidden,
		},
		{
			name:   "cli retention update",
			method: http.MethodPatch,
			handler: func(ctrl *gomock.Controller) http.Handler {
				srv, _ := newTestCLIServer(ctrl, "/api")
				return srv.Handler()
			},
			path:       "/api/workspaces/" + uuid.NewString() + "/retention",
			statusCode: http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			req := httptest.NewRequest(tt.method, tt.path, nil)
			w := httptest.NewRecorder()

			tt.handler(ctrl).ServeHTTP(w, req)

			assert.Equal(t, tt.statusCode, w.Code)
		})
	}
}

func TestServerHandlers_PublicShareRoutesBypassAuth(t *testing.T) {
	tests := []struct {
		name       string
		handler    func(*gomock.Controller) http.Handler
		path       string
		statusCode int
	}{
		{
			name: "api server",
			handler: func(ctrl *gomock.Controller) http.Handler {
				srv, _ := newTestServer(ctrl)
				return srv.Handler()
			},
			path:       "/share/info/test-token",
			statusCode: http.StatusMethodNotAllowed,
		},
		{
			name: "cli server",
			handler: func(ctrl *gomock.Controller) http.Handler {
				srv, _ := newTestCLIServer(ctrl, "/api")
				return srv.Handler()
			},
			path:       "/api/share/info/test-token",
			statusCode: http.StatusMethodNotAllowed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			req := httptest.NewRequest(http.MethodPost, tt.path, nil)
			w := httptest.NewRecorder()

			tt.handler(ctrl).ServeHTTP(w, req)

			assert.Equal(t, tt.statusCode, w.Code)
		})
	}
}

func TestGetFileNotes_FileNameRequired(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	userID := uuid.New()

	req := httptest.NewRequest(http.MethodGet, "/files/abc123/note", nil)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("checksum", "abc123")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	srv.getFileNotes(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestGetFileNotes_UsesFileName(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()

	deps.files.EXPECT().GetNote(gomock.Any(), userID, "abc123", "docs/report.txt").Return("note", nil)

	req := httptest.NewRequest(http.MethodGet, "/files/abc123/note?file_name=docs%2Freport.txt", nil)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("checksum", "abc123")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	srv.getFileNotes(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGetFileNotes_FileNotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()

	deps.files.EXPECT().GetNote(gomock.Any(), userID, "abc123", "docs/report.txt").Return("", sql.ErrNoRows)

	req := httptest.NewRequest(http.MethodGet, "/files/abc123/note?file_name=docs%2Freport.txt", nil)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("checksum", "abc123")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	srv.getFileNotes(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUploadHandler_FileTooLarge(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	userID := uuid.New().String()
	planID := uuid.New().String()
	plan := defaultPlan(planID)
	plan.MaxFileSizeBytes = 100 // very small

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "bigfile.bin")
	fw.Write(bytes.Repeat([]byte("x"), 200)) // larger than 100 bytes
	mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/files/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req = injectAuth(req, "test@example.com", userID, plan)

	w := httptest.NewRecorder()
	srv.uploadHandler(w, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

func TestUploadHandler_PlanLimitExceeded(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	// CheckUploadQuota returns files_exceeded=true
	mock.ExpectQuery("CheckUploadQuota|files_exceeded|max_files").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(true, false, false, int64(0), int64(0), int64(0), int64(1000)))

	deps.repo.EXPECT().Queries().Return(sqlc.New(db))

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "note.txt")
	fw.Write([]byte("hello"))
	mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/files/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.uploadHandler(w, req)

	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

func TestUploadHandler_FileAlreadyExists(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery("").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	deps.repo.EXPECT().Queries().Return(sqlc.New(db))
	deps.files.EXPECT().Upload(gomock.Any(), gomock.Any()).Return(storagetypes.ErrFileAlreadyExists)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "existing.txt")
	fw.Write([]byte("data"))
	mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/files/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.uploadHandler(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestUploadHandler_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery("").
		WillReturnRows(sqlmock.NewRows([]string{"files_exceeded", "storage_exceeded", "daily_exceeded", "current_bytes", "history_bytes", "total_bytes", "max_total_storage_bytes"}).
			AddRow(false, false, false, int64(0), int64(0), int64(0), int64(1000)))
	deps.repo.EXPECT().Queries().Return(sqlc.New(db))
	deps.files.EXPECT().Upload(gomock.Any(), gomock.Any()).Return(nil)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "photo.png")
	fw.Write([]byte("png-data"))
	mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/files/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.uploadHandler(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestUploadPartHandler_RejectsNonOwner(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	uploadID := uuid.New()

	deps.files.EXPECT().
		UploadPart(gomock.Any(), uploadID.String(), userID, int32(1), gomock.Any(), int64(4)).
		Return(nil, service.ErrAccessDenied)

	req := httptest.NewRequest(http.MethodPost, "/files/uploads/"+uploadID.String()+"/parts/1", strings.NewReader("part"))
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("upload_id", uploadID.String())
	rctx.URLParams.Add("part_id", "1")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	srv.uploadPartHandler(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestUploadPartHandler_ReturnsSnakeCaseJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	uploadID := uuid.New()

	deps.files.EXPECT().
		UploadPart(gomock.Any(), uploadID.String(), userID, int32(1), gomock.Any(), int64(4)).
		Return(&filedata.UploadPartResult{
			PartNumber:      1,
			Size:            4,
			StorageMetadata: map[string]any{"etag": "part-etag"},
		}, nil)

	req := httptest.NewRequest(http.MethodPost, "/files/uploads/"+uploadID.String()+"/parts/1", strings.NewReader("part"))
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("upload_id", uploadID.String())
	rctx.URLParams.Add("part_id", "1")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	srv.uploadPartHandler(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body struct {
		Response map[string]any `json:"response"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, float64(1), body.Response["part_number"])
	assert.Equal(t, float64(4), body.Response["size"])
	assert.Equal(t, map[string]any{"etag": "part-etag"}, body.Response["storage_metadata"])
	assert.NotContains(t, body.Response, "PartNumber")
	assert.NotContains(t, body.Response, "StorageMetadata")
}

func TestCompleteUploadHandler_RejectsNonOwner(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	uploadID := uuid.New()

	deps.files.EXPECT().
		CompleteUpload(gomock.Any(), uploadID.String(), userID).
		Return(nil, service.ErrAccessDenied)

	req := httptest.NewRequest(http.MethodPost, "/files/uploads/"+uploadID.String()+"/complete", nil)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("upload_id", uploadID.String())
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	srv.completeUploadHandler(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestAbortUploadHandler_RejectsNonOwner(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	uploadID := uuid.New()

	deps.files.EXPECT().
		AbortUpload(gomock.Any(), uploadID.String(), userID).
		Return(nil, service.ErrAccessDenied)

	req := httptest.NewRequest(http.MethodDelete, "/files/uploads/"+uploadID.String(), nil)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("upload_id", uploadID.String())
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()

	srv.abortUploadHandler(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// ── shareWith tests ───────────────────────────────────────────────────────────

func TestShareWith_WrongMethod(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodGet, "/files/share", nil)
	w := httptest.NewRecorder()
	srv.shareWith(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "application/json", w.Result().Header.Get("Content-Type"))
}

func TestShareWith_NoAuth(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodPost, "/files/share", bytes.NewBufferString(`{}`))
	w := httptest.NewRecorder()
	srv.shareWith(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestShareWith_InvalidJSON(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	req := httptest.NewRequest(http.MethodPost, "/files/share", bytes.NewBufferString("not-json"))
	req = injectAuth(req, "user@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.shareWith(w, req)

	// JSON decode fails before plan check
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestShareWith_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery("").
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))

	deps.repo.EXPECT().Queries().Return(sqlc.New(db))
	deps.shares.EXPECT().ShareWith(gomock.Any(), "sender@example.com", gomock.Any(),
		"recipient@example.com", []string{"file.txt"}, "24h", "", false, nil).
		Return(nil, "", nil)

	body, _ := json.Marshal(map[string]any{
		"email":      "recipient@example.com",
		"objects":    []string{"file.txt"},
		"duration":   "24h",
		"password":   "",
		"send_email": false,
	})

	req := httptest.NewRequest(http.MethodPost, "/files/share", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req = injectAuth(req, "sender@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.shareWith(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestShareWith_PassesPinnedVersionToService(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	planID := uuid.New()
	versionID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	deps.repo.EXPECT().Queries().Return(sqlc.New(db))
	deps.shares.EXPECT().ShareWith(
		gomock.Any(), "sender@example.com", userID, "recipient@example.com",
		[]string{"file.txt"}, "24h", "", false, &versionID,
	).Return(nil, "", nil)

	body, _ := json.Marshal(map[string]any{
		"email": "recipient@example.com", "objects": []string{"file.txt"},
		"duration": "24h", "send_email": false, "version_id": versionID.String(),
	})
	req := injectAuth(
		httptest.NewRequest(http.MethodPost, "/files/share", bytes.NewReader(body)),
		"sender@example.com", userID.String(), defaultPlan(planID.String()),
	)
	w := httptest.NewRecorder()
	srv.shareWith(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestShareWith_RejectsInvalidOrAmbiguousPin(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	userID := uuid.New()
	cases := []struct {
		name string
		body map[string]any
		code string
	}{
		{
			name: "invalid uuid",
			body: map[string]any{
				"email": "recipient@example.com", "objects": []string{"file.txt"},
				"duration": "24h", "version_id": "not-a-version",
			},
			code: "invalid_version_id",
		},
		{
			name: "multiple files",
			body: map[string]any{
				"email": "recipient@example.com", "objects": []string{"one.txt", "two.txt"},
				"duration": "24h", "version_id": uuid.NewString(),
			},
			code: "pinned_version_requires_single_file",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(tc.body)
			req := injectAuth(
				httptest.NewRequest(http.MethodPost, "/files/share", bytes.NewReader(body)),
				"sender@example.com", userID.String(), defaultPlan(uuid.NewString()),
			)
			w := httptest.NewRecorder()
			srv.shareWith(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Contains(t, w.Body.String(), tc.code)
		})
	}
}

func TestQuickShare_PassesPinnedVersionToService(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	versionID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	deps.repo.EXPECT().Queries().Return(sqlc.New(db))
	deps.shares.EXPECT().QuickShare(
		gomock.Any(), "sender@example.com", userID, "file.txt", "24h", "", &versionID,
	).Return(&service.QuickShareResult{SharingToken: "token"}, nil)

	body, _ := json.Marshal(map[string]any{
		"object": "file.txt", "duration": "24h", "version_id": versionID.String(),
	})
	req := injectAuth(
		httptest.NewRequest(http.MethodPost, "/files/quick_share", bytes.NewReader(body)),
		"sender@example.com", userID.String(), defaultPlan(uuid.NewString()),
	)
	w := httptest.NewRecorder()
	srv.quickShare(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestQuickShare_RejectsInvalidPinnedVersion(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	req := injectAuth(
		httptest.NewRequest(http.MethodPost, "/files/quick_share",
			bytes.NewBufferString(`{"object":"file.txt","version_id":"not-a-version"}`)),
		"sender@example.com", uuid.NewString(), defaultPlan(uuid.NewString()),
	)
	w := httptest.NewRecorder()
	srv.quickShare(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid_version_id")
}

func TestShareWith_BatchExceedsQuota(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery("CheckShareQuotaIncoming").
		WithArgs(userID, int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(true))

	deps.repo.EXPECT().Queries().Return(sqlc.New(db))

	body, _ := json.Marshal(map[string]any{
		"email":      "recipient@example.com",
		"objects":    []string{"one.txt", "two.txt"},
		"duration":   "24h",
		"send_email": false,
	})
	req := httptest.NewRequest(http.MethodPost, "/files/share", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	req = injectAuth(req, "sender@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.shareWith(w, req)

	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

// ── getDataSharedForUser tests ────────────────────────────────────────────────

func TestGetDataSharedForUser_WrongMethod(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodPost, "/files/received", nil)
	w := httptest.NewRecorder()
	srv.getDataSharedForUser(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestGetDataSharedForUser_NoAuth(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodGet, "/files/received", nil)
	w := httptest.NewRecorder()
	srv.getDataSharedForUser(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestGetDataSharedForUser_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	deps.shares.EXPECT().GetSharedForUser(gomock.Any(), "user@example.com").
		Return(nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/files/received", nil)
	req = injectAuth(req, "user@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.getDataSharedForUser(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// ── getDataSharedByUser tests ─────────────────────────────────────────────────

func TestGetDataSharedByUser_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	deps.shares.EXPECT().GetSharedByUser(gomock.Any(), "user@example.com").
		Return(nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/files/shared_by_user", nil)
	req = injectAuth(req, "user@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.getDataSharedByUser(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// ── listWorkspaces tests ──────────────────────────────────────────────────────

func TestListWorkspaces_WrongMethod(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodPost, "/workspaces", nil)
	w := httptest.NewRecorder()
	srv.listWorkspaces(w, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestListWorkspaces_NoAuth(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodGet, "/workspaces", nil)
	w := httptest.NewRecorder()
	srv.listWorkspaces(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestListWorkspaces_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	deps.workspaces.EXPECT().GetUserWorkspaces(gomock.Any(), userID).Return(nil, nil)

	req := httptest.NewRequest(http.MethodGet, "/workspaces", nil)
	req = injectAuth(req, "user@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.listWorkspaces(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// ── createWorkspace tests ─────────────────────────────────────────────────────

func TestCreateWorkspace_WrongMethod(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodGet, "/workspaces", nil)
	w := httptest.NewRecorder()
	srv.createWorkspace(w, req)

	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestCreateWorkspace_NoAuth(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)

	req := httptest.NewRequest(http.MethodPost, "/workspaces", nil)
	w := httptest.NewRecorder()
	srv.createWorkspace(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestCreateWorkspace_NameTooLong(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery("").
		WillReturnRows(sqlmock.NewRows([]string{"workspaces_exceeded"}).AddRow(false))

	deps.repo.EXPECT().Queries().Return(sqlc.New(db))

	payload, _ := json.Marshal(map[string]string{
		"name": string(make([]byte, 65)),
		"slug": "valid-slug",
	})
	req := httptest.NewRequest(http.MethodPost, "/workspaces", bytes.NewBuffer(payload))
	req.Header.Set("Content-Type", "application/json")
	req = injectAuth(req, "user@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.createWorkspace(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateWorkspace_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	userID := uuid.New()
	planID := uuid.New()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close()

	mock.ExpectQuery("").
		WillReturnRows(sqlmock.NewRows([]string{"workspaces_exceeded"}).AddRow(false))

	deps.repo.EXPECT().Queries().Return(sqlc.New(db))
	deps.workspaces.EXPECT().CreateWorkspace(gomock.Any(), userID, "My Workspace", "my-workspace").Return(nil)

	payload, _ := json.Marshal(map[string]string{
		"name": "My Workspace",
		"slug": "my-workspace",
	})
	req := httptest.NewRequest(http.MethodPost, "/workspaces", bytes.NewBuffer(payload))
	req.Header.Set("Content-Type", "application/json")
	req = injectAuth(req, "user@example.com", userID.String(), defaultPlan(planID.String()))

	w := httptest.NewRecorder()
	srv.createWorkspace(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestChangeMemberRole_RejectsLastOwnerDemotion(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)

	callerID := uuid.New()
	targetID := callerID
	workspaceID := uuid.New()

	deps.workspaces.EXPECT().
		GetUserWorkspaceRole(gomock.Any(), callerID, workspaceID).
		Return("owner", nil).
		Times(2)
	deps.workspaces.EXPECT().
		UpdateMemberRole(gomock.Any(), workspaceID, targetID, "admin").
		Return(service.ErrLastWorkspaceOwner)

	payload, _ := json.Marshal(map[string]string{
		"workspace_id": workspaceID.String(),
		"user_id":      targetID.String(),
		"role":         "admin",
	})
	req := httptest.NewRequest(http.MethodPatch, "/workspaces/members/role", bytes.NewBuffer(payload))
	req.Header.Set("Content-Type", "application/json")
	req = injectAuth(req, "owner@example.com", callerID.String(), defaultPlan(uuid.NewString()))

	w := httptest.NewRecorder()
	srv.changeMemberRole(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	assert.JSONEq(t, `{"status":409,"response":"cannot_demote_last_owner"}`, w.Body.String())
}

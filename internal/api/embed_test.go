package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/service"
)

func embedRequest(token string) *http.Request {
	return workspaceShareRouteRequest(http.MethodGet, "/embed/"+token, "", map[string]string{"token": token})
}

func TestPublicEmbedPage_PersonalImage(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	srv.backendConfig.FrontendEndpoint = "https://app.example.test"

	expires := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "img-token").Return(&service.ShareInfo{
		FileName:          "photos/cat.png",
		FileType:          "image/png",
		ExpiresAt:         expires,
		PasswordProtected: false,
	}, nil)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed/img-token", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
	body := rec.Body.String()
	assert.Contains(t, body, `<meta property="og:title" content="cat.png · FluxSend" />`)
	assert.Contains(t, body, `<meta property="og:image" content="https://app.example.test/d/img-token?mode=inline" />`)
	assert.Contains(t, body, `<meta name="twitter:card" content="summary_large_image" />`)
	assert.Contains(t, body, `<img class="media-image" src="/d/img-token?mode=inline" alt="cat.png" />`)
	assert.Contains(t, body, `href="/d/img-token?mode=download"`)
	assert.NotContains(t, body, `id="embed-unlock-form"`)
}

func TestPublicEmbedPage_WorkspacePDF(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	srv.backendConfig.FrontendEndpoint = "https://app.example.test"

	deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "pdf-token").Return(nil, sql.ErrNoRows)
	deps.wsShares.EXPECT().GetPublicWorkspaceShareInfo(gomock.Any(), "pdf-token").Return(&service.WorkspaceShareInfo{
		FileName:          "reports/quarterly.pdf",
		FileType:          "application/pdf",
		ExpiresAt:         time.Now().Add(time.Hour),
		PasswordProtected: false,
		Target:            "current",
	}, nil)

	rec := httptest.NewRecorder()
	srv.publicEmbedPage(rec, embedRequest("pdf-token"))

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `<iframe class="media-frame-el" src="/workspace-d/pdf-token?mode=inline" title="quarterly.pdf"></iframe>`)
	assert.Contains(t, body, `href="/workspace-d/pdf-token?mode=download"`)
	assert.Contains(t, body, `<meta property="og:image" content="https://app.example.test/fs.png" />`)
	assert.Contains(t, body, "PDF document")
}

func TestPublicEmbedPage_VideoAndAudioOpenGraphTypes(t *testing.T) {
	tests := []struct {
		name     string
		fileName string
		fileType string
		wantType string
		wantMeta string
		wantTag  string
	}{
		{
			name:     "video",
			fileName: "clip.mp4",
			fileType: "video/mp4",
			wantType: "video.other",
			wantMeta: `<meta property="og:video" content="https://app.example.test/d/media-token?mode=inline" />`,
			wantTag:  `<video class="media-video" controls playsinline preload="metadata" src="/d/media-token?mode=inline"></video>`,
		},
		{
			name:     "audio",
			fileName: "voice.mp3",
			fileType: "audio/mpeg",
			wantType: "music.song",
			wantMeta: `<meta property="og:audio" content="https://app.example.test/d/media-token?mode=inline" />`,
			wantTag:  `<audio controls preload="metadata" src="/d/media-token?mode=inline"></audio>`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			srv.backendConfig.FrontendEndpoint = "https://app.example.test"
			deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "media-token").Return(&service.ShareInfo{
				FileName:          tt.fileName,
				FileType:          tt.fileType,
				ExpiresAt:         time.Now().Add(time.Hour),
				PasswordProtected: false,
			}, nil)

			rec := httptest.NewRecorder()
			srv.publicEmbedPage(rec, embedRequest("media-token"))

			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			assert.Contains(t, body, `<meta property="og:type" content="`+tt.wantType+`" />`)
			assert.Contains(t, body, tt.wantMeta)
			assert.Contains(t, body, tt.wantTag)
		})
	}
}

func TestPublicEmbedPage_PasswordProtectedDoesNotLeakContentURL(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	srv.backendConfig.FrontendEndpoint = "https://app.example.test"

	deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "pw-token").Return(&service.ShareInfo{
		FileName:          "secret.pdf",
		FileType:          "application/pdf",
		ExpiresAt:         time.Now().Add(time.Hour),
		PasswordProtected: true,
	}, nil)

	rec := httptest.NewRecorder()
	srv.publicEmbedPage(rec, embedRequest("pw-token"))

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `id="embed-unlock-form"`)
	assert.Contains(t, body, `data-resolve-url="/share/resolve/pw-token?mode=inline"`)
	assert.Contains(t, body, `data-media-kind="pdf"`)
	assert.Contains(t, body, `<meta property="og:image" content="https://app.example.test/fs.png" />`)
	assert.NotContains(t, body, `src="/d/pw-token`)
	assert.NotContains(t, body, `content="https://app.example.test/d/pw-token`)
}

func TestPublicEmbedPage_UnavailableStates(t *testing.T) {
	tests := []struct {
		name       string
		setup      func(t *testing.T, deps *testDeps)
		wantStatus int
		wantTitle  string
	}{
		{
			name: "expired",
			setup: func(t *testing.T, deps *testDeps) {
				t.Helper()
				deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "tok").Return(nil, service.ErrTokenExpired)
			},
			wantStatus: http.StatusGone,
			wantTitle:  "Link expired",
		},
		{
			name: "blocked",
			setup: func(t *testing.T, deps *testDeps) {
				t.Helper()
				deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "tok").Return(nil, service.ErrShareBlocked)
			},
			wantStatus: http.StatusForbidden,
			wantTitle:  "Access blocked",
		},
		{
			name: "not found at all",
			setup: func(t *testing.T, deps *testDeps) {
				t.Helper()
				deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "tok").Return(nil, sql.ErrNoRows)
				deps.wsShares.EXPECT().GetPublicWorkspaceShareInfo(gomock.Any(), "tok").Return(nil, sql.ErrNoRows)
			},
			wantStatus: http.StatusNotFound,
			wantTitle:  "Share not found",
		},
		{
			name: "targeted workspace share stays private",
			setup: func(t *testing.T, deps *testDeps) {
				t.Helper()
				deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "tok").Return(nil, sql.ErrNoRows)
				deps.wsShares.EXPECT().GetPublicWorkspaceShareInfo(gomock.Any(), "tok").Return(nil, service.ErrWorkspaceShareNotFound)
			},
			wantStatus: http.StatusNotFound,
			wantTitle:  "Share not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			srv.backendConfig.FrontendEndpoint = "https://app.example.test"
			tt.setup(t, deps)

			rec := httptest.NewRecorder()
			srv.publicEmbedPage(rec, embedRequest("tok"))

			assert.Equal(t, tt.wantStatus, rec.Code)
			body := rec.Body.String()
			assert.Contains(t, body, tt.wantTitle)
			assert.Contains(t, body, `<meta name="robots" content="noindex, nofollow" />`)
			assert.NotContains(t, body, "secret")
		})
	}
}

func TestPublicEmbedPage_EscapesFileName(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	srv.backendConfig.FrontendEndpoint = "https://app.example.test"
	deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "xss").Return(&service.ShareInfo{
		FileName:          `<svg onload=alert(1)>.png`,
		FileType:          "text/html",
		ExpiresAt:         time.Now().Add(time.Hour),
		PasswordProtected: false,
	}, nil)

	rec := httptest.NewRecorder()
	srv.publicEmbedPage(rec, embedRequest("xss"))

	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.NotContains(t, body, `<svg onload=alert(1)>.png`)
	assert.Contains(t, body, `&lt;svg onload=alert(1)&gt;.png`)
	// HTML is never rendered as an inline frame, even when the MIME type says text/html.
	assert.NotContains(t, body, `<iframe`)
}

func TestPublicEmbedPage_HeadReturnsNoBody(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	srv.backendConfig.FrontendEndpoint = "https://app.example.test"
	deps.shares.EXPECT().GetPublicShareInfo(gomock.Any(), "tok").Return(&service.ShareInfo{
		FileName:  "file.txt",
		FileType:  "text/plain",
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil)

	req := workspaceShareRouteRequest(http.MethodHead, "/embed/tok", "", map[string]string{"token": "tok"})
	rec := httptest.NewRecorder()
	srv.publicEmbedPage(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Body.String())
}

func TestEmbedMediaKind(t *testing.T) {
	tests := []struct {
		name     string
		fileType string
		fileName string
		want     string
	}{
		{name: "image", fileType: "image/jpeg", fileName: "a.jpg", want: "image"},
		{name: "svg is not framed", fileType: "image/svg+xml", fileName: "a.svg", want: "file"},
		{name: "html is not framed", fileType: "text/html", fileName: "a.html", want: "file"},
		{name: "pdf", fileType: "application/pdf", fileName: "a.pdf", want: "pdf"},
		{name: "plain text", fileType: "text/plain; charset=utf-8", fileName: "a.txt", want: "text"},
		{name: "extension fallback", fileType: "", fileName: "clip.mp4", want: "video"},
		{name: "extension fallback from octet-stream", fileType: "application/octet-stream", fileName: "voice.mp3", want: "audio"},
		{name: "archive", fileType: "application/zip", fileName: "a.zip", want: "file"},
		{name: "missing name", fileType: "", fileName: "blob", want: "file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, embedMediaKind(tt.fileType, tt.fileName))
		})
	}
	assert.True(t, strings.Contains(embedKindLabel("image"), "Image"))
}

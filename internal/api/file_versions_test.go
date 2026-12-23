package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/service"
)

func requestWithURLParams(r *http.Request, params map[string]string) *http.Request {
	rctx := chi.NewRouteContext()
	for key, value := range params {
		rctx.URLParams.Add(key, value)
	}
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

func TestDeletePersonalFileVersion(t *testing.T) {
	ownerID := uuid.New()
	versionID := uuid.New()
	const fileID int32 = 17

	tests := []struct {
		name       string
		fileID     string
		versionID  string
		serviceErr error
		wantStatus int
		wantMsg    string
		expectCall bool
	}{
		{
			name:       "success",
			fileID:     "17",
			versionID:  versionID.String(),
			wantStatus: http.StatusOK,
			wantMsg:    "version_deleted",
			expectCall: true,
		},
		{
			name:       "invalid file id",
			fileID:     "not-an-id",
			versionID:  versionID.String(),
			wantStatus: http.StatusBadRequest,
			wantMsg:    "invalid_file_id",
		},
		{
			name:       "invalid version id",
			fileID:     "17",
			versionID:  "not-a-version",
			wantStatus: http.StatusBadRequest,
			wantMsg:    "invalid_version_id",
		},
		{
			name:       "not found",
			fileID:     "17",
			versionID:  versionID.String(),
			serviceErr: service.ErrFileVersionNotFound,
			wantStatus: http.StatusNotFound,
			wantMsg:    "not_found",
			expectCall: true,
		},
		{
			name:       "current version refused",
			fileID:     "17",
			versionID:  versionID.String(),
			serviceErr: service.ErrFileVersionIsCurrent,
			wantStatus: http.StatusConflict,
			wantMsg:    "current_version_delete_forbidden",
			expectCall: true,
		},
		{
			name:       "access denied",
			fileID:     "17",
			versionID:  versionID.String(),
			serviceErr: service.ErrAccessDenied,
			wantStatus: http.StatusForbidden,
			wantMsg:    "forbidden",
			expectCall: true,
		},
		{
			name:       "internal error",
			fileID:     "17",
			versionID:  versionID.String(),
			serviceErr: errors.New("database unavailable"),
			wantStatus: http.StatusInternalServerError,
			wantMsg:    "internal_error",
			expectCall: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			if tt.expectCall {
				deps.versions.EXPECT().DeletePersonalVersion(gomock.Any(), ownerID, fileID, versionID).Return(tt.serviceErr)
			}

			req := httptest.NewRequest(http.MethodDelete, "/files/"+tt.fileID+"/versions/"+tt.versionID, nil)
			req = injectAuth(req, "owner@example.com", ownerID.String(), defaultPlan(uuid.NewString()))
			req = requestWithURLParams(req, map[string]string{
				"file_id":    tt.fileID,
				"version_id": tt.versionID,
			})
			w := httptest.NewRecorder()

			srv.deletePersonalFileVersion(w, req)

			assert.Equal(t, tt.wantStatus, w.Code)
			var body struct {
				Msg      string          `json:"msg"`
				Response json.RawMessage `json:"response"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, tt.wantMsg, body.Msg)
			if tt.wantStatus == http.StatusOK {
				var response struct {
					VersionID string `json:"version_id"`
				}
				require.NoError(t, json.Unmarshal(body.Response, &response))
				assert.Equal(t, versionID.String(), response.VersionID)
			}
		})
	}
}

func TestDeletePersonalFileVersion_RequiresAuth(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	req := httptest.NewRequest(http.MethodDelete, "/files/17/versions/"+uuid.NewString(), nil)
	w := httptest.NewRecorder()

	srv.deletePersonalFileVersion(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestDeleteWorkspaceFileVersion(t *testing.T) {
	workspaceID := uuid.New()
	fileID := uuid.New()
	versionID := uuid.New()
	callerID := uuid.New()

	tests := []struct {
		name       string
		role       string
		serviceErr error
		wantStatus int
		wantMsg    string
		expectCall bool
	}{
		{
			name:       "editor success",
			role:       "editor",
			wantStatus: http.StatusOK,
			wantMsg:    "version_deleted",
			expectCall: true,
		},
		{
			name:       "viewer forbidden",
			role:       "viewer",
			wantStatus: http.StatusForbidden,
			wantMsg:    "forbidden",
		},
		{
			name:       "editor cannot delete another member file",
			role:       "editor",
			serviceErr: service.ErrWsForbidden,
			wantStatus: http.StatusForbidden,
			wantMsg:    "forbidden",
			expectCall: true,
		},
		{
			name:       "current version refused",
			role:       "admin",
			serviceErr: service.ErrFileVersionIsCurrent,
			wantStatus: http.StatusConflict,
			wantMsg:    "current_version_delete_forbidden",
			expectCall: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, deps := newTestServer(ctrl)
			deps.workspaces.EXPECT().GetUserWorkspaceRole(gomock.Any(), callerID, workspaceID).Return(tt.role, nil)
			if tt.expectCall {
				deps.versions.EXPECT().DeleteWorkspaceVersion(
					gomock.Any(), workspaceID, fileID, versionID, callerID, tt.role,
				).Return(tt.serviceErr)
			}

			req := httptest.NewRequest(
				http.MethodDelete,
				"/workspaces/"+workspaceID.String()+"/files/"+fileID.String()+"/versions/"+versionID.String(),
				nil,
			)
			req = injectAuth(req, "editor@example.com", callerID.String(), defaultPlan(uuid.NewString()))
			req = requestWithURLParams(req, map[string]string{
				"workspace_id": workspaceID.String(),
				"file_id":      fileID.String(),
				"version_id":   versionID.String(),
			})
			w := httptest.NewRecorder()

			srv.deleteWorkspaceFileVersion(w, req)

			assert.Equal(t, tt.wantStatus, w.Code)
			var body struct {
				Msg      string          `json:"msg"`
				Response json.RawMessage `json:"response"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, tt.wantMsg, body.Msg)
			if tt.wantStatus == http.StatusOK {
				var response struct {
					VersionID string `json:"version_id"`
				}
				require.NoError(t, json.Unmarshal(body.Response, &response))
				assert.Equal(t, versionID.String(), response.VersionID)
			}
		})
	}
}

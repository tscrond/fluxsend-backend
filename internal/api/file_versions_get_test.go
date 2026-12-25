package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/service"
)

type stubFileVersionService struct {
	listPersonal    func(context.Context, uuid.UUID, int32, string, int) (*service.FileVersionPage, error)
	restorePersonal func(context.Context, uuid.UUID, int32, uuid.UUID, *uuid.UUID) (*service.FileVersionResult, error)
	deletePersonal  func(context.Context, uuid.UUID, int32, uuid.UUID) error
	updatePersonal  func(context.Context, uuid.UUID, int32, uuid.UUID, string, *uuid.UUID) (*service.FileVersionResult, error)
}

func (s *stubFileVersionService) ListPersonalVersions(ctx context.Context, userID uuid.UUID, fileID int32, cursor string, limit int) (*service.FileVersionPage, error) {
	return s.listPersonal(ctx, userID, fileID, cursor, limit)
}

func (s *stubFileVersionService) GetPersonalVersionDownloadInfo(context.Context, uuid.UUID, int32, uuid.UUID) (*service.FileVersionDownloadInfo, error) {
	return nil, service.ErrFileVersionNotFound
}

func (s *stubFileVersionService) GetPersonalVersion(context.Context, uuid.UUID, int32, uuid.UUID) (*service.FileVersionResult, error) {
	return nil, service.ErrFileVersionNotFound
}

func (s *stubFileVersionService) RestorePersonalVersion(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID, expected *uuid.UUID) (*service.FileVersionResult, error) {
	if s.restorePersonal == nil {
		return nil, service.ErrFileVersionNotFound
	}
	return s.restorePersonal(ctx, userID, fileID, versionID, expected)
}

func (s *stubFileVersionService) DeletePersonalVersion(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID) error {
	if s.deletePersonal != nil {
		return s.deletePersonal(ctx, userID, fileID, versionID)
	}
	return nil
}

func (s *stubFileVersionService) UpdatePersonalVersionComment(ctx context.Context, userID uuid.UUID, fileID int32, versionID uuid.UUID, comment string, expected *uuid.UUID) (*service.FileVersionResult, error) {
	if s.updatePersonal != nil {
		return s.updatePersonal(ctx, userID, fileID, versionID, comment, expected)
	}
	return &service.FileVersionResult{ID: versionID, Comment: comment}, nil
}

func (s *stubFileVersionService) ListWorkspaceVersions(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string, int) (*service.FileVersionPage, error) {
	return &service.FileVersionPage{Versions: []service.FileVersionResult{}}, nil
}

func (s *stubFileVersionService) GetWorkspaceVersionDownloadInfo(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID) (*service.FileVersionDownloadInfo, error) {
	return nil, service.ErrFileVersionNotFound
}

func (s *stubFileVersionService) GetWorkspaceVersion(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID) (*service.FileVersionResult, error) {
	return nil, service.ErrFileVersionNotFound
}

func (s *stubFileVersionService) RestoreWorkspaceVersion(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, *uuid.UUID) (*service.FileVersionResult, error) {
	return nil, service.ErrFileVersionNotFound
}

func (s *stubFileVersionService) DeleteWorkspaceVersion(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID) error {
	return nil
}

func (s *stubFileVersionService) UpdateWorkspaceVersionComment(_ context.Context, _ uuid.UUID, fileID, versionID, _ uuid.UUID, comment string, _ *uuid.UUID) (*service.FileVersionResult, error) {
	return &service.FileVersionResult{ID: versionID, FileID: fileID.String(), Comment: comment}, nil
}

func TestListPersonalFileVersions(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	userID := uuid.New()
	versionID := uuid.New()
	srv.versions = &stubFileVersionService{
		listPersonal: func(_ context.Context, gotUserID uuid.UUID, fileID int32, cursor string, limit int) (*service.FileVersionPage, error) {
			assert.Equal(t, userID, gotUserID)
			assert.Equal(t, int32(42), fileID)
			assert.Equal(t, "2", cursor)
			assert.Equal(t, 10, limit)
			return &service.FileVersionPage{
				Versions: []service.FileVersionResult{{ID: versionID, VersionNumber: 3, IsCurrent: true}},
			}, nil
		},
	}

	router := chi.NewRouter()
	router.Get("/files/{file_id}/versions", srv.listPersonalFileVersions)
	req := httptest.NewRequest(http.MethodGet, "/files/42/versions?cursor=2&limit=10", nil)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Response service.FileVersionPage `json:"response"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Response.Versions, 1)
	assert.Equal(t, versionID, body.Response.Versions[0].ID)
}

func TestRestorePersonalFileVersion(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	userID := uuid.New()
	versionID := uuid.New()
	expectedID := uuid.New()
	srv.versions = &stubFileVersionService{
		restorePersonal: func(_ context.Context, gotUserID uuid.UUID, fileID int32, sourceVersionID uuid.UUID, expected *uuid.UUID) (*service.FileVersionResult, error) {
			assert.Equal(t, userID, gotUserID)
			assert.Equal(t, int32(42), fileID)
			assert.Equal(t, versionID, sourceVersionID)
			require.NotNil(t, expected)
			assert.Equal(t, expectedID, *expected)
			return &service.FileVersionResult{ID: uuid.New(), VersionNumber: 5, IsCurrent: true}, nil
		},
	}

	router := chi.NewRouter()
	router.Post("/files/{file_id}/versions/{version_id}/restore", srv.restorePersonalFileVersion)
	req := httptest.NewRequest(
		http.MethodPost,
		"/files/42/versions/"+versionID.String()+"/restore",
		strings.NewReader(`{"expected_current_version_id":"`+expectedID.String()+`"}`),
	)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Response service.FileVersionResult `json:"response"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.True(t, body.Response.IsCurrent)
	assert.Equal(t, int32(5), body.Response.VersionNumber)
}

func TestRestorePersonalFileVersion_ReturnsConflict(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	userID := uuid.New()
	srv.versions = &stubFileVersionService{
		restorePersonal: func(context.Context, uuid.UUID, int32, uuid.UUID, *uuid.UUID) (*service.FileVersionResult, error) {
			return nil, service.ErrVersionConflict
		},
	}

	router := chi.NewRouter()
	router.Post("/files/{file_id}/versions/{version_id}/restore", srv.restorePersonalFileVersion)
	req := httptest.NewRequest(http.MethodPost, "/files/42/versions/"+uuid.NewString()+"/restore", nil)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusConflict, rec.Code)
}

func TestDeletePersonalFileVersion(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	userID := uuid.New()
	versionID := uuid.New()
	called := false
	srv.versions = &stubFileVersionService{
		deletePersonal: func(_ context.Context, gotUserID uuid.UUID, fileID int32, gotVersionID uuid.UUID) error {
			called = true
			assert.Equal(t, userID, gotUserID)
			assert.Equal(t, int32(42), fileID)
			assert.Equal(t, versionID, gotVersionID)
			return nil
		},
	}

	router := chi.NewRouter()
	router.Delete("/files/{file_id}/versions/{version_id}", srv.deletePersonalFileVersion)
	req := httptest.NewRequest(http.MethodDelete, "/files/42/versions/"+versionID.String(), nil)
	req = injectAuth(req, "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, called)
}

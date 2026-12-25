package api

import (
	"context"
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

type stubWorkspaceRetentionService struct {
	get    func(context.Context, uuid.UUID, uuid.UUID) (*service.WorkspaceRetentionResult, error)
	update func(context.Context, uuid.UUID, uuid.UUID, service.WorkspaceRetentionUpdateRequest) (*service.WorkspaceRetentionResult, error)
}

func (s *stubWorkspaceRetentionService) GetWorkspaceRetention(ctx context.Context, workspaceID, callerID uuid.UUID) (*service.WorkspaceRetentionResult, error) {
	return s.get(ctx, workspaceID, callerID)
}

func (s *stubWorkspaceRetentionService) UpdateWorkspaceRetention(ctx context.Context, workspaceID, callerID uuid.UUID, req service.WorkspaceRetentionUpdateRequest) (*service.WorkspaceRetentionResult, error) {
	return s.update(ctx, workspaceID, callerID, req)
}

func TestGetWorkspaceRetention(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	workspaceID := uuid.New()
	callerID := uuid.New()
	srv.retention = &stubWorkspaceRetentionService{
		get: func(_ context.Context, gotWorkspaceID, gotCallerID uuid.UUID) (*service.WorkspaceRetentionResult, error) {
			assert.Equal(t, workspaceID, gotWorkspaceID)
			assert.Equal(t, callerID, gotCallerID)
			return &service.WorkspaceRetentionResult{
				WorkspaceID:                   workspaceID,
				MaxFileVersionsSource:         service.RetentionSourcePlan,
				VersionRetentionSecondsSource: service.RetentionSourcePlan,
				NextEvaluation:                "deferred",
			}, nil
		},
	}

	router := chi.NewRouter()
	router.Get("/workspaces/{workspace_id}/retention", srv.getWorkspaceRetention)
	req := httptest.NewRequest(http.MethodGet, "/workspaces/"+workspaceID.String()+"/retention", nil)
	req = injectAuth(req, "owner@example.com", callerID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"max_file_versions_source":"plan"`)
}

func TestUpdateWorkspaceRetentionDistinguishesOmittedAndNull(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	workspaceID := uuid.New()
	callerID := uuid.New()
	srv.retention = &stubWorkspaceRetentionService{
		update: func(_ context.Context, gotWorkspaceID, gotCallerID uuid.UUID, req service.WorkspaceRetentionUpdateRequest) (*service.WorkspaceRetentionResult, error) {
			assert.Equal(t, workspaceID, gotWorkspaceID)
			assert.Equal(t, callerID, gotCallerID)
			assert.True(t, req.MaxFileVersions.Set)
			assert.Nil(t, req.MaxFileVersions.Value)
			assert.True(t, req.VersionRetentionSeconds.Set)
			require.NotNil(t, req.VersionRetentionSeconds.Value)
			assert.Equal(t, int64(3600), *req.VersionRetentionSeconds.Value)
			return &service.WorkspaceRetentionResult{WorkspaceID: workspaceID}, nil
		},
	}

	router := chi.NewRouter()
	router.Patch("/workspaces/{workspace_id}/retention", srv.updateWorkspaceRetention)
	req := httptest.NewRequest(
		http.MethodPatch,
		"/workspaces/"+workspaceID.String()+"/retention",
		strings.NewReader(`{"max_file_versions":null,"version_retention_seconds":3600}`),
	)
	req = injectAuth(req, "owner@example.com", callerID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
}

func TestUpdateWorkspaceRetentionReportsFieldError(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	router := chi.NewRouter()
	router.Patch("/workspaces/{workspace_id}/retention", srv.updateWorkspaceRetention)
	req := httptest.NewRequest(
		http.MethodPatch,
		"/workspaces/"+uuid.NewString()+"/retention",
		strings.NewReader(`{"max_file_versions":"not-a-number"}`),
	)
	req = injectAuth(req, "owner@example.com", uuid.NewString(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `"field":"max_file_versions"`)
}

func TestGetWorkspaceRetentionForbidden(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	srv.retention = &stubWorkspaceRetentionService{
		get: func(context.Context, uuid.UUID, uuid.UUID) (*service.WorkspaceRetentionResult, error) {
			return nil, service.ErrWsForbidden
		},
	}
	router := chi.NewRouter()
	router.Get("/workspaces/{workspace_id}/retention", srv.getWorkspaceRetention)
	req := httptest.NewRequest(http.MethodGet, "/workspaces/"+uuid.NewString()+"/retention", nil)
	req = injectAuth(req, "viewer@example.com", uuid.NewString(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
}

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

type stubFileRetentionService struct {
	getPersonal     func(context.Context, int32, uuid.UUID) (*service.PersonalFileRetentionResult, error)
	updatePersonal  func(context.Context, int32, uuid.UUID, service.FileRetentionUpdateRequest) (*service.PersonalFileRetentionResult, error)
	getWorkspace    func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (*service.WorkspaceFileRetentionResult, error)
	updateWorkspace func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, service.FileRetentionUpdateRequest) (*service.WorkspaceFileRetentionResult, error)
}

func (s *stubFileRetentionService) GetPersonalFileRetention(ctx context.Context, fileID int32, callerID uuid.UUID) (*service.PersonalFileRetentionResult, error) {
	return s.getPersonal(ctx, fileID, callerID)
}

func (s *stubFileRetentionService) UpdatePersonalFileRetention(ctx context.Context, fileID int32, callerID uuid.UUID, req service.FileRetentionUpdateRequest) (*service.PersonalFileRetentionResult, error) {
	return s.updatePersonal(ctx, fileID, callerID, req)
}

func (s *stubFileRetentionService) GetWorkspaceFileRetention(ctx context.Context, workspaceID, fileID, callerID uuid.UUID) (*service.WorkspaceFileRetentionResult, error) {
	return s.getWorkspace(ctx, workspaceID, fileID, callerID)
}

func (s *stubFileRetentionService) UpdateWorkspaceFileRetention(ctx context.Context, workspaceID, fileID, callerID uuid.UUID, req service.FileRetentionUpdateRequest) (*service.WorkspaceFileRetentionResult, error) {
	return s.updateWorkspace(ctx, workspaceID, fileID, callerID, req)
}

func TestUpdatePersonalFileRetentionDecodesExplicitNull(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	callerID := uuid.New()
	srv.fileRetention = &stubFileRetentionService{
		updatePersonal: func(_ context.Context, fileID int32, gotCaller uuid.UUID, req service.FileRetentionUpdateRequest) (*service.PersonalFileRetentionResult, error) {
			assert.Equal(t, int32(7), fileID)
			assert.Equal(t, callerID, gotCaller)
			assert.True(t, req.VersionRetentionSeconds.Set)
			assert.Nil(t, req.VersionRetentionSeconds.Value)
			return &service.PersonalFileRetentionResult{
				FileID: 7, VersionRetentionSeconds: 604800,
				VersionRetentionSecondsSource: service.RetentionSourcePlan,
				NextEvaluation:                "deferred",
			}, nil
		},
	}
	router := chi.NewRouter()
	router.Patch("/files/{file_id}/retention", srv.updatePersonalFileRetention)
	req := httptest.NewRequest(http.MethodPatch, "/files/7/retention", strings.NewReader(`{"version_retention_seconds":null}`))
	req = injectAuth(req, "owner@example.com", callerID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"version_retention_seconds_source":"plan"`)
}

func TestUpdateWorkspaceFileRetentionReportsFieldError(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	srv.fileRetention = &stubFileRetentionService{
		updateWorkspace: func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, service.FileRetentionUpdateRequest) (*service.WorkspaceFileRetentionResult, error) {
			return nil, &service.PlanValidationError{
				Field: "version_retention_seconds",
				Rule:  "must be between 3600 and 31536000",
			}
		},
	}
	router := chi.NewRouter()
	router.Patch("/workspaces/{workspace_id}/files/{file_id}/retention", srv.updateWorkspaceFileRetention)
	path := "/workspaces/" + uuid.NewString() + "/files/" + uuid.NewString() + "/retention"
	req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(`{"version_retention_seconds":3599}`))
	req = injectAuth(req, "admin@example.com", uuid.NewString(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), `"field":"version_retention_seconds"`)
}

func TestGetWorkspaceFileRetentionForbidden(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	srv.fileRetention = &stubFileRetentionService{
		getWorkspace: func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (*service.WorkspaceFileRetentionResult, error) {
			return nil, service.ErrWsForbidden
		},
	}
	router := chi.NewRouter()
	router.Get("/workspaces/{workspace_id}/files/{file_id}/retention", srv.getWorkspaceFileRetention)
	path := "/workspaces/" + uuid.NewString() + "/files/" + uuid.NewString() + "/retention"
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req = injectAuth(req, "viewer@example.com", uuid.NewString(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
}

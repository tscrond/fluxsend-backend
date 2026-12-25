package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/service"
)

type stubVersionOperationHistory struct {
	personal  func(context.Context, uuid.UUID, int32, string, int) (*service.VersionOperationPage, error)
	workspace func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string, int) (*service.VersionOperationPage, error)
}

func (s *stubVersionOperationHistory) ListPersonalVersionOperations(ctx context.Context, userID uuid.UUID, fileID int32, cursor string, limit int) (*service.VersionOperationPage, error) {
	return s.personal(ctx, userID, fileID, cursor, limit)
}

func (s *stubVersionOperationHistory) ListWorkspaceVersionOperations(ctx context.Context, workspaceID, fileID, callerID uuid.UUID, cursor string, limit int) (*service.VersionOperationPage, error) {
	return s.workspace(ctx, workspaceID, fileID, callerID, cursor, limit)
}

func TestListPersonalVersionOperations(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	userID := uuid.New()
	created := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	srv.operationHistory = &stubVersionOperationHistory{
		personal: func(_ context.Context, gotUser uuid.UUID, fileID int32, cursor string, limit int) (*service.VersionOperationPage, error) {
			assert.Equal(t, userID, gotUser)
			assert.Equal(t, int32(42), fileID)
			assert.Equal(t, "opaque", cursor)
			assert.Equal(t, 10, limit)
			return &service.VersionOperationPage{
				Operations: []service.VersionOperationRow{{
					ID: uuid.New(), ActorKind: "session", ActorID: userID.String(),
					ActorDisplay: "Ada", Action: service.VersionActionRestore,
					Outcome: service.VersionOutcomeSucceeded, CreatedAt: created,
				}},
				NextCursor: "next",
			}, nil
		},
	}
	router := chi.NewRouter()
	router.Get("/files/{file_id}/version-operations", srv.listPersonalVersionOperations)
	req := httptest.NewRequest(http.MethodGet, "/files/42/version-operations?cursor=opaque&limit=10", nil)
	req = injectAuth(req, "ada@example.test", userID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Response service.VersionOperationPage `json:"response"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Response.Operations, 1)
	assert.Equal(t, service.VersionActionRestore, body.Response.Operations[0].Action)
	assert.Equal(t, "next", body.Response.NextCursor)
}

func TestListWorkspaceVersionOperationsMapsForbidden(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	callerID := uuid.New()
	workspaceID := uuid.New()
	fileID := uuid.New()
	srv.operationHistory = &stubVersionOperationHistory{
		workspace: func(_ context.Context, gotWorkspace, gotFile, gotCaller uuid.UUID, cursor string, limit int) (*service.VersionOperationPage, error) {
			assert.Equal(t, workspaceID, gotWorkspace)
			assert.Equal(t, fileID, gotFile)
			assert.Equal(t, callerID, gotCaller)
			assert.Empty(t, cursor)
			assert.Equal(t, 0, limit)
			return nil, service.ErrWsForbidden
		},
	}
	router := chi.NewRouter()
	router.Get("/workspaces/{workspace_id}/files/{file_id}/version-operations", srv.listWorkspaceVersionOperations)
	req := httptest.NewRequest(
		http.MethodGet,
		"/workspaces/"+workspaceID.String()+"/files/"+fileID.String()+"/version-operations",
		nil,
	)
	req = injectAuth(req, "viewer@example.test", callerID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "forbidden")
}

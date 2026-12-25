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
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/config"
	"github.com/tscrond/fluxsend-backend/internal/scope"
	"github.com/tscrond/fluxsend-backend/internal/userdata"
)

func newCLIScopeTestServer() *CLIServer {
	return &CLIServer{CoreHandlers: NewCoreHandlers(config.BackendConfig{}, CoreHandlersDependencies{
		Log: zap.NewNop().Sugar(),
	})}
}

func TestWorkspaceShareAPIKeyScopes_ReadWriteDelete(t *testing.T) {
	srv := newCLIScopeTestServer()
	required := []scope.Scope{scope.WorkspacesSharesRead, scope.WorkspacesSharesWrite, scope.WorkspacesSharesDelete}
	for _, requiredScope := range required {
		t.Run(requiredScope.String(), func(t *testing.T) {
			reached := false
			handler := srv.requireScope(requiredScope)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reached = true
				w.WriteHeader(http.StatusNoContent)
			}))

			denied := httptest.NewRequest(http.MethodGet, "/workspaces/id/shares", nil)
			denied = denied.WithContext(context.WithValue(denied.Context(), userdata.APIKeyScopesContextKey, []string{scope.WorkspacesFilesWrite.String()}))
			deniedRec := httptest.NewRecorder()
			handler.ServeHTTP(deniedRec, denied)
			assert.Equal(t, http.StatusForbidden, deniedRec.Code)
			assert.False(t, reached)

			allowed := httptest.NewRequest(http.MethodGet, "/workspaces/id/shares", nil)
			allowed = allowed.WithContext(context.WithValue(allowed.Context(), userdata.APIKeyScopesContextKey, []string{requiredScope.String()}))
			allowedRec := httptest.NewRecorder()
			handler.ServeHTTP(allowedRec, allowed)
			assert.Equal(t, http.StatusNoContent, allowedRec.Code)
			assert.True(t, reached)
		})
	}
}

func TestWorkspaceShareAPIKeyRoutes_RequireBoundWorkspace(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
	}{
		{name: "list", method: http.MethodGet, path: "/workspaces/{workspace_id}/shares"},
		{name: "create", method: http.MethodPost, path: "/workspaces/{workspace_id}/files/{file_id}/shares"},
		{name: "revoke", method: http.MethodPost, path: "/workspaces/{workspace_id}/shares/{share_id}/revoke"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := newCLIScopeTestServer()
			boundWorkspace, requestedWorkspace, fileID, shareID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
			reached := false
			handler := srv.requireKeyBinding(routeDomainWorkspace, true)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				reached = true
				w.WriteHeader(http.StatusNoContent)
			}))
			router := chi.NewRouter()
			router.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ctx := context.WithValue(r.Context(), cliKeyBindingCtxKey, cliKeyBinding{
						bindingType: apiKeyBindingWorkspace,
						workspaceID: boundWorkspace,
					})
					next.ServeHTTP(w, r.WithContext(ctx))
				})
			})
			router.Method(tc.method, tc.path, handler)
			concretePath := strings.NewReplacer(
				"{workspace_id}", requestedWorkspace.String(),
				"{file_id}", fileID.String(),
				"{share_id}", shareID.String(),
			).Replace(tc.path)

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(tc.method, concretePath, nil))
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.False(t, reached)
			assert.Contains(t, rec.Body.String(), "workspace_scope_violation")

			matchingPath := strings.Replace(concretePath, requestedWorkspace.String(), boundWorkspace.String(), 1)
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(tc.method, matchingPath, nil))
			assert.Equal(t, http.StatusNoContent, rec.Code)
			assert.True(t, reached)
		})
	}
}

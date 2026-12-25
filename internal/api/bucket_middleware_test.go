package api

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestEnsureUploadBucket_CreatesBucketBeforeUpload(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	called := false

	deps.stor.EXPECT().CreateBucketIfNotExists(gomock.Any(), userID.String()).Return(nil)

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	})
	req := injectAuth(httptest.NewRequest(http.MethodPost, "/files/uploads", nil), "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	w := httptest.NewRecorder()

	srv.ensureUploadBucket(next).ServeHTTP(w, req)

	assert.True(t, called)
	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestEnsureUploadBucket_ContinuesWhenBucketCreationFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	called := false

	deps.stor.EXPECT().CreateBucketIfNotExists(gomock.Any(), userID.String()).Return(errors.New("storage unavailable"))

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	})
	req := injectAuth(httptest.NewRequest(http.MethodPost, "/files/uploads", nil), "test@example.com", userID.String(), defaultPlan(uuid.NewString()))
	w := httptest.NewRecorder()

	srv.ensureUploadBucket(next).ServeHTTP(w, req)

	assert.True(t, called)
	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestFileUploadRoutes_CreateBucketBeforeHandler(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	userID := uuid.New()
	injectTestAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, injectAuth(r, "test@example.com", userID.String(), defaultPlan(uuid.NewString())))
		})
	}

	deps.stor.EXPECT().CreateBucketIfNotExists(gomock.Any(), userID.String()).Return(nil)

	router := chi.NewRouter()
	srv.registerFileRoutes(router, injectTestAuth)
	req := httptest.NewRequest(http.MethodPost, "/files/uploads", strings.NewReader("{"))
	w := httptest.NewRecorder()

	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestAuthMiddleware_DoesNotCreateBucket(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, deps := newTestServer(ctrl)
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	userID := uuid.New()
	sessionID := uuid.New()
	identityID := uuid.New()
	planID := uuid.New()
	now := time.Now()

	deps.repo.EXPECT().Queries().Return(sqlc.New(db)).Times(3)
	mock.ExpectQuery("SELECT id, user_id, provider, provider_access_token, expires_at, created_at FROM sessions").
		WithArgs(sessionID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "provider", "provider_access_token", "expires_at", "created_at"}).
			AddRow(sessionID, userID, "password", sql.NullString{}, now.Add(time.Hour), now))
	mock.ExpectQuery("SELECT u.id, u.user_email").
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_email", "user_bucket", "created_at", "plan_id", "plan_name",
			"max_file_size_bytes", "max_total_storage_bytes", "max_files", "max_files_sent_per_day",
			"max_shares_per_day", "max_user_workspaces", "max_files_workspace",
			"max_total_storage_bytes_workspace", "max_users_workspace", "max_workspace_folders",
			"max_private_api_keys", "max_workspace_api_keys", "max_file_versions", "version_retention_seconds",
		}).AddRow(
			userID, "test@example.com", sql.NullString{}, now, planID, "unlimited",
			int64(0), int64(0), int32(0), int32(0), int32(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0),
			int64(50), int64(604800),
		))
	mock.ExpectQuery("SELECT id, user_id, provider, provider_user_id, email, email_verified, name, avatar_url, created_at FROM identities").
		WithArgs(userID).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "provider", "provider_user_id", "email", "email_verified", "name", "avatar_url", "created_at"}).
			AddRow(identityID, userID, "password", "test@example.com", sql.NullString{String: "test@example.com", Valid: true}, sql.NullBool{}, sql.NullString{}, sql.NullString{}, now))

	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodGet, "/files/tree", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionID.String()})
	w := httptest.NewRecorder()

	srv.authMiddleware(next).ServeHTTP(w, req)

	assert.True(t, nextCalled)
	assert.Equal(t, http.StatusNoContent, w.Code)
	require.NoError(t, mock.ExpectationsWereMet())
}

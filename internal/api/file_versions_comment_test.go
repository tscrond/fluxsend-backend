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

func TestUpdatePersonalFileVersionComment(t *testing.T) {
	ctrl := gomock.NewController(t)
	srv, _ := newTestServer(ctrl)
	userID := uuid.New()
	versionID := uuid.New()
	expectedID := uuid.New()
	srv.versions = &stubFileVersionService{
		updatePersonal: func(_ context.Context, gotUserID uuid.UUID, fileID int32, gotVersionID uuid.UUID, comment string, expected *uuid.UUID) (*service.FileVersionResult, error) {
			assert.Equal(t, userID, gotUserID)
			assert.Equal(t, int32(7), fileID)
			assert.Equal(t, versionID, gotVersionID)
			assert.Equal(t, "approved", comment)
			require.NotNil(t, expected)
			assert.Equal(t, expectedID, *expected)
			return &service.FileVersionResult{ID: versionID, VersionNumber: 2, Comment: comment}, nil
		},
	}

	router := chi.NewRouter()
	router.Patch("/files/{file_id}/versions/{version_id}", srv.updatePersonalFileVersionComment)
	req := httptest.NewRequest(http.MethodPatch, "/files/7/versions/"+versionID.String(), strings.NewReader(
		`{"comment":"approved","expected_current_version_id":"`+expectedID.String()+`"}`,
	))
	req = injectAuth(req, "owner@example.com", userID.String(), defaultPlan(uuid.NewString()))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"comment":"approved"`)
}

func TestUpdateFileVersionCommentRejectsMissingOrNullComment(t *testing.T) {
	for _, body := range []string{`{}`, `{"comment":null}`, `{"comment":5}`} {
		t.Run(body, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			srv, _ := newTestServer(ctrl)
			srv.versions = &stubFileVersionService{}
			router := chi.NewRouter()
			router.Patch("/files/{file_id}/versions/{version_id}", srv.updatePersonalFileVersionComment)
			req := httptest.NewRequest(http.MethodPatch, "/files/7/versions/"+uuid.NewString(), strings.NewReader(body))
			req = injectAuth(req, "owner@example.com", uuid.NewString(), defaultPlan(uuid.NewString()))
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}
}

func TestUpdateFileVersionCommentMapsCommentValidationErrors(t *testing.T) {
	tests := []struct {
		err  error
		code string
	}{
		{service.ErrVersionCommentTooLong, "comment_too_long"},
		{service.ErrVersionCommentInvalid, "invalid_comment"},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeVersionError(rec, tt.err)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.code)
		})
	}
}

package api

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tscrond/fluxsend-backend/internal/service"
)

func TestWritePlanErrorReportsValidationField(t *testing.T) {
	recorder := httptest.NewRecorder()
	writePlanError(recorder, &service.PlanValidationError{
		Field: "max_file_versions",
		Rule:  "must be between 1 and 10000",
	})

	assert.Equal(t, 400, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "max_file_versions must be between 1 and 10000")
}

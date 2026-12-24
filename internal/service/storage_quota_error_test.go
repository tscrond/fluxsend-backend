package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func TestPersonalUploadQuotaErrorIncludesRemovableCandidate(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	ownerID := uuid.New()
	candidateID := uuid.New()

	q.EXPECT().GetOldestRemovablePersonalFileVersion(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg sqlc.GetOldestRemovablePersonalFileVersionParams) (sqlc.GetOldestRemovablePersonalFileVersionRow, error) {
			assert.Equal(t, ownerID, arg.OwnerID)
			return sqlc.GetOldestRemovablePersonalFileVersionRow{
				VersionID:      candidateID,
				PersonalFileID: sql.NullInt32{Int32: 9, Valid: true},
				FileName:       "report.pdf",
				VersionNumber:  2,
				Size:           40,
			}, nil
		})

	err := personalUploadQuotaError(context.Background(), q, ownerID, sqlc.CheckUploadQuotaIncomingRow{
		StorageExceeded:      true,
		CurrentBytes:         100,
		HistoryBytes:         50,
		TotalBytes:           150,
		MaxTotalStorageBytes: 300,
	}, 200, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrStorageQuotaExceeded)

	var quotaErr *StorageQuotaError
	require.True(t, errors.As(err, &quotaErr))
	assert.Equal(t, int64(150), quotaErr.Details.RemainingBytes)
	require.NotNil(t, quotaErr.Details.Candidate)
	assert.Equal(t, candidateID, quotaErr.Details.Candidate.VersionID)
	assert.Equal(t, "9", quotaErr.Details.Candidate.FileID)
}

func TestWorkspaceUploadQuotaErrorWithoutCandidate(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	workspaceID := uuid.New()
	callerID := uuid.New()

	q.EXPECT().GetOldestRemovableWorkspaceFileVersion(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, arg sqlc.GetOldestRemovableWorkspaceFileVersionParams) (sqlc.GetOldestRemovableWorkspaceFileVersionRow, error) {
			assert.Equal(t, callerID, arg.CallerID)
			assert.False(t, arg.CanDeleteAny)
			return sqlc.GetOldestRemovableWorkspaceFileVersionRow{}, sql.ErrNoRows
		})

	err := workspaceUploadQuotaError(context.Background(), q, workspaceID, sqlc.CheckWorkspaceResourceQuotaRow{
		StorageExceeded:               true,
		CurrentBytes:                  100,
		HistoryBytes:                  50,
		TotalBytes:                    150,
		MaxTotalStorageBytesWorkspace: 300,
	}, 200, nil, callerID, false)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrWorkspaceStorageQuotaExceeded)

	var quotaErr *StorageQuotaError
	require.True(t, errors.As(err, &quotaErr))
	assert.Nil(t, quotaErr.Details.Candidate)
	assert.Equal(t, int64(150), quotaErr.Details.RemainingBytes)
}

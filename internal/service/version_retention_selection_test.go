package service

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
	"go.uber.org/zap"
)

func TestSelectRetentionCandidates_CountKeepsCurrentAndNewestNonCurrent(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	versions := retentionVersions(now, []int32{1, 2, 3, 4, 5}, 5)
	limit := int64(3)

	candidates, skipped := selectRetentionCandidates(
		versions,
		RetentionPolicy{MaxVersions: &limit},
		now,
		nil,
	)

	require.Zero(t, skipped)
	require.Len(t, candidates, 2)
	assert.Equal(t, int32(1), candidates[0].VersionNumber)
	assert.Equal(t, int32(2), candidates[1].VersionNumber)
	assert.Equal(t, RetentionPolicyReasonCount, candidates[0].Reason)
	assert.Equal(t, RetentionPolicyReasonCount, candidates[1].Reason)
}

func TestSelectRetentionCandidates_AgeKeepsExactBoundary(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	cutoff := now.Add(-48 * time.Hour)
	versions := []RetentionVersion{
		{VersionID: uuid.New(), VersionNumber: 3, Size: 10, CreatedAt: now, IsCurrent: true},
		{VersionID: uuid.New(), VersionNumber: 2, Size: 10, CreatedAt: cutoff},
		{VersionID: uuid.New(), VersionNumber: 1, Size: 10, CreatedAt: cutoff.Add(-time.Nanosecond)},
	}
	days := int64(2)

	candidates, _ := selectRetentionCandidates(
		versions,
		RetentionPolicy{RetentionDays: &days},
		now,
		nil,
	)

	require.Len(t, candidates, 1)
	assert.Equal(t, int32(1), candidates[0].VersionNumber)
	assert.Equal(t, RetentionPolicyReasonAge, candidates[0].Reason)
}

func TestSelectRetentionCandidates_CombinedPoliciesUseUnion(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	limit := int64(3)
	days := int64(30)
	versions := []RetentionVersion{
		{VersionID: uuid.New(), VersionNumber: 4, Size: 10, CreatedAt: now, IsCurrent: true},
		{VersionID: uuid.New(), VersionNumber: 3, Size: 10, CreatedAt: now.Add(-time.Hour)},
		{VersionID: uuid.New(), VersionNumber: 2, Size: 10, CreatedAt: now.Add(-31 * 24 * time.Hour)},
		{VersionID: uuid.New(), VersionNumber: 1, Size: 10, CreatedAt: now.Add(-time.Hour)},
	}

	candidates, _ := selectRetentionCandidates(
		versions,
		RetentionPolicy{MaxVersions: &limit, RetentionDays: &days},
		now,
		nil,
	)

	require.Len(t, candidates, 2)
	assert.Equal(t, int32(2), candidates[0].VersionNumber)
	assert.Equal(t, RetentionPolicyReasonAge, candidates[0].Reason)
	assert.Equal(t, int32(1), candidates[1].VersionNumber)
	assert.Equal(t, RetentionPolicyReasonCount, candidates[1].Reason)
}

func TestSelectRetentionCandidates_AgeTiesUseVersionNumber(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	old := now.Add(-72 * time.Hour)
	days := int64(1)
	versions := []RetentionVersion{
		{VersionID: uuid.New(), VersionNumber: 3, Size: 10, CreatedAt: now, IsCurrent: true},
		{VersionID: uuid.New(), VersionNumber: 2, Size: 10, CreatedAt: old},
		{VersionID: uuid.New(), VersionNumber: 1, Size: 10, CreatedAt: old},
	}
	candidates, _ := selectRetentionCandidates(versions, RetentionPolicy{RetentionDays: &days}, now, nil)
	require.Len(t, candidates, 2)
	assert.Equal(t, int32(1), candidates[0].VersionNumber)
	assert.Equal(t, int32(2), candidates[1].VersionNumber)
}

func TestSelectRetentionCandidates_NeverDeletesCurrentFutureOrProtected(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	limit := int64(1)
	versions := []RetentionVersion{
		{VersionID: uuid.New(), VersionNumber: 6, Size: 10, CreatedAt: now, IsCurrent: true},
		{VersionID: uuid.New(), VersionNumber: 5, Size: 0, CreatedAt: now.Add(-time.Hour)},
		{VersionID: uuid.New(), VersionNumber: 4, Size: 10, CreatedAt: now.Add(time.Hour)},
		{VersionID: uuid.New(), VersionNumber: 3, Size: 10, CreatedAt: now.Add(-time.Hour)},
		{VersionID: uuid.New(), VersionNumber: 2, Size: 10, CreatedAt: now.Add(-time.Hour)},
		{VersionID: uuid.New(), VersionNumber: 1, Size: 10, CreatedAt: now.Add(-time.Hour)},
	}

	candidates, skipped := selectRetentionCandidates(
		versions,
		RetentionPolicy{MaxVersions: &limit},
		now,
		func(candidate RetentionCandidate) bool {
			return candidate.VersionNumber == 3
		},
	)

	require.Len(t, candidates, 3)
	assert.Equal(t, []int32{1, 2, 5}, []int32{
		candidates[0].VersionNumber,
		candidates[1].VersionNumber,
		candidates[2].VersionNumber,
	})
	assert.Equal(t, 2, skipped)
}

func TestSelectRetentionCandidates_DoesNotTreatWithoutCurrentAsDeletable(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	limit := int64(1)
	versions := []RetentionVersion{
		{VersionID: uuid.New(), VersionNumber: 2, Size: 10, CreatedAt: now.Add(-time.Hour)},
		{VersionID: uuid.New(), VersionNumber: 1, Size: 10, CreatedAt: now.Add(-time.Hour)},
	}
	candidates, _ := selectRetentionCandidates(versions, RetentionPolicy{MaxVersions: &limit}, now, nil)
	assert.Empty(t, candidates)
}

func TestSelectAndCreateJobs_CancellationStopsBeforeMutation(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	fileID := int32(7)
	limit := int64(1)
	versions := []RetentionVersion{
		{VersionID: uuid.New(), PersonalFileID: &fileID, VersionNumber: 2, Size: 10, CreatedAt: now, IsCurrent: true},
		{VersionID: uuid.New(), PersonalFileID: &fileID, VersionNumber: 1, Size: 10, CreatedAt: now.Add(-time.Hour)},
	}
	svc := NewVersionRetentionService(zap.NewNop().Sugar(), sqlc.New(nil), nil, nil, VersionRetentionOptions{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	selection := svc.selectAndCreateJobs(
		ctx,
		sqlc.New(nil),
		uuid.New(),
		RetentionPolicy{MaxVersions: &limit},
		versions,
		5,
		100,
		false,
		now,
		RetentionScopePersonal,
	)

	assert.ErrorIs(t, selection.err, context.Canceled)
	assert.Empty(t, selection.jobs)
}

func TestSelectRetentionCandidates_IsIdempotentAfterSelectedRowsDisappear(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	limit := int64(2)
	versions := retentionVersions(now, []int32{1, 2, 3}, 3)
	first, _ := selectRetentionCandidates(versions, RetentionPolicy{MaxVersions: &limit}, now, nil)
	require.Len(t, first, 1)

	remaining := []RetentionVersion{versions[0], versions[2]}
	second, _ := selectRetentionCandidates(remaining, RetentionPolicy{MaxVersions: &limit}, now, nil)
	assert.Empty(t, second)
}

func retentionVersions(now time.Time, numbers []int32, current int32) []RetentionVersion {
	versions := make([]RetentionVersion, 0, len(numbers))
	for _, number := range numbers {
		versions = append(versions, RetentionVersion{
			VersionID: uuid.New(), VersionNumber: number, Size: 10,
			CreatedAt: now.Add(-time.Duration(current-number) * time.Minute),
			IsCurrent: number == current,
		})
	}
	return versions
}

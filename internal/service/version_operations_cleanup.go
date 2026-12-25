package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

type VersionOperationCleanupCandidate struct {
	ID                        uuid.UUID `json:"id"`
	CreatedAt                 time.Time `json:"created_at"`
	EffectiveRetentionSeconds int64     `json:"effective_retention_seconds"`
}

type VersionOperationCleanupResult struct {
	Mode       string                             `json:"mode"`
	Scanned    int64                              `json:"scanned"`
	Deleted    int64                              `json:"deleted"`
	Candidates []VersionOperationCleanupCandidate `json:"candidates,omitempty"`
	NextCursor string                             `json:"next_cursor,omitempty"`
	Done       bool                               `json:"done"`
}

// CleanupOperationHistory removes one bounded page of events whose affected
// file or upload owner is currently past its effective age limit.
func (s *VersionRetentionService) CleanupOperationHistory(
	ctx context.Context,
	dryRun bool,
) (VersionOperationCleanupResult, error) {
	s.cleanupMu.Lock()
	defer s.cleanupMu.Unlock()

	result := VersionOperationCleanupResult{Mode: RetentionModeLive}
	if dryRun {
		result.Mode = RetentionModeDryRun
	}
	now := s.now().UTC()
	limit := int32(s.options.BatchSize)
	if limit <= 0 {
		limit = int32(DefaultVersionRetentionBatchSize)
	}
	if dryRun {
		afterID := s.dryRunCleanupCursor
		rows, err := s.queries.ListExpiredVersionOperations(ctx, sqlc.ListExpiredVersionOperationsParams{
			AfterID:  afterID,
			Now:      now,
			RowLimit: limit,
		})
		if err != nil {
			return result, err
		}
		result.Candidates = make([]VersionOperationCleanupCandidate, 0, len(rows))
		for _, row := range rows {
			result.Candidates = append(result.Candidates, VersionOperationCleanupCandidate{
				ID: row.ID, CreatedAt: row.CreatedAt,
				EffectiveRetentionSeconds: row.EffectiveRetentionSeconds,
			})
		}
		s.finishOperationCleanup(&s.dryRunCleanupCursor, &result, len(rows), func() uuid.UUID { return rows[len(rows)-1].ID }, int(limit))
		return result, nil
	}

	rows, err := s.queries.DeleteExpiredVersionOperations(ctx, sqlc.DeleteExpiredVersionOperationsParams{
		AfterID:  s.cleanupCursor,
		Now:      now,
		RowLimit: limit,
	})
	if err != nil {
		return result, err
	}
	result.Deleted = int64(len(rows))
	s.finishOperationCleanup(&s.cleanupCursor, &result, len(rows), func() uuid.UUID { return rows[len(rows)-1].ID }, int(limit))
	return result, nil
}

func (s *VersionRetentionService) finishOperationCleanup(
	cursor *uuid.UUID,
	result *VersionOperationCleanupResult,
	count int,
	lastID func() uuid.UUID,
	limit int,
) {
	result.Scanned = int64(count)
	if count < limit {
		*cursor = uuid.Nil
		result.Done = true
		return
	}
	last := lastID()
	*cursor = last
	result.NextCursor = last.String()
}

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"go.uber.org/zap"

	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/operation"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

const (
	DefaultVersionRetentionInterval     = 6 * time.Hour
	DefaultVersionRetentionBatchSize    = 25
	DefaultVersionRetentionMaxBytes     = 100 << 20
	DefaultVersionRetentionRetryDelay   = time.Hour
	DefaultVersionRetentionReleaseLease = 10 * time.Minute
	RetentionPolicyReasonCount          = "count"
	RetentionPolicyReasonAge            = "age"
	RetentionPolicyReasonCountAndAge    = "count_and_age"
	RetentionScopePersonal              = "personal"
	RetentionScopeWorkspace             = "workspace"
	RetentionModeLive                   = "live"
	RetentionModeDryRun                 = "dry_run"
	retentionReleaseErrorCode           = "storage_delete_failed"
	retentionReleaseFailureBackoffFloor = time.Second
)

type VersionRetentionOptions struct {
	Interval   time.Duration
	BatchSize  int
	MaxBytes   int64
	RetryDelay time.Duration
	Observer   VersionRetentionObserver
}

type VersionRetentionObserver interface {
	RecordRetentionRun(mode, outcome string, deleted, failed int, releasedBytes int64)
	SetRetentionBacklog(scope string, versions, bytes int64)
	SetRetentionReleaseBacklog(versions, bytes int64)
}

type RetentionPolicy struct {
	MaxVersions             *int64
	VersionRetentionSeconds *int64
}

type RetentionVersion struct {
	VersionID                   uuid.UUID
	PersonalFileID              *int32
	WorkspaceFileID             *uuid.UUID
	WorkspaceID                 *uuid.UUID
	VersionNumber               int32
	Size                        int64
	CreatedAt                   time.Time
	IsCurrent                   bool
	StorageKey                  string
	FileVersionRetentionSeconds *int64
}

type RetentionCandidate struct {
	Scope           string     `json:"scope"`
	PersonalFileID  *int32     `json:"personal_file_id,omitempty"`
	WorkspaceID     *uuid.UUID `json:"workspace_id,omitempty"`
	WorkspaceFileID *uuid.UUID `json:"workspace_file_id,omitempty"`
	VersionID       uuid.UUID  `json:"version_id"`
	VersionNumber   int32      `json:"version_number"`
	Size            int64      `json:"size"`
	CreatedAt       time.Time  `json:"created_at"`
	Reason          string     `json:"reason"`
	StorageKey      string     `json:"-"`
}

type RetentionRunResult struct {
	Mode             string                        `json:"mode"`
	Scanned          int64                         `json:"scanned"`
	Deleted          int64                         `json:"deleted"`
	Skipped          int64                         `json:"skipped"`
	Failed           int64                         `json:"failed"`
	Bytes            int64                         `json:"bytes"`
	EstimatedBytes   int64                         `json:"estimated_bytes,omitempty"`
	Candidates       []RetentionCandidate          `json:"candidates,omitempty"`
	OperationHistory VersionOperationCleanupResult `json:"operation_history"`
}

type RetentionProtectionFunc func(context.Context, RetentionCandidate, time.Time) (bool, error)

type VersionRetentionService struct {
	log                 *zap.SugaredLogger
	queries             sqlc.Querier
	repo                repo.Repository
	storage             storagetypes.ObjectStorage
	options             VersionRetentionOptions
	now                 func() time.Time
	protect             RetentionProtectionFunc
	runMu               sync.Mutex
	cursorMu            sync.Mutex
	cleanupMu           sync.Mutex
	personal            uuid.UUID
	workspace           uuid.UUID
	nextFirst           string
	cleanupCursor       uuid.UUID
	dryRunCleanupCursor uuid.UUID
}

func NormalizeVersionRetentionOptions(options VersionRetentionOptions) VersionRetentionOptions {
	if options.Interval <= 0 {
		options.Interval = DefaultVersionRetentionInterval
	}
	if options.BatchSize <= 0 {
		options.BatchSize = DefaultVersionRetentionBatchSize
	}
	if options.MaxBytes <= 0 {
		options.MaxBytes = DefaultVersionRetentionMaxBytes
	}
	if options.RetryDelay <= 0 {
		options.RetryDelay = DefaultVersionRetentionRetryDelay
	}
	if options.RetryDelay < retentionReleaseFailureBackoffFloor {
		options.RetryDelay = retentionReleaseFailureBackoffFloor
	}
	return options
}

func NewVersionRetentionService(
	log *zap.SugaredLogger,
	queries sqlc.Querier,
	repository repo.Repository,
	storage storagetypes.ObjectStorage,
	options VersionRetentionOptions,
) *VersionRetentionService {
	return &VersionRetentionService{
		log:       log,
		queries:   queries,
		repo:      repository,
		storage:   storage,
		options:   NormalizeVersionRetentionOptions(options),
		now:       time.Now,
		nextFirst: RetentionScopePersonal,
	}
}

func (s *VersionRetentionService) SetProtectionHook(hook RetentionProtectionFunc) {
	s.protect = hook
}

func (s *VersionRetentionService) Start(ctx context.Context) {
	go s.runPeriodic(ctx)
}

func (s *VersionRetentionService) runPeriodic(ctx context.Context) {
	s.runAndLog(ctx)
	ticker := time.NewTicker(s.options.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runAndLog(ctx)
		}
	}
}

func (s *VersionRetentionService) runAndLog(ctx context.Context) {
	result, err := s.RunOnce(ctx)
	if err != nil {
		s.log.Errorw(
			"version retention run failed",
			"mode", result.Mode,
			"scanned", result.Scanned,
			"deleted", result.Deleted,
			"skipped", result.Skipped,
			"failed", result.Failed,
			"bytes", result.Bytes,
			"error", err,
		)
		return
	}
	if result.Deleted > 0 || result.Failed > 0 {
		s.log.Infow(
			"version retention run completed",
			"mode", result.Mode,
			"scanned", result.Scanned,
			"deleted", result.Deleted,
			"skipped", result.Skipped,
			"failed", result.Failed,
			"bytes", result.Bytes,
		)
	}
}

func (s *VersionRetentionService) RunOnce(ctx context.Context) (RetentionRunResult, error) {
	return s.run(ctx, false)
}

func (s *VersionRetentionService) DryRun(ctx context.Context) (RetentionRunResult, error) {
	return s.run(ctx, true)
}

func (s *VersionRetentionService) run(ctx context.Context, dryRun bool) (result RetentionRunResult, err error) {
	if s.repo == nil {
		return result, fmt.Errorf("version retention requires repository transaction support")
	}
	if s.storage == nil {
		return result, fmt.Errorf("version retention requires object storage")
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()

	result.Mode = RetentionModeLive
	if dryRun {
		result.Mode = RetentionModeDryRun
	}
	now := s.now().UTC()
	batchSize := s.options.BatchSize
	maxBytes := s.options.MaxBytes
	var runErrors []error

	var dueJobs []sqlc.FileVersionRetentionRelease
	if dryRun {
		dueRows, listErr := s.queries.ListDueFileVersionRetentionReleases(ctx, sqlc.ListDueFileVersionRetentionReleasesParams{
			Now: now, MaxBytes: maxBytes, RowLimit: int32(batchSize),
		})
		if listErr != nil {
			return result, listErr
		}
		dueJobs = make([]sqlc.FileVersionRetentionRelease, 0, len(dueRows))
		for _, row := range dueRows {
			dueJobs = append(dueJobs, sqlc.FileVersionRetentionRelease{
				VersionID: row.VersionID, Scope: row.Scope,
				PersonalFileID: row.PersonalFileID, WorkspaceFileID: row.WorkspaceFileID,
				WorkspaceID: row.WorkspaceID, Bucket: row.Bucket, StorageKey: row.StorageKey,
				Size: row.Size, State: row.State, ClaimToken: row.ClaimToken,
				LeaseExpiresAt: row.LeaseExpiresAt, RetryAfter: row.RetryAfter,
				Attempts: row.Attempts, LastErrorCode: row.LastErrorCode,
				CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
			})
		}
		for _, job := range dueJobs {
			candidate := candidateFromRelease(job)
			result.Scanned++
			result.EstimatedBytes += candidate.Size
			result.Candidates = append(result.Candidates, candidate)
		}
	} else if batchSize > 0 && maxBytes > 0 {
		dueJobs, err = s.queries.ClaimDueFileVersionRetentionReleases(ctx, sqlc.ClaimDueFileVersionRetentionReleasesParams{
			ClaimToken: uuid.New(), LeaseExpiresAt: now.Add(DefaultVersionRetentionReleaseLease),
			Now: now, MaxBytes: maxBytes, RowLimit: int32(batchSize),
		})
		if err != nil {
			return result, err
		}
		result.Scanned += int64(len(dueJobs))
		if len(dueJobs) > 0 {
			released, releaseErr := s.releaseJobs(ctx, dueJobs, now)
			addReleaseOutcome(&result, released)
			if releaseErr != nil {
				runErrors = append(runErrors, releaseErr)
			}
		}
	}

	used := len(dueJobs)
	usedBytes := int64(0)
	for _, job := range dueJobs {
		usedBytes += job.Size
	}
	remaining := batchSize - used
	remainingBytes := maxBytes - usedBytes
	if remainingBytes < 0 {
		remainingBytes = 0
	}
	if remaining > 0 && remainingBytes > 0 {
		first := s.takeFirstScope()
		second := RetentionScopeWorkspace
		if first == RetentionScopeWorkspace {
			second = RetentionScopePersonal
		}
		firstCap := (remaining + 1) / 2
		firstResult, firstErr := s.selectScopeBatch(ctx, first, firstCap, remainingBytes, dryRun, now)
		addSelectionOutcome(&result, firstResult, dryRun)
		if firstErr != nil {
			runErrors = append(runErrors, firstErr)
		} else {
			used += firstResult.batchCount()
			usedBytes += firstResult.bytes()
			remaining = batchSize - used
			remainingBytes = maxBytes - usedBytes
			if remainingBytes < 0 {
				remainingBytes = 0
			}
		}
		if remaining > 0 && remainingBytes > 0 && ctx.Err() == nil {
			secondResult, secondErr := s.selectScopeBatch(ctx, second, remaining, remainingBytes, dryRun, now)
			addSelectionOutcome(&result, secondResult, dryRun)
			if secondErr != nil {
				runErrors = append(runErrors, secondErr)
			}
		}
	}

	cleanupResult, cleanupErr := s.CleanupOperationHistory(ctx, dryRun)
	result.OperationHistory = cleanupResult
	if cleanupErr != nil {
		runErrors = append(runErrors, cleanupErr)
	}
	s.updateMetrics(ctx, now, result, len(runErrors) == 0)
	if dryRun {
		result.EstimatedBytes = result.bytesAndCandidateTotal()
	}
	if len(runErrors) > 0 {
		err = errors.Join(runErrors...)
	}
	return result, err
}

type scopeSelection struct {
	scanned       int64
	skipped       int64
	selected      int
	deleted       int64
	failed        int64
	released      int64
	releasedBytes int64
	consumedBytes int64
	candidates    []RetentionCandidate
}

func (s scopeSelection) batchCount() int {
	if s.selected > 0 {
		return s.selected
	}
	return len(s.candidates)
}

func (s scopeSelection) bytes() int64 {
	return s.consumedBytes
}

func (s *RetentionRunResult) bytesAndCandidateTotal() int64 {
	var total int64
	for _, candidate := range s.Candidates {
		total += candidate.Size
	}
	return total
}

func addReleaseOutcome(result *RetentionRunResult, released releaseOutcome) {
	result.Deleted += released.Deleted
	result.Failed += released.Failed
	result.Bytes += released.Bytes
}

func addSelectionOutcome(result *RetentionRunResult, selection scopeSelection, dryRun bool) {
	result.Scanned += selection.scanned
	result.Skipped += selection.skipped
	result.Failed += selection.failed
	result.Bytes += selection.releasedBytes
	if dryRun {
		result.Candidates = append(result.Candidates, selection.candidates...)
		return
	}
	result.Deleted += selection.deleted
}

func (s *VersionRetentionService) takeFirstScope() string {
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	first := s.nextFirst
	if first == RetentionScopeWorkspace {
		s.nextFirst = RetentionScopePersonal
	} else {
		s.nextFirst = RetentionScopeWorkspace
	}
	return first
}

func (s *VersionRetentionService) selectScopeBatch(
	ctx context.Context,
	scope string,
	batchSize int,
	maxBytes int64,
	dryRun bool,
	now time.Time,
) (scopeSelection, error) {
	if batchSize <= 0 || maxBytes <= 0 {
		return scopeSelection{}, nil
	}
	if scope == RetentionScopeWorkspace {
		workspaceID, workspaceErr := s.nextWorkspaceScope(ctx)
		if errors.Is(workspaceErr, sql.ErrNoRows) {
			return scopeSelection{}, nil
		}
		if workspaceErr != nil {
			return scopeSelection{}, workspaceErr
		}
		return s.processWorkspaceScope(ctx, workspaceID, batchSize, maxBytes, dryRun, now)
	}
	ownerID, ownerErr := s.nextPersonalScope(ctx)
	if errors.Is(ownerErr, sql.ErrNoRows) {
		return scopeSelection{}, nil
	}
	if ownerErr != nil {
		return scopeSelection{}, ownerErr
	}
	return s.processPersonalScope(ctx, ownerID, batchSize, maxBytes, dryRun, now)
}

func (s *VersionRetentionService) nextPersonalScope(ctx context.Context) (uuid.UUID, error) {
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	next, err := s.queries.GetNextPersonalRetentionOwner(ctx, s.personal)
	if err != nil {
		return uuid.Nil, err
	}
	s.personal = next
	return next, nil
}

func (s *VersionRetentionService) nextWorkspaceScope(ctx context.Context) (uuid.UUID, error) {
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	next, err := s.queries.GetNextWorkspaceRetentionScope(ctx, s.workspace)
	if err != nil {
		return uuid.Nil, err
	}
	s.workspace = next
	return next, nil
}

func (s *VersionRetentionService) processPersonalScope(
	ctx context.Context,
	ownerID uuid.UUID,
	batchSize int,
	maxBytes int64,
	dryRun bool,
	now time.Time,
) (scopeSelection, error) {
	txOptions := &sql.TxOptions{}
	if dryRun {
		txOptions = &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	}
	tx, err := s.repo.BeginTx(ctx, txOptions)
	if err != nil {
		return scopeSelection{}, err
	}
	defer func() { _ = tx.Rollback() }()
	txq := s.repo.Queries().WithTx(tx)

	if !dryRun {
		if _, err := txq.LockUserForUpdate(ctx, ownerID); err != nil {
			return scopeSelection{}, err
		}
	}
	user, err := txq.GetUserById(ctx, ownerID)
	if err != nil {
		return scopeSelection{}, err
	}
	policy := policyFromNulls(sql.NullInt64{}, sql.NullInt64{})
	if user.PlanID.Valid {
		var plan sqlc.Plan
		if dryRun {
			plan, err = txq.GetPlanByID(ctx, user.PlanID.UUID)
		} else {
			plan, err = txq.LockPlanForShare(ctx, user.PlanID.UUID)
		}
		if err != nil {
			return scopeSelection{}, err
		}
		policy = policyFromNulls(plan.MaxFileVersions, sql.NullInt64{Int64: plan.VersionRetentionSeconds, Valid: true})
	}

	rows, err := txq.ListPersonalRetentionVersions(ctx, ownerID)
	if err != nil {
		return scopeSelection{}, err
	}
	versions := make([]RetentionVersion, 0, len(rows))
	for _, row := range rows {
		if !row.PersonalFileID.Valid {
			continue
		}
		fileID := row.PersonalFileID.Int32
		versions = append(versions, RetentionVersion{
			VersionID: row.VersionID, PersonalFileID: &fileID,
			VersionNumber: row.VersionNumber, Size: row.Size, CreatedAt: row.CreatedAt,
			IsCurrent: row.IsCurrent, StorageKey: row.StorageKey,
			FileVersionRetentionSeconds: nullableInt64Ptr(row.FileVersionRetentionSeconds),
		})
	}
	selection := s.selectAndCreateJobs(ctx, txq, ownerID, policy, versions, batchSize, maxBytes, dryRun, now, RetentionScopePersonal)
	if selection.err != nil {
		return scopeSelection{}, selection.err
	}
	if dryRun {
		if err := tx.Commit(); err != nil {
			return scopeSelection{}, err
		}
		return selection.result, nil
	}
	if err := tx.Commit(); err != nil {
		return scopeSelection{}, err
	}
	selection.result.selected = len(selection.jobs)
	if len(selection.jobs) > 0 {
		released, releaseErr := s.releaseJobs(ctx, selection.jobs, now)
		addScopeRelease(&selection.result, released)
		if releaseErr != nil {
			return selection.result, releaseErr
		}
	}
	return selection.result, nil
}

func (s *VersionRetentionService) processWorkspaceScope(
	ctx context.Context,
	workspaceID uuid.UUID,
	batchSize int,
	maxBytes int64,
	dryRun bool,
	now time.Time,
) (scopeSelection, error) {
	txOptions := &sql.TxOptions{}
	if dryRun {
		txOptions = &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	}
	tx, err := s.repo.BeginTx(ctx, txOptions)
	if err != nil {
		return scopeSelection{}, err
	}
	defer func() { _ = tx.Rollback() }()
	txq := s.repo.Queries().WithTx(tx)

	policy := RetentionPolicy{}
	if dryRun {
		p, policyErr := txq.GetWorkspaceRetentionPolicy(ctx, workspaceID)
		if policyErr != nil {
			return scopeSelection{}, policyErr
		}
		result := workspaceRetentionResult(workspaceID, p)
		policy = RetentionPolicy{MaxVersions: result.MaxFileVersions, VersionRetentionSeconds: &result.VersionRetentionSeconds}
	} else {
		if _, err := txq.LockWorkspace(ctx, workspaceID); err != nil {
			return scopeSelection{}, err
		}
		p, policyErr := txq.GetWorkspaceRetentionPolicy(ctx, workspaceID)
		if policyErr != nil {
			return scopeSelection{}, policyErr
		}
		workspace, workspaceErr := txq.GetWorkspaceById(ctx, workspaceID)
		if workspaceErr != nil {
			return scopeSelection{}, workspaceErr
		}
		if _, err := txq.LockUserForUpdate(ctx, workspace.OwnerID); err != nil {
			return scopeSelection{}, err
		}
		if p.PlanVersionRetentionSeconds.Valid || p.PlanMaxFileVersions.Valid {
			owner, ownerErr := txq.GetUserById(ctx, workspace.OwnerID)
			if ownerErr != nil {
				return scopeSelection{}, ownerErr
			}
			if owner.PlanID.Valid {
				if _, err := txq.LockPlanForShare(ctx, owner.PlanID.UUID); err != nil {
					return scopeSelection{}, err
				}
				p, policyErr = txq.GetWorkspaceRetentionPolicy(ctx, workspaceID)
				if policyErr != nil {
					return scopeSelection{}, policyErr
				}
			}
		}
		result := workspaceRetentionResult(workspaceID, p)
		policy = RetentionPolicy{MaxVersions: result.MaxFileVersions, VersionRetentionSeconds: &result.VersionRetentionSeconds}
	}

	rows, err := txq.ListWorkspaceRetentionVersions(ctx, workspaceID)
	if err != nil {
		return scopeSelection{}, err
	}
	versions := make([]RetentionVersion, 0, len(rows))
	for _, row := range rows {
		if !row.WorkspaceFileID.Valid {
			continue
		}
		fileID := row.WorkspaceFileID.UUID
		workspace := workspaceID
		versions = append(versions, RetentionVersion{
			VersionID: row.VersionID, WorkspaceFileID: &fileID, WorkspaceID: &workspace,
			VersionNumber: row.VersionNumber, Size: row.Size, CreatedAt: row.CreatedAt,
			IsCurrent: row.IsCurrent, StorageKey: row.StorageKey,
			FileVersionRetentionSeconds: nullableInt64Ptr(row.FileVersionRetentionSeconds),
		})
	}
	selection := s.selectAndCreateJobs(ctx, txq, uuid.Nil, policy, versions, batchSize, maxBytes, dryRun, now, RetentionScopeWorkspace)
	if selection.err != nil {
		return scopeSelection{}, selection.err
	}
	if dryRun {
		if err := tx.Commit(); err != nil {
			return scopeSelection{}, err
		}
		return selection.result, nil
	}
	if err := tx.Commit(); err != nil {
		return scopeSelection{}, err
	}
	selection.result.selected = len(selection.jobs)
	if len(selection.jobs) > 0 {
		released, releaseErr := s.releaseJobs(ctx, selection.jobs, now)
		addScopeRelease(&selection.result, released)
		if releaseErr != nil {
			return selection.result, releaseErr
		}
	}
	return selection.result, nil
}

type selectedJobs struct {
	result scopeSelection
	jobs   []sqlc.FileVersionRetentionRelease
	err    error
}

func (s *VersionRetentionService) selectAndCreateJobs(
	ctx context.Context,
	queries *sqlc.Queries,
	ownerID uuid.UUID,
	policy RetentionPolicy,
	versions []RetentionVersion,
	batchSize int,
	maxBytes int64,
	dryRun bool,
	now time.Time,
	scope string,
) selectedJobs {
	selection := selectedJobs{}
	candidates, skipped := selectRetentionCandidatesByFile(ctx, versions, policy, now, s.protect)
	selection.result.scanned = int64(len(versions))
	selection.result.skipped = int64(skipped)
	if dryRun {
		for _, candidate := range candidates {
			if selection.result.batchCount() >= batchSize || candidate.Size > maxBytes {
				break
			}
			maxBytes -= candidate.Size
			selection.result.candidates = append(selection.result.candidates, candidate)
			selection.result.consumedBytes += candidate.Size
		}
		return selection
	}

	var selectedBytes int64
	for _, candidate := range candidates {
		if len(selection.jobs) >= batchSize || candidate.Size > maxBytes-selectedBytes {
			break
		}
		if err := ctx.Err(); err != nil {
			selection.err = err
			return selection
		}
		claimToken := uuid.New()
		leaseExpiresAt := now.Add(DefaultVersionRetentionReleaseLease)
		insert := sqlc.InsertFileVersionRetentionReleaseParams{
			VersionID: candidate.VersionID, VersionNumber: candidate.VersionNumber,
			Scope: scope, StorageKey: candidate.StorageKey,
			Size: candidate.Size, ClaimToken: claimToken, LeaseExpiresAt: leaseExpiresAt,
		}
		switch scope {
		case RetentionScopePersonal:
			personalFileID := *candidate.PersonalFileID
			bucket, bucketErr := resolveUserBucketName(ctx, queries, s.storage.GetBucketBaseName(), ownerID)
			if bucketErr != nil {
				selection.err = bucketErr
				return selection
			}
			insert.PersonalFileID = sql.NullInt32{Int32: personalFileID, Valid: true}
			insert.Bucket = bucket
		case RetentionScopeWorkspace:
			workspaceID := *candidate.WorkspaceID
			workspaceFileID := *candidate.WorkspaceFileID
			insert.WorkspaceID = uuid.NullUUID{UUID: workspaceID, Valid: true}
			insert.WorkspaceFileID = uuid.NullUUID{UUID: workspaceFileID, Valid: true}
			insert.Bucket = s.storage.GetBucketBaseName()
		}
		if err := queries.InsertFileVersionRetentionRelease(ctx, insert); err != nil {
			selection.err = err
			return selection
		}
		var deleted int64
		var err error
		if scope == RetentionScopePersonal {
			deleted, err = queries.DeletePersonalFileVersion(ctx, sqlc.DeletePersonalFileVersionParams{
				PersonalFileID: sql.NullInt32{Int32: *candidate.PersonalFileID, Valid: true},
				ID:             candidate.VersionID,
			})
		} else {
			deleted, err = queries.DeleteWorkspaceFileVersion(ctx, sqlc.DeleteWorkspaceFileVersionParams{
				WorkspaceFileID: uuid.NullUUID{UUID: *candidate.WorkspaceFileID, Valid: true},
				ID:              candidate.VersionID,
			})
		}
		if err != nil {
			selection.err = err
			return selection
		}
		if deleted != 1 {
			selection.err = fmt.Errorf("retention candidate %s changed before deletion", candidate.VersionID)
			return selection
		}
		release := sqlc.FileVersionRetentionRelease{
			VersionID: candidate.VersionID, VersionNumber: candidate.VersionNumber, Scope: scope,
			PersonalFileID: insert.PersonalFileID, WorkspaceFileID: insert.WorkspaceFileID,
			WorkspaceID: insert.WorkspaceID, Bucket: insert.Bucket,
			StorageKey: candidate.StorageKey, Size: candidate.Size, State: "releasing",
			ClaimToken: claimToken, LeaseExpiresAt: leaseExpiresAt,
			CreatedAt: now, UpdatedAt: now,
		}
		selection.jobs = append(selection.jobs, release)
		selectedBytes += candidate.Size
		selection.result.consumedBytes = selectedBytes
	}
	return selection
}

func selectRetentionCandidatesByFile(
	ctx context.Context,
	versions []RetentionVersion,
	policy RetentionPolicy,
	now time.Time,
	hook RetentionProtectionFunc,
) ([]RetentionCandidate, int) {
	groups := map[string][]RetentionVersion{}
	order := make([]string, 0)
	for _, version := range versions {
		key := retentionFileKey(version)
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], version)
	}
	sort.Strings(order)
	candidates := make([]RetentionCandidate, 0)
	skipped := 0
	for _, key := range order {
		groupPolicy := policy
		if len(groups[key]) > 0 && groups[key][0].FileVersionRetentionSeconds != nil {
			groupPolicy.VersionRetentionSeconds = groups[key][0].FileVersionRetentionSeconds
		}
		groupCandidates, groupSkipped := selectRetentionCandidates(
			groups[key],
			groupPolicy,
			now,
			func(candidate RetentionCandidate) bool {
				if hook == nil {
					return false
				}
				protected, err := hook(ctx, candidate, now)
				if err != nil {
					logger.FromContext(ctx).Errorw("retention protection check failed", "version_id", candidate.VersionID, "error", err)
					return true
				}
				return protected
			},
		)
		candidates = append(candidates, groupCandidates...)
		skipped += groupSkipped
	}
	return candidates, skipped
}

func selectRetentionCandidates(
	versions []RetentionVersion,
	policy RetentionPolicy,
	now time.Time,
	protected func(RetentionCandidate) bool,
) ([]RetentionCandidate, int) {
	hasCurrent := false
	nonCurrent := make([]RetentionVersion, 0, len(versions))
	for _, version := range versions {
		if version.IsCurrent {
			hasCurrent = true
			continue
		}
		nonCurrent = append(nonCurrent, version)
	}
	if !hasCurrent || (policy.MaxVersions == nil && policy.VersionRetentionSeconds == nil) {
		return nil, 0
	}
	sort.Slice(nonCurrent, func(i, j int) bool {
		if nonCurrent[i].VersionNumber != nonCurrent[j].VersionNumber {
			return nonCurrent[i].VersionNumber > nonCurrent[j].VersionNumber
		}
		return nonCurrent[i].VersionID.String() < nonCurrent[j].VersionID.String()
	})

	countEligible := map[uuid.UUID]bool{}
	if policy.MaxVersions != nil && *policy.MaxVersions > 0 {
		keep := int(*policy.MaxVersions) - 1
		if keep < 0 {
			keep = 0
		}
		for i := keep; i < len(nonCurrent); i++ {
			countEligible[nonCurrent[i].VersionID] = true
		}
	}
	var cutoff time.Time
	if policy.VersionRetentionSeconds != nil && *policy.VersionRetentionSeconds > 0 {
		cutoff = now.Add(-time.Duration(*policy.VersionRetentionSeconds) * time.Second)
	}

	candidates := make([]RetentionCandidate, 0)
	skipped := 0
	for _, version := range nonCurrent {
		candidate := retentionCandidate(version)
		if version.CreatedAt.After(now) || (protected != nil && protected(candidate)) {
			skipped++
			continue
		}
		byCount := countEligible[version.VersionID]
		byAge := policy.VersionRetentionSeconds != nil && *policy.VersionRetentionSeconds > 0 && version.CreatedAt.Before(cutoff)
		switch {
		case byCount && byAge:
			candidate.Reason = RetentionPolicyReasonCountAndAge
		case byCount:
			candidate.Reason = RetentionPolicyReasonCount
		case byAge:
			candidate.Reason = RetentionPolicyReasonAge
		default:
			continue
		}
		candidates = append(candidates, candidate)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if policy.VersionRetentionSeconds != nil {
			if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
				return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
			}
		}
		if candidates[i].VersionNumber != candidates[j].VersionNumber {
			return candidates[i].VersionNumber < candidates[j].VersionNumber
		}
		return candidates[i].VersionID.String() < candidates[j].VersionID.String()
	})
	return candidates, skipped
}

func retentionCandidate(version RetentionVersion) RetentionCandidate {
	return RetentionCandidate{
		Scope:           retentionVersionScope(version),
		PersonalFileID:  version.PersonalFileID,
		WorkspaceID:     version.WorkspaceID,
		WorkspaceFileID: version.WorkspaceFileID,
		VersionID:       version.VersionID,
		VersionNumber:   version.VersionNumber,
		Size:            version.Size,
		CreatedAt:       version.CreatedAt,
		StorageKey:      version.StorageKey,
	}
}

func retentionVersionScope(version RetentionVersion) string {
	if version.WorkspaceFileID != nil {
		return RetentionScopeWorkspace
	}
	return RetentionScopePersonal
}

func retentionFileKey(version RetentionVersion) string {
	if version.WorkspaceFileID != nil {
		return "workspace:" + version.WorkspaceFileID.String()
	}
	if version.PersonalFileID != nil {
		return fmt.Sprintf("personal:%010d", *version.PersonalFileID)
	}
	return "unknown:" + version.VersionID.String()
}

func policyFromNulls(maxVersions, retentionSeconds sql.NullInt64) RetentionPolicy {
	policy := RetentionPolicy{}
	if maxVersions.Valid {
		value := maxVersions.Int64
		policy.MaxVersions = &value
	}
	value := defaultVersionRetentionSeconds
	if retentionSeconds.Valid {
		value = retentionSeconds.Int64
	}
	policy.VersionRetentionSeconds = &value
	return policy
}

func candidateFromRelease(job sqlc.FileVersionRetentionRelease) RetentionCandidate {
	candidate := RetentionCandidate{
		Scope: job.Scope, VersionID: job.VersionID, VersionNumber: job.VersionNumber, Size: job.Size,
		Reason: "retry", StorageKey: job.StorageKey, CreatedAt: job.CreatedAt,
	}
	if job.PersonalFileID.Valid {
		value := job.PersonalFileID.Int32
		candidate.PersonalFileID = &value
	}
	if job.WorkspaceFileID.Valid {
		value := job.WorkspaceFileID.UUID
		candidate.WorkspaceFileID = &value
	}
	if job.WorkspaceID.Valid {
		value := job.WorkspaceID.UUID
		candidate.WorkspaceID = &value
	}
	return candidate
}

type releaseOutcome struct {
	Deleted int64
	Failed  int64
	Bytes   int64
}

type releaseTarget struct {
	scope           string
	personalFileID  sql.NullInt32
	workspaceFileID uuid.NullUUID
	workspaceID     uuid.NullUUID
}

func targetFromRelease(job sqlc.FileVersionRetentionRelease) releaseTarget {
	return releaseTarget{
		scope: job.Scope, personalFileID: job.PersonalFileID,
		workspaceFileID: job.WorkspaceFileID, workspaceID: job.WorkspaceID,
	}
}

func (r releaseTarget) key() string {
	if r.personalFileID.Valid {
		return fmt.Sprintf("personal:%d", r.personalFileID.Int32)
	}
	return "workspace:" + r.workspaceID.UUID.String() + ":" + r.workspaceFileID.UUID.String()
}

type jobReleaseResult struct {
	job      sqlc.FileVersionRetentionRelease
	released bool
}

func (s *VersionRetentionService) releaseJobs(
	ctx context.Context,
	jobs []sqlc.FileVersionRetentionRelease,
	now time.Time,
) (releaseOutcome, error) {
	results := make([]jobReleaseResult, 0, len(jobs))
	var releaseErrors []error
	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			outcome, finalizeErr := finalizeReleaseOutcome(s, context.WithoutCancel(ctx), results, now)
			return outcome, errors.Join(err, finalizeErr)
		}
		err := s.storage.DeleteObjectFromBucket(ctx, job.StorageKey, job.Bucket)
		if err != nil {
			if ctx.Err() != nil {
				outcome, finalizeErr := finalizeReleaseOutcome(s, context.WithoutCancel(ctx), results, now)
				return outcome, errors.Join(ctx.Err(), finalizeErr)
			}
			results = append(results, jobReleaseResult{job: job})
			releaseErrors = append(releaseErrors, fmt.Errorf("deleting retained version %s from storage: %w", job.VersionID, err))
			continue
		}
		results = append(results, jobReleaseResult{job: job, released: true})
	}
	outcome, finalizeErr := finalizeReleaseOutcome(s, ctx, results, now)
	if finalizeErr != nil {
		releaseErrors = append(releaseErrors, finalizeErr)
	}
	return outcome, errors.Join(releaseErrors...)
}

func finalizeReleaseOutcome(
	s *VersionRetentionService,
	ctx context.Context,
	results []jobReleaseResult,
	now time.Time,
) (releaseOutcome, error) {
	byTarget := map[string][]jobReleaseResult{}
	order := make([]string, 0)
	for _, result := range results {
		key := targetFromRelease(result.job).key()
		if _, ok := byTarget[key]; !ok {
			order = append(order, key)
		}
		byTarget[key] = append(byTarget[key], result)
	}
	var outcome releaseOutcome
	var finalizeErrors []error
	for _, key := range order {
		tx, err := s.repo.BeginTx(ctx, nil)
		if err != nil {
			finalizeErrors = append(finalizeErrors, err)
			continue
		}
		txq := s.repo.Queries().WithTx(tx)
		targetResults := byTarget[key]
		var releasedCount, failedCount, releasedBytes int64
		finalizeFailed := false
		for _, result := range targetResults {
			job := result.job
			if result.released {
				rows, completeErr := txq.CompleteFileVersionRetentionRelease(ctx, sqlc.CompleteFileVersionRetentionReleaseParams{
					VersionID: job.VersionID, ClaimToken: job.ClaimToken,
				})
				if completeErr != nil {
					_ = tx.Rollback()
					finalizeErrors = append(finalizeErrors, completeErr)
					finalizeFailed = true
					break
				}
				if rows == 1 {
					releasedCount++
					releasedBytes += job.Size
				}
				continue
			}
			rows, retryErr := txq.RetryFileVersionRetentionRelease(ctx, sqlc.RetryFileVersionRetentionReleaseParams{
				VersionID: job.VersionID, ClaimToken: job.ClaimToken,
				RetryAfter:    sql.NullTime{Time: now.Add(s.options.RetryDelay), Valid: true},
				LastErrorCode: retentionReleaseErrorCode,
			})
			if retryErr != nil {
				_ = tx.Rollback()
				finalizeErrors = append(finalizeErrors, retryErr)
				finalizeFailed = true
				break
			}
			if rows == 1 {
				failedCount++
			}
		}
		if finalizeFailed {
			continue
		}
		operationOutcome := VersionOutcomeSucceeded
		reason := "storage_released"
		if failedCount > 0 {
			operationOutcome = VersionOutcomeFailed
			reason = retentionReleaseErrorCode
		}
		if _, savepointErr := tx.ExecContext(ctx, "SAVEPOINT retention_operation"); savepointErr != nil {
			_ = tx.Rollback()
			finalizeErrors = append(finalizeErrors, savepointErr)
			continue
		}
		recordErr := s.recordRetentionOperation(ctx, txq, targetResults[0].job, operationOutcome, reason, map[string]any{
			"released": releasedCount, "retry_pending": failedCount, "bytes": releasedBytes,
		})
		if recordErr != nil {
			if !isMissingOperationTarget(recordErr) {
				_ = tx.Rollback()
				finalizeErrors = append(finalizeErrors, recordErr)
				continue
			}
			// The logical file was deleted while the object release was pending;
			// its history has already been cascaded, so finish the storage job.
			if _, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT retention_operation"); rollbackErr != nil {
				_ = tx.Rollback()
				finalizeErrors = append(finalizeErrors, rollbackErr)
				continue
			}
			s.log.Infow("retention target was deleted before audit append", "version_id", targetResults[0].job.VersionID)
		}
		if _, releaseErr := tx.ExecContext(ctx, "RELEASE SAVEPOINT retention_operation"); releaseErr != nil {
			_ = tx.Rollback()
			finalizeErrors = append(finalizeErrors, releaseErr)
			continue
		}
		if err := tx.Commit(); err != nil {
			finalizeErrors = append(finalizeErrors, err)
			continue
		}
		outcome.Deleted += releasedCount
		outcome.Failed += failedCount
		outcome.Bytes += releasedBytes
	}
	return outcome, errors.Join(finalizeErrors...)
}

func isMissingOperationTarget(err error) bool {
	var postgresError *pq.Error
	return errors.As(err, &postgresError) && postgresError.Code == "23503"
}

func (s *VersionRetentionService) recordRetentionOperation(
	ctx context.Context,
	queries *sqlc.Queries,
	job sqlc.FileVersionRetentionRelease,
	outcome string,
	reason string,
	detail map[string]any,
) error {
	recorder := NewVersionOperationRecorder(s.queries)
	worker := operation.Actor{Kind: operation.ActorWorker, ID: "version-retention"}
	input := VersionOperationInput{
		Actor:            &worker,
		DefaultActorKind: "worker",
		DefaultActorID:   "version-retention",
		Action:           VersionActionRetention,
		Outcome:          outcome,
		Reason:           reason,
		Source:           "scheduled_retention",
		Detail:           detail,
		ResultVersion:    nil,
	}
	if job.Scope == RetentionScopePersonal && job.PersonalFileID.Valid {
		fileID := job.PersonalFileID.Int32
		input.Target.PersonalFileID = &fileID
		input.SourceVersion = VersionOperationVersion(job.VersionID, job.VersionNumber)
	} else if job.WorkspaceFileID.Valid && job.WorkspaceID.Valid {
		fileID := job.WorkspaceFileID.UUID
		workspaceID := job.WorkspaceID.UUID
		input.Target.WorkspaceFileID = &fileID
		input.Target.WorkspaceID = &workspaceID
		input.SourceVersion = VersionOperationVersion(job.VersionID, job.VersionNumber)
	}
	return recorder.Record(ctx, queries, input)
}

func addScopeRelease(selection *scopeSelection, released releaseOutcome) {
	selection.released += released.Deleted
	selection.deleted += released.Deleted
	selection.failed += released.Failed
	selection.releasedBytes += released.Bytes
}

func (s *VersionRetentionService) updateMetrics(ctx context.Context, now time.Time, result RetentionRunResult, succeeded bool) {
	if s.options.Observer == nil {
		return
	}
	outcome := "succeeded"
	if !succeeded {
		outcome = "failed"
	}
	s.options.Observer.RecordRetentionRun(
		result.Mode, outcome, int(result.Deleted), int(result.Failed), result.Bytes,
	)
	if personal, err := s.queries.PersonalRetentionBacklog(ctx, now); err == nil {
		s.options.Observer.SetRetentionBacklog(RetentionScopePersonal, personal.Versions, personal.Bytes)
	}
	if workspace, err := s.queries.WorkspaceRetentionBacklog(ctx, now); err == nil {
		s.options.Observer.SetRetentionBacklog(RetentionScopeWorkspace, workspace.Versions, workspace.Bytes)
	}
	if releases, err := s.queries.RetentionReleaseBacklog(ctx); err == nil {
		s.options.Observer.SetRetentionReleaseBacklog(releases.Versions, releases.Bytes)
	}
}

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/cdn"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
	"github.com/tscrond/fluxsend-backend/pkg"
	"golang.org/x/crypto/bcrypt"
)

type WorkspaceShareCreateInput struct {
	WorkspaceID     uuid.UUID
	FileID          uuid.UUID
	ActorID         uuid.UUID
	ActorEmail      string
	RecipientEmail  string
	Duration        string
	Password        string
	PinnedVersionID *uuid.UUID
}

type WorkspaceShareResult struct {
	ID                  uuid.UUID  `json:"id"`
	WorkspaceID         uuid.UUID  `json:"workspace_id"`
	FileID              uuid.UUID  `json:"file_id"`
	FileName            string     `json:"file_name"`
	Path                string     `json:"path"`
	CreatedBy           string     `json:"created_by"`
	CreatedByEmail      string     `json:"created_by_email"`
	RecipientEmail      string     `json:"recipient_email,omitempty"`
	SharingToken        string     `json:"sharing_token"`
	SharingLink         string     `json:"sharing_link"`
	EmbedLink           string     `json:"embed_link"`
	Target              string     `json:"target"`
	PinnedVersionID     string     `json:"pinned_version_id,omitempty"`
	PinnedVersionNumber *int32     `json:"pinned_version_number,omitempty" extensions:"x-nullable"`
	ExpiresAt           time.Time  `json:"expires_at"`
	PasswordProtected   bool       `json:"password_protected"`
	Received            bool       `json:"received"`
	RevokedAt           *time.Time `json:"revoked_at,omitempty" extensions:"x-nullable"`
	CreatedAt           time.Time  `json:"created_at"`
}

type WorkspaceShareInfo struct {
	FileName            string    `json:"file_name"`
	FileType            string    `json:"file_type"`
	ExpiresAt           time.Time `json:"expires_at"`
	PasswordProtected   bool      `json:"password_protected"`
	Target              string    `json:"target"`
	PinnedVersionNumber *int32    `json:"pinned_version_number,omitempty" extensions:"x-nullable"`
}

type WorkspaceShareService interface {
	CreateWorkspaceShare(ctx context.Context, input WorkspaceShareCreateInput) (*WorkspaceShareResult, error)
	ListWorkspaceShares(ctx context.Context, workspaceID, actorID uuid.UUID) ([]WorkspaceShareResult, error)
	RevokeWorkspaceShare(ctx context.Context, workspaceID, shareID, actorID uuid.UUID) (*WorkspaceShareResult, error)
	GetPublicWorkspaceShareInfo(ctx context.Context, token string) (*WorkspaceShareInfo, error)
	GetTargetedWorkspaceShareInfo(ctx context.Context, recipientID uuid.UUID, token string) (*WorkspaceShareInfo, error)
	ResolvePublicWorkspaceShare(ctx context.Context, token, mode, password string) (*DownloadResult, error)
	ResolveTargetedWorkspaceShare(ctx context.Context, recipientID uuid.UUID, token, mode, password string) (*DownloadResult, error)
}

type workspaceShareService struct {
	log              *zap.SugaredLogger
	queries          sqlc.Querier
	repository       repo.Repository
	storage          storagetypes.ObjectStorage
	cloudFrontSigner *cdn.CloudFrontURLSigner
	operations       *VersionOperationRecorder
	backendEndpoint  string
	frontendEndpoint string
}

func NewWorkspaceShareService(
	log *zap.SugaredLogger,
	queries sqlc.Querier,
	repository repo.Repository,
	storage storagetypes.ObjectStorage,
	cloudFrontSigner *cdn.CloudFrontURLSigner,
	backendEndpoint, frontendEndpoint string,
	operations *VersionOperationRecorder,
) WorkspaceShareService {
	return &workspaceShareService{
		log:              log,
		queries:          queries,
		repository:       repository,
		storage:          storage,
		cloudFrontSigner: cloudFrontSigner,
		operations:       operations,
		backendEndpoint:  backendEndpoint,
		frontendEndpoint: frontendEndpoint,
	}
}

func (s *workspaceShareService) shareBaseURL() string {
	if s.frontendEndpoint != "" {
		return strings.TrimRight(s.frontendEndpoint, "/")
	}
	return strings.TrimRight(s.backendEndpoint, "/")
}

func (s *workspaceShareService) shareLink(token string) string {
	return fmt.Sprintf("%s/workspace-share/%s", s.shareBaseURL(), token)
}

func (s *workspaceShareService) embedLink(token string) string {
	return fmt.Sprintf("%s/embed/%s", s.shareBaseURL(), token)
}

func workspaceShareTarget(pinned bool) string {
	if pinned {
		return "pinned"
	}
	return "current"
}

func (s *workspaceShareService) CreateWorkspaceShare(ctx context.Context, input WorkspaceShareCreateInput) (*WorkspaceShareResult, error) {
	duration, err := pkg.CustomParseDuration(input.Duration)
	if err != nil || duration <= 0 {
		return nil, fmt.Errorf("invalid duration %q", input.Duration)
	}
	expiresAt := time.Now().Add(duration)

	canShare, err := s.queries.GetWorkspaceSharePermission(ctx, sqlc.GetWorkspaceSharePermissionParams{
		WorkspaceID: input.WorkspaceID,
		UserID:      input.ActorID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if !canShare {
		return nil, ErrWsForbidden
	}

	var hashedPassword string
	if input.Password != "" {
		if len([]byte(input.Password)) > maxPasswordBytes {
			return nil, ErrPasswordTooLong
		}
		hashed, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
		if err != nil {
			return nil, fmt.Errorf("hashing password: %w", err)
		}
		hashedPassword = string(hashed)
	}

	recipientEmail := strings.ToLower(strings.TrimSpace(input.RecipientEmail))
	if s.repository == nil {
		return nil, fmt.Errorf("workspace sharing requires repository transaction support")
	}

	tx, err := s.repository.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("beginning workspace share transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txq := s.repository.Queries().WithTx(tx)

	ownerID, err := txq.LockWorkspaceForShareMutation(ctx, input.WorkspaceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if _, err := txq.LockWorkspaceOwner(ctx, ownerID); err != nil {
		return nil, err
	}
	canShare, err = txq.GetWorkspaceSharePermission(ctx, sqlc.GetWorkspaceSharePermissionParams{
		WorkspaceID: input.WorkspaceID,
		UserID:      input.ActorID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if !canShare {
		return nil, ErrWsForbidden
	}
	quotaExceeded, err := txq.CheckWorkspaceShareQuotaIncoming(ctx, sqlc.CheckWorkspaceShareQuotaIncomingParams{
		OwnerID:   ownerID,
		Requested: 1,
	})
	if err != nil {
		return nil, fmt.Errorf("checking workspace share quota: %w", err)
	}
	if quotaExceeded {
		return nil, ErrShareQuotaExceeded
	}

	var recipient sqlc.User
	if recipientEmail != "" {
		recipient, err = txq.GetUserByEmail(ctx, recipientEmail)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrWorkspaceShareRecipientMissing
			}
			return nil, fmt.Errorf("finding workspace share recipient: %w", err)
		}
	}

	file, err := txq.GetWorkspaceShareFile(ctx, sqlc.GetWorkspaceShareFileParams{
		ID:          input.FileID,
		WorkspaceID: input.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsFileNotFound
		}
		return nil, err
	}

	var pinnedVersion *sqlc.FileVersion
	if input.PinnedVersionID != nil {
		version, err := txq.GetWorkspaceShareVersion(ctx, sqlc.GetWorkspaceShareVersionParams{
			ID:              *input.PinnedVersionID,
			WorkspaceFileID: uuid.NullUUID{UUID: input.FileID, Valid: true},
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrFileVersionNotFound
			}
			return nil, err
		}
		pinnedVersion = &version
	}

	token, err := pkg.RandToken(32)
	if err != nil {
		return nil, fmt.Errorf("generating workspace share token: %w", err)
	}
	recipientID := uuid.NullUUID{}
	if recipientEmail != "" {
		recipientID = uuid.NullUUID{UUID: recipient.ID, Valid: true}
	}
	pinnedID := uuid.NullUUID{}
	if pinnedVersion != nil {
		pinnedID = uuid.NullUUID{UUID: pinnedVersion.ID, Valid: true}
	}
	passwordHash := sql.NullString{}
	if hashedPassword != "" {
		passwordHash = sql.NullString{String: hashedPassword, Valid: true}
	}
	share, err := txq.InsertWorkspaceShare(ctx, sqlc.InsertWorkspaceShareParams{
		WorkspaceID:     input.WorkspaceID,
		WorkspaceFileID: input.FileID,
		CreatedBy:       uuid.NullUUID{UUID: input.ActorID, Valid: true},
		RecipientUserID: recipientID,
		SharingToken:    token,
		ExpiresAt:       expiresAt,
		PasswordHash:    passwordHash,
		IsVersionPinned: pinnedVersion != nil,
		PinnedVersionID: pinnedID,
	})
	if err != nil {
		return nil, fmt.Errorf("inserting workspace share: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("committing workspace share: %w", err)
	}
	committed = true

	result := &WorkspaceShareResult{
		ID:                share.ID,
		WorkspaceID:       share.WorkspaceID,
		FileID:            share.WorkspaceFileID,
		FileName:          file.FileName,
		Path:              file.Path,
		CreatedBy:         input.ActorID.String(),
		CreatedByEmail:    input.ActorEmail,
		RecipientEmail:    recipientEmail,
		SharingToken:      share.SharingToken,
		SharingLink:       s.shareLink(share.SharingToken),
		EmbedLink:         s.embedLink(share.SharingToken),
		Target:            workspaceShareTarget(share.IsVersionPinned),
		ExpiresAt:         share.ExpiresAt,
		PasswordProtected: hashedPassword != "",
		CreatedAt:         share.CreatedAt,
	}
	if pinnedVersion != nil {
		number := pinnedVersion.VersionNumber
		result.PinnedVersionID = pinnedVersion.ID.String()
		result.PinnedVersionNumber = &number
	}
	s.recordShareOperation(ctx, input.ActorID, input.WorkspaceID, input.FileID, VersionActionShareCreate, pinnedVersion, map[string]any{
		"share_id": share.ID,
		"target":   result.Target,
		"targeted": recipientEmail != "",
	})
	return result, nil
}

func (s *workspaceShareService) ListWorkspaceShares(ctx context.Context, workspaceID, actorID uuid.UUID) ([]WorkspaceShareResult, error) {
	canShare, err := s.queries.GetWorkspaceSharePermission(ctx, sqlc.GetWorkspaceSharePermissionParams{
		WorkspaceID: workspaceID,
		UserID:      actorID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if !canShare {
		return nil, ErrWsForbidden
	}
	rows, err := s.queries.ListWorkspaceShares(ctx, sqlc.ListWorkspaceSharesParams{
		WorkspaceID: workspaceID,
		ActorID:     actorID,
	})
	if err != nil {
		return nil, err
	}
	results := make([]WorkspaceShareResult, 0, len(rows))
	for _, row := range rows {
		result := WorkspaceShareResult{
			ID:                row.ID,
			WorkspaceID:       row.WorkspaceID,
			FileID:            row.WorkspaceFileID,
			FileName:          row.FileName,
			Path:              row.Path,
			CreatedByEmail:    row.CreatorEmail,
			RecipientEmail:    row.RecipientEmail,
			SharingToken:      row.SharingToken,
			SharingLink:       s.shareLink(row.SharingToken),
			EmbedLink:         s.embedLink(row.SharingToken),
			Target:            workspaceShareTarget(row.IsVersionPinned),
			ExpiresAt:         row.ExpiresAt,
			PasswordProtected: row.PasswordProtected,
			Received:          row.ReceivedSeenAt.Valid,
			CreatedAt:         row.CreatedAt,
		}
		if row.CreatedBy.Valid {
			result.CreatedBy = row.CreatedBy.UUID.String()
		}
		if row.PinnedVersionID.Valid {
			result.PinnedVersionID = row.PinnedVersionID.UUID.String()
		}
		if row.PinnedVersionNumber.Valid {
			number := row.PinnedVersionNumber.Int32
			result.PinnedVersionNumber = &number
		}
		results = append(results, result)
	}
	return results, nil
}

func (s *workspaceShareService) RevokeWorkspaceShare(ctx context.Context, workspaceID, shareID, actorID uuid.UUID) (*WorkspaceShareResult, error) {
	share, err := s.queries.RevokeWorkspaceShare(ctx, sqlc.RevokeWorkspaceShareParams{
		ActorID:     uuid.NullUUID{UUID: actorID, Valid: true},
		ShareID:     shareID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWorkspaceShareNotFound
		}
		return nil, err
	}
	revokedAt := share.RevokedAt.Time
	s.recordShareOperation(ctx, actorID, workspaceID, share.WorkspaceFileID, VersionActionShareRevoke, nil, map[string]any{
		"share_id": share.ID,
		"target":   workspaceShareTarget(share.IsVersionPinned),
	})
	return &WorkspaceShareResult{
		ID:           share.ID,
		WorkspaceID:  share.WorkspaceID,
		FileID:       share.WorkspaceFileID,
		SharingToken: share.SharingToken,
		SharingLink:  s.shareLink(share.SharingToken),
		EmbedLink:    s.embedLink(share.SharingToken),
		Target:       workspaceShareTarget(share.IsVersionPinned),
		ExpiresAt:    share.ExpiresAt,
		RevokedAt:    &revokedAt,
		CreatedAt:    share.CreatedAt,
	}, nil
}

func (s *workspaceShareService) recordShareOperation(ctx context.Context, actorID, workspaceID, fileID uuid.UUID, action string, version *sqlc.FileVersion, detail map[string]any) {
	input := VersionOperationInput{
		DefaultActorKind: "session",
		DefaultActorID:   actorID.String(),
		Action:           action,
		Target: VersionOperationTarget{
			WorkspaceID:     &workspaceID,
			WorkspaceFileID: &fileID,
		},
		Outcome: VersionOutcomeSucceeded,
		Source:  "workspace_share",
		Detail:  detail,
	}
	if version != nil {
		input.ResultVersion = VersionOperationVersion(version.ID, version.VersionNumber)
	}
	if err := s.operations.Record(ctx, s.queries, input); err != nil {
		logger.FromContext(ctx).Warnw("failed to record workspace share operation", "action", action, "error", err)
	}
}

func (s *workspaceShareService) workspaceShareInfo(fileName, fileType string, expiresAt time.Time, passwordProtected, pinned bool, versionNumber int32) *WorkspaceShareInfo {
	info := &WorkspaceShareInfo{
		FileName:          fileName,
		FileType:          fileType,
		ExpiresAt:         expiresAt,
		PasswordProtected: passwordProtected,
		Target:            workspaceShareTarget(pinned),
	}
	if pinned {
		number := versionNumber
		info.PinnedVersionNumber = &number
	}
	return info
}

func (s *workspaceShareService) GetPublicWorkspaceShareInfo(ctx context.Context, token string) (*WorkspaceShareInfo, error) {
	share, err := s.queries.GetWorkspaceShareExpirationAndRecipient(ctx, token)
	if err != nil {
		return nil, err
	}
	if share.RecipientUserID.Valid {
		return nil, ErrWorkspaceShareNotFound
	}
	if share.ExpiresAt.Before(time.Now()) {
		return nil, ErrTokenExpired
	}
	target, err := s.queries.GetPublicWorkspaceShareTarget(ctx, token)
	if err != nil {
		return nil, err
	}
	if target.FailedAttempts >= maxShareFailedAttempts {
		return nil, ErrShareBlocked
	}
	return s.workspaceShareInfo(target.FileName, target.FileType, target.ExpiresAt, target.PasswordHash.String != "", target.IsVersionPinned, target.VersionNumber), nil
}

func (s *workspaceShareService) GetTargetedWorkspaceShareInfo(ctx context.Context, recipientID uuid.UUID, token string) (*WorkspaceShareInfo, error) {
	share, err := s.queries.GetWorkspaceShareExpirationAndRecipient(ctx, token)
	if err != nil {
		return nil, err
	}
	if !share.RecipientUserID.Valid || share.RecipientUserID.UUID != recipientID {
		return nil, ErrWorkspaceShareNotFound
	}
	if share.ExpiresAt.Before(time.Now()) {
		return nil, ErrTokenExpired
	}
	target, err := s.queries.GetTargetedWorkspaceShareTarget(ctx, sqlc.GetTargetedWorkspaceShareTargetParams{
		SharingToken:    token,
		RecipientUserID: uuid.NullUUID{UUID: recipientID, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	if target.FailedAttempts >= maxShareFailedAttempts {
		return nil, ErrShareBlocked
	}
	return s.workspaceShareInfo(target.FileName, target.FileType, target.ExpiresAt, target.PasswordHash.String != "", target.IsVersionPinned, target.VersionNumber), nil
}

func (s *workspaceShareService) resolveWorkspaceShare(ctx context.Context, recipientID *uuid.UUID, token, mode, password string) (*DownloadResult, error) {
	expiration, err := s.queries.GetWorkspaceShareExpirationAndRecipient(ctx, token)
	if err != nil {
		return nil, err
	}
	if recipientID == nil && expiration.RecipientUserID.Valid {
		return nil, ErrWorkspaceShareNotFound
	}
	if recipientID != nil && (!expiration.RecipientUserID.Valid || expiration.RecipientUserID.UUID != *recipientID) {
		return nil, ErrWorkspaceShareNotFound
	}
	if expiration.ExpiresAt.Before(time.Now()) {
		return nil, ErrTokenExpired
	}

	var (
		fileName       string
		storageKey     string
		passwordHash   string
		failedAttempts int32
	)
	if recipientID == nil {
		target, err := s.queries.GetPublicWorkspaceShareTarget(ctx, token)
		if err != nil {
			return nil, err
		}
		fileName, storageKey = target.FileName, target.StorageKey
		passwordHash, failedAttempts = target.PasswordHash.String, target.FailedAttempts
	} else {
		target, err := s.queries.GetTargetedWorkspaceShareTarget(ctx, sqlc.GetTargetedWorkspaceShareTargetParams{
			SharingToken:    token,
			RecipientUserID: uuid.NullUUID{UUID: *recipientID, Valid: true},
		})
		if err != nil {
			return nil, err
		}
		fileName, storageKey = target.FileName, target.StorageKey
		passwordHash, failedAttempts = target.PasswordHash.String, target.FailedAttempts
	}
	if failedAttempts >= maxShareFailedAttempts {
		return nil, ErrShareBlocked
	}
	if err := verifySharePassword(password, passwordHash); err != nil {
		if errors.Is(err, ErrWrongPassword) {
			count, incrementErr := s.queries.IncrementWorkspaceShareFailedAttempts(ctx, token)
			if incrementErr != nil {
				logger.FromContext(ctx).Warnw("incrementing workspace share failed attempts", "error", incrementErr)
			} else if count >= maxShareFailedAttempts {
				return nil, ErrShareBlocked
			}
		}
		return nil, err
	}

	url, err := buildShareDownloadURL(
		ctx,
		s.storage,
		s.cloudFrontSigner,
		s.storage.GetBucketBaseName(),
		storageKey,
		fileName,
		mode,
		time.Now().Add(time.Minute),
	)
	if err != nil {
		return nil, fmt.Errorf("generating workspace share download URL: %w", err)
	}
	if recipientID != nil {
		if err := s.queries.MarkWorkspaceShareReceived(ctx, sqlc.MarkWorkspaceShareReceivedParams{
			SharingToken:    token,
			RecipientUserID: uuid.NullUUID{UUID: *recipientID, Valid: true},
		}); err != nil {
			logger.FromContext(ctx).Warnw("marking workspace share received", "error", err)
		}
	}
	return &DownloadResult{
		URL:      url,
		FileName: fileName,
		UseProxy: mode == "download" && s.cloudFrontSigner != nil,
	}, nil
}

func (s *workspaceShareService) ResolvePublicWorkspaceShare(ctx context.Context, token, mode, password string) (*DownloadResult, error) {
	return s.resolveWorkspaceShare(ctx, nil, token, mode, password)
}

func (s *workspaceShareService) ResolveTargetedWorkspaceShare(ctx context.Context, recipientID uuid.UUID, token, mode, password string) (*DownloadResult, error) {
	return s.resolveWorkspaceShare(ctx, &recipientID, token, mode, password)
}

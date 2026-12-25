package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/google/uuid"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

type WorkspaceResult struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	OwnerID     uuid.UUID `json:"owner_id"`
	CreatedAt   string    `json:"created_at"`
	Role        string    `json:"role"`
}

type WorkspaceMemberResult struct {
	UserID                  uuid.UUID `json:"user_id"`
	Role                    string    `json:"role"`
	JoinedAt                string    `json:"joined_at"`
	Email                   string    `json:"email"`
	CanShare                bool      `json:"can_share"`
	SharePermissionOverride *bool     `json:"share_permission_override" extensions:"x-nullable"`
}

type WorkspaceInviteResult struct {
	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	Email       string    `json:"email"`
	Role        string    `json:"role"`
	ExpiresAt   string    `json:"expires_at"`
}

var ErrLastWorkspaceOwner = errors.New("workspace must have at least one owner")

type UserInviteResult struct {
	ID            uuid.UUID `json:"id"`
	WorkspaceID   uuid.UUID `json:"workspace_id"`
	WorkspaceName string    `json:"workspace_name"`
	WorkspaceSlug string    `json:"workspace_slug"`
	Email         string    `json:"email"`
	Token         string    `json:"token"`
	Role          string    `json:"role"`
	ExpiresAt     string    `json:"expires_at"`
}

type WorkspaceService interface {
	GetUserWorkspaces(ctx context.Context, userID uuid.UUID) ([]WorkspaceResult, error)
	CreateWorkspace(ctx context.Context, userID uuid.UUID, name, slug string) error
	DeleteWorkspace(ctx context.Context, workspaceID uuid.UUID) error
	RenameWorkspace(ctx context.Context, workspaceID uuid.UUID, newName, newSlug string) (*WorkspaceResult, error)
	GetWorkspaceMembers(ctx context.Context, workspaceID uuid.UUID) ([]WorkspaceMemberResult, error)
	GetWorkspaceInvites(ctx context.Context, workspaceID uuid.UUID) ([]WorkspaceInviteResult, error)
	CreateWorkspaceInvite(ctx context.Context, workspaceID uuid.UUID, email, token, role string) (*WorkspaceInviteResult, error)
	DeleteWorkspaceInvite(ctx context.Context, inviteID uuid.UUID) error
	GetUserInvites(ctx context.Context, email string) ([]UserInviteResult, error)
	AcceptWorkspaceInvite(ctx context.Context, token string, userID uuid.UUID, userEmail string) error
	RejectWorkspaceInvite(ctx context.Context, token string, userEmail string) error
	GetUserWorkspaceRole(ctx context.Context, userId uuid.UUID, workspaceId uuid.UUID) (string, error)
	RemoveWorkspaceMember(ctx context.Context, workspaceID uuid.UUID, userID uuid.UUID) error
	UpdateMemberRole(ctx context.Context, workspaceID uuid.UUID, targetUserID uuid.UUID, newRole string) error
	GetWorkspaceSharePermission(ctx context.Context, workspaceID uuid.UUID, userID uuid.UUID) (bool, error)
	UpdateMemberSharePermission(ctx context.Context, callerID, workspaceID, targetUserID uuid.UUID, override *bool) error
}

type workspaceService struct {
	log     *zap.SugaredLogger
	queries sqlc.Querier
	repo    repo.Repository
	storage storagetypes.ObjectStorage
}

func NewWorkspaceService(log *zap.SugaredLogger, queries sqlc.Querier, r repo.Repository, storage storagetypes.ObjectStorage) WorkspaceService {
	return &workspaceService{
		log:     log,
		queries: queries,
		repo:    r,
		storage: storage,
	}
}

func (w *workspaceService) GetUserWorkspaces(ctx context.Context, userID uuid.UUID) ([]WorkspaceResult, error) {
	workspaces, err := w.queries.GetUserWorkspaces(ctx, userID)
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting user workspaces", "error", err)
		return nil, err
	}

	result := make([]WorkspaceResult, 0, len(workspaces))
	for _, ws := range workspaces {
		result = append(result, WorkspaceResult{
			WorkspaceID: ws.ID,
			Name:        ws.Name,
			Slug:        ws.Slug,
			OwnerID:     ws.OwnerID,
			CreatedAt:   ws.CreatedAt.Format(time.RFC3339),
			Role:        ws.Role,
		})
	}
	return result, nil
}

func (w *workspaceService) GetUserWorkspaceRole(ctx context.Context, userId uuid.UUID, workspaceId uuid.UUID) (string, error) {
	role, err := w.queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceId,
		UserID:      userId,
	})
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting user workspace role", "error", err)
		return "", err
	}
	return role, nil
}

func (w *workspaceService) CreateWorkspace(ctx context.Context, userID uuid.UUID, name, slug string) error {
	tx, err := w.repo.BeginTx(ctx, nil)
	if err != nil {
		logger.FromContext(ctx).Errorw("error beginning transaction for CreateWorkspace", "error", err)
		return err
	}
	txq := w.repo.Queries().WithTx(tx)

	if _, err := txq.LockUserForUpdate(ctx, userID); err != nil {
		_ = tx.Rollback()
		return err
	}
	quotaExceeded, err := txq.CheckWorkspacesPerUserQuota(ctx, userID)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if quotaExceeded {
		_ = tx.Rollback()
		return ErrWorkspaceCountQuotaExceeded
	}

	workspace, err := txq.CreateWorkspace(ctx, sqlc.CreateWorkspaceParams{
		Slug:    slug,
		Name:    name,
		OwnerID: userID,
	})
	if err != nil {
		_ = tx.Rollback()
		logger.FromContext(ctx).Errorw("error creating workspace", "error", err)
		return err
	}

	_, err = txq.CreateWorkspaceMember(ctx, sqlc.CreateWorkspaceMemberParams{
		WorkspaceID: workspace.ID,
		UserID:      userID,
		Role:        "owner",
	})
	if err != nil {
		_ = tx.Rollback()
		logger.FromContext(ctx).Errorw("error adding owner to workspace members", "error", err)
		return err
	}

	return tx.Commit()
}

func (w *workspaceService) DeleteWorkspace(ctx context.Context, workspaceID uuid.UUID) error {
	if err := w.storage.DeletePrefix(ctx, workspaceID.String()+"/"); err != nil {
		logger.FromContext(ctx).Errorw("error deleting workspace storage", "workspace_id", workspaceID, "error", err)
		return err
	}
	workspaceDeleted, err := w.queries.DeleteWorkspace(ctx, workspaceID)
	if err != nil {
		logger.FromContext(ctx).Errorw("error deleting workspace", "workspace_id", workspaceID, "error", err)
		return err
	}
	logger.FromContext(ctx).Infow("workspace deleted", "workspace_id", workspaceID, "slug", workspaceDeleted.Slug)
	return nil
}

func (w *workspaceService) RenameWorkspace(ctx context.Context, workspaceID uuid.UUID, newName, newSlug string) (*WorkspaceResult, error) {
	if newName == "" {
		return nil, errors.New("name_required")
	}

	var renameErr error
	var updated sqlc.Workspace

	if utf8.RuneCountInString(newName) > 64 {
		return nil, errors.New("name_too_long")
	}

	if newSlug != "" && utf8.RuneCountInString(newSlug) > 64 {
		return nil, errors.New("slug_too_long")
	}

	if newSlug != "" {
		updated, renameErr = w.queries.RenameWorkspaceWithSlug(ctx, sqlc.RenameWorkspaceWithSlugParams{
			ID:   workspaceID,
			Name: newName,
			Slug: newSlug,
		})
	} else {
		updated, renameErr = w.queries.RenameWorkspace(ctx, sqlc.RenameWorkspaceParams{
			ID:   workspaceID,
			Name: newName,
		})
	}

	if renameErr != nil {
		logger.FromContext(ctx).Errorw("error renaming workspace", "workspace_id", workspaceID, "error", renameErr)
		return nil, renameErr
	}
	return &WorkspaceResult{
		WorkspaceID: updated.ID,
		Name:        updated.Name,
		Slug:        updated.Slug,
		OwnerID:     updated.OwnerID,
		CreatedAt:   updated.CreatedAt.Format(time.RFC3339),
	}, nil
}

func (w *workspaceService) GetWorkspaceMembers(ctx context.Context, workspaceID uuid.UUID) ([]WorkspaceMemberResult, error) {
	members, err := w.queries.GetWorkspaceMembers(ctx, workspaceID)
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting workspace members", "workspace_id", workspaceID, "error", err)
		return nil, err
	}

	membersResult := make([]WorkspaceMemberResult, 0, len(members))
	for _, member := range members {
		canShare := member.Role == "owner"
		if member.Role != "owner" {
			canShare = member.Role == "admin" || member.Role == "editor"
			if member.SharePermissionOverride.Valid {
				canShare = member.SharePermissionOverride.Bool
			}
		}
		var override *bool
		if member.Role != "owner" && member.SharePermissionOverride.Valid {
			value := member.SharePermissionOverride.Bool
			override = &value
		}
		membersResult = append(membersResult, WorkspaceMemberResult{
			UserID:                  member.ID,
			Email:                   member.UserEmail,
			Role:                    member.Role,
			JoinedAt:                member.JoinedAt.Format(time.RFC3339),
			CanShare:                canShare,
			SharePermissionOverride: override,
		})
	}
	return membersResult, nil
}

func (w *workspaceService) GetWorkspaceSharePermission(ctx context.Context, workspaceID uuid.UUID, userID uuid.UUID) (bool, error) {
	return w.queries.GetWorkspaceSharePermission(ctx, sqlc.GetWorkspaceSharePermissionParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	})
}

func (w *workspaceService) UpdateMemberSharePermission(ctx context.Context, callerID, workspaceID, targetUserID uuid.UUID, override *bool) error {
	callerRole, err := w.queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      callerID,
	})
	if err != nil || (callerRole != "owner" && callerRole != "admin") {
		return ErrWsForbidden
	}
	targetRole, err := w.queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      targetUserID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		return err
	}
	if targetRole == "owner" {
		return ErrWorkspaceOwnerImmutable
	}

	value := sql.NullBool{}
	if override != nil {
		value = sql.NullBool{Bool: *override, Valid: true}
	}
	updated, err := w.queries.UpdateWorkspaceMemberSharePermission(ctx, sqlc.UpdateWorkspaceMemberSharePermissionParams{
		WorkspaceID:             workspaceID,
		UserID:                  targetUserID,
		SharePermissionOverride: value,
		CallerID:                callerID,
	})
	if err != nil {
		return err
	}
	if updated == 0 {
		return ErrWsForbidden
	}
	return nil
}

func (w *workspaceService) GetWorkspaceInvites(ctx context.Context, workspaceID uuid.UUID) ([]WorkspaceInviteResult, error) {
	invites, err := w.queries.GetWorkspaceInvites(ctx, workspaceID)
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting workspace invites", "workspace_id", workspaceID, "error", err)
		return nil, err
	}

	invitesResult := make([]WorkspaceInviteResult, 0, len(invites))
	for _, inv := range invites {
		invitesResult = append(invitesResult, WorkspaceInviteResult{
			ID:          inv.ID,
			WorkspaceID: inv.WorkspaceID,
			Role:        inv.Role,
			Email:       inv.Email,
			ExpiresAt:   inv.ExpiresAt.Format(time.RFC3339),
		})
	}
	return invitesResult, nil
}

func (w *workspaceService) CreateWorkspaceInvite(ctx context.Context, workspaceID uuid.UUID, email, token, role string) (*WorkspaceInviteResult, error) {
	// If the user already has an account, check they're not already a member.
	user, err := w.queries.GetUserByEmail(ctx, email)
	if err == nil {
		_, memberErr := w.queries.GetWorkspaceMember(ctx, sqlc.GetWorkspaceMemberParams{
			WorkspaceID: workspaceID,
			UserID:      user.ID,
		})
		if memberErr == nil {
			return nil, errors.New("already_a_member")
		} else if !errors.Is(memberErr, sql.ErrNoRows) {
			logger.FromContext(ctx).Errorw("error looking up workspace member", "workspace_id", workspaceID, "error", memberErr)
			return nil, memberErr
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		logger.FromContext(ctx).Errorw("error looking up user by email", "email", email, "error", err)
		return nil, err
	}

	// Always create an invite row — the user must accept explicitly.
	inv, err := w.queries.CreateWorkspaceInvite(ctx, sqlc.CreateWorkspaceInviteParams{
		WorkspaceID: workspaceID,
		Email:       email,
		Token:       token,
		Role:        role,
	})
	if err != nil {
		logger.FromContext(ctx).Errorw("error creating workspace invite", "workspace_id", workspaceID, "email", email, "error", err)
		return nil, err
	}
	return &WorkspaceInviteResult{
		ID:          inv.ID,
		WorkspaceID: inv.WorkspaceID,
		Email:       inv.Email,
		Role:        inv.Role,
		ExpiresAt:   inv.ExpiresAt.Format(time.RFC3339),
	}, nil
}

func (w *workspaceService) RemoveWorkspaceMember(ctx context.Context, workspaceID uuid.UUID, userID uuid.UUID) error {
	if err := w.queries.DeleteWorkspaceMember(ctx, sqlc.DeleteWorkspaceMemberParams{
		WorkspaceID: workspaceID,
		UserID:      userID,
	}); err != nil {
		logger.FromContext(ctx).Errorw("error removing workspace member", "user_id", userID, "workspace_id", workspaceID, "error", err)
		return err
	}
	return nil
}

func (w *workspaceService) UpdateMemberRole(ctx context.Context, workspaceID uuid.UUID, targetUserID uuid.UUID, newRole string) error {
	tx, err := w.repo.BeginTx(ctx, nil)
	if err != nil {
		logger.FromContext(ctx).Errorw("error beginning transaction for UpdateMemberRole", "workspace_id", workspaceID, "error", err)
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	txq := w.repo.Queries().WithTx(tx)
	if _, err := txq.LockWorkspace(ctx, workspaceID); err != nil {
		logger.FromContext(ctx).Errorw("error locking workspace", "workspace_id", workspaceID, "error", err)
		return err
	}

	currentRole, err := txq.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{
		WorkspaceID: workspaceID,
		UserID:      targetUserID,
	})
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting workspace member role", "target_user_id", targetUserID, "workspace_id", workspaceID, "error", err)
		return err
	}

	if currentRole == "owner" && newRole != "owner" {
		ownerCount, err := txq.CountWorkspaceOwners(ctx, workspaceID)
		if err != nil {
			logger.FromContext(ctx).Errorw("error counting workspace owners", "workspace_id", workspaceID, "error", err)
			return err
		}
		if ownerCount <= 1 {
			logger.FromContext(ctx).Warnw("rejected demotion of last workspace owner", "target_user_id", targetUserID, "workspace_id", workspaceID)
			return ErrLastWorkspaceOwner
		}
	}

	if newRole == "owner" {
		if err := txq.ClearWorkspaceMemberSharePermissionForOwnerPromotion(ctx, sqlc.ClearWorkspaceMemberSharePermissionForOwnerPromotionParams{
			WorkspaceID: workspaceID,
			UserID:      targetUserID,
		}); err != nil {
			return err
		}
	}

	if err := txq.UpdateWorkspaceMemberRole(ctx, sqlc.UpdateWorkspaceMemberRoleParams{
		WorkspaceID: workspaceID,
		UserID:      targetUserID,
		Role:        newRole,
	}); err != nil {
		logger.FromContext(ctx).Errorw("error updating workspace member role", "target_user_id", targetUserID, "workspace_id", workspaceID, "error", err)
		return err
	}

	if err := tx.Commit(); err != nil {
		logger.FromContext(ctx).Errorw("error committing workspace member role update", "target_user_id", targetUserID, "workspace_id", workspaceID, "error", err)
		return err
	}
	committed = true
	return nil
}

func (w *workspaceService) DeleteWorkspaceInvite(ctx context.Context, inviteID uuid.UUID) error {
	if err := w.queries.DeleteWorkspaceInvite(ctx, inviteID); err != nil {
		logger.FromContext(ctx).Errorw("error deleting workspace invite", "invite_id", inviteID, "error", err)
		return err
	}
	return nil
}

func (w *workspaceService) GetUserInvites(ctx context.Context, email string) ([]UserInviteResult, error) {
	rows, err := w.queries.GetUserInvitesByEmail(ctx, email)
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting user invites", "email", email, "error", err)
		return nil, err
	}
	result := make([]UserInviteResult, 0, len(rows))
	for _, r := range rows {
		result = append(result, UserInviteResult{
			ID:            r.ID,
			WorkspaceID:   r.WorkspaceID,
			WorkspaceName: r.WorkspaceName,
			WorkspaceSlug: r.WorkspaceSlug,
			Email:         r.Email,
			Token:         r.Token,
			Role:          r.Role,
			ExpiresAt:     r.ExpiresAt.Format(time.RFC3339),
		})
	}
	return result, nil
}

func (w *workspaceService) AcceptWorkspaceInvite(ctx context.Context, token string, userID uuid.UUID, userEmail string) error {
	invite, err := w.queries.GetWorkspaceInviteByToken(ctx, token)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("invite_not_found")
		}
		return err
	}
	if invite.ExpiresAt.Before(time.Now()) {
		return errors.New("invite_expired")
	}
	if !strings.EqualFold(invite.Email, userEmail) {
		return errors.New("invite_not_for_you")
	}
	// Already a member?
	_, memberErr := w.queries.GetWorkspaceMember(ctx, sqlc.GetWorkspaceMemberParams{
		WorkspaceID: invite.WorkspaceID,
		UserID:      userID,
	})
	if memberErr == nil {
		// Already a member — still delete the stale invite.
		_ = w.queries.DeleteWorkspaceInviteByToken(ctx, token)
		return errors.New("already_a_member")
	}
	if !errors.Is(memberErr, sql.ErrNoRows) {
		return memberErr
	}

	tx, err := w.repo.BeginTx(ctx, nil)
	if err != nil {
		logger.FromContext(ctx).Errorw("error beginning transaction for AcceptWorkspaceInvite", "workspace_id", invite.WorkspaceID, "error", err)
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	txq := w.repo.Queries().WithTx(tx)
	if _, err := txq.LockWorkspace(ctx, invite.WorkspaceID); err != nil {
		logger.FromContext(ctx).Errorw("error locking workspace", "workspace_id", invite.WorkspaceID, "error", err)
		return err
	}
	quota, err := txq.CheckWorkspaceResourceQuota(ctx, sqlc.CheckWorkspaceResourceQuotaParams{
		ID:              invite.WorkspaceID,
		IncomingMembers: 1,
	})
	if err != nil {
		logger.FromContext(ctx).Errorw("error checking workspace member quota", "workspace_id", invite.WorkspaceID, "error", err)
		return err
	}
	if quota.UsersExceeded {
		return ErrWorkspaceMemberQuotaExceeded
	}
	if _, err := txq.CreateWorkspaceMember(ctx, sqlc.CreateWorkspaceMemberParams{
		WorkspaceID: invite.WorkspaceID,
		UserID:      userID,
		Role:        invite.Role,
	}); err != nil {
		logger.FromContext(ctx).Errorw("error accepting workspace invite", "token", token, "error", err)
		return err
	}
	if err := txq.DeleteWorkspaceInviteByToken(ctx, token); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

func (w *workspaceService) RejectWorkspaceInvite(ctx context.Context, token string, userEmail string) error {
	invite, err := w.queries.GetWorkspaceInviteByToken(ctx, token)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("invite_not_found")
		}
		return err
	}
	if !strings.EqualFold(invite.Email, userEmail) {
		return errors.New("invite_not_for_you")
	}
	return w.queries.DeleteWorkspaceInviteByToken(ctx, token)
}

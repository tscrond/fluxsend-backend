package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
	"github.com/tscrond/fluxsend-backend/internal/service"
)

var ErrWorkspaceFilesLimitExceeded = errors.New("workspace files limit exceeded")
var ErrWorkspaceFoldersLimitExceeded = errors.New("workspace folders limit exceeded")
var ErrWorkspaceUsersLimitExceeded = errors.New("workspace users limit exceeded")
var ErrWorkspaceStorageLimitExceeded = errors.New("workspace storage limit exceeded")
var ErrWorkspacesPerUserLimitExceeded = errors.New("workspaces per user limit exceeded")

type workspaceQuotaChecks struct {
	files   bool
	storage bool
	folders bool
	members bool
}

// validateWorkspacesPerUserLimit checks whether the owner has hit their plan's
// workspace count cap. Call this before creating a new workspace.
func (s *CoreHandlers) validateWorkspacesPerUserLimit(ctx context.Context, ownerID uuid.UUID) (exceedInfo map[string]any, err error) {
	log := logger.FromContext(ctx)
	exceeded, err := s.repository.Queries().CheckWorkspacesPerUserQuota(ctx, ownerID)
	if err != nil {
		log.Errorw("DB error checking workspace count", "owner", ownerID, "error", err)
		return nil, err
	}
	if exceeded {
		s.recordQuotaRejection(ErrWorkspacesPerUserLimitExceeded)
		log.Warnw("plan limit exceeded: workspaces per user", "owner", ownerID)
		return map[string]any{
			"msg": "You have reached the maximum number of workspaces for your plan",
		}, ErrWorkspacesPerUserLimitExceeded
	}
	return nil, nil
}

// validateWorkspaceResourceLimits checks the requested per-workspace resource
// caps for a specific operation. pendingBytes is the size of the incoming
// upload (0 for non-upload operations).
func (s *CoreHandlers) validateWorkspaceResourceLimits(
	ctx context.Context,
	workspaceID uuid.UUID,
	pendingBytes int64,
	checks workspaceQuotaChecks,
	candidateCallerID uuid.UUID,
	canDeleteCandidateAny bool,
) (exceedInfo map[string]any, err error) {
	log := logger.FromContext(ctx)
	quota, err := s.repository.Queries().GetWorkspaceQuotaDetails(ctx, workspaceID)
	if err != nil {
		log.Errorw("DB error checking workspace resource quota", "workspace_id", workspaceID, "error", err)
		return nil, err
	}

	switch {
	case checks.files && quota.FileCount >= quota.MaxFilesWorkspace:
		s.recordQuotaRejection(ErrWorkspaceFilesLimitExceeded)
		log.Warnw("plan limit exceeded: workspace files", "workspace_id", workspaceID)
		return map[string]any{
			"msg": "This workspace has reached the maximum number of files for your plan",
		}, ErrWorkspaceFilesLimitExceeded
	case checks.storage && quota.TotalBytes+pendingBytes > quota.MaxTotalStorageBytesWorkspace:
		s.recordQuotaRejection(ErrWorkspaceStorageLimitExceeded)
		log.Warnw("plan limit exceeded: workspace storage", "workspace_id", workspaceID)
		quotaRow := sqlc.CheckWorkspaceResourceQuotaRow{
			StorageExceeded:               true,
			CurrentBytes:                  quota.CurrentBytes,
			HistoryBytes:                  quota.HistoryBytes,
			TotalBytes:                    quota.TotalBytes,
			MaxTotalStorageBytesWorkspace: quota.MaxTotalStorageBytesWorkspace,
		}
		return nil, service.WorkspaceUploadQuotaError(
			ctx,
			s.repository.Queries(),
			workspaceID,
			quotaRow,
			pendingBytes,
			nil,
			candidateCallerID,
			canDeleteCandidateAny,
		)
	case checks.folders && quota.FolderCount >= quota.MaxWorkspaceFolders:
		s.recordQuotaRejection(ErrWorkspaceFoldersLimitExceeded)
		log.Warnw("plan limit exceeded: workspace folders", "workspace_id", workspaceID)
		return map[string]any{
			"msg": "This workspace has reached the maximum number of folders for your plan",
		}, ErrWorkspaceFoldersLimitExceeded
	case checks.members && quota.MemberCount >= quota.MaxUsersWorkspace:
		s.recordQuotaRejection(ErrWorkspaceUsersLimitExceeded)
		log.Warnw("plan limit exceeded: workspace members", "workspace_id", workspaceID)
		return map[string]any{
			"msg": "This workspace has reached the maximum number of members for your plan",
		}, ErrWorkspaceUsersLimitExceeded
	}
	return nil, nil
}

func (s *CoreHandlers) validateWorkspaceUploadLimits(
	ctx context.Context,
	workspaceID uuid.UUID,
	fullPath, fileName string,
	pendingBytes int64,
	callerID uuid.UUID,
	canDeleteCandidateAny bool,
) (map[string]any, error) {
	_, err := s.repository.Queries().GetWorkspaceFileByName(ctx, sqlc.GetWorkspaceFileByNameParams{
		WorkspaceID: workspaceID,
		Path:        wsNormalizePathParam(fullPath),
		FileName:    fileName,
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return s.validateWorkspaceResourceLimits(ctx, workspaceID, pendingBytes, workspaceQuotaChecks{
		files:   errors.Is(err, sql.ErrNoRows),
		storage: true,
	}, callerID, canDeleteCandidateAny)
}

// resolveWorkspaceRole fetches the caller's role in the workspace identified by
// the {workspace_id} URL param. Returns ("", false) on any error.
func (s *CoreHandlers) resolveWorkspaceRole(r *http.Request, callerID uuid.UUID) (workspaceID uuid.UUID, role string, ok bool) {
	rawID := chi.URLParam(r, "workspace_id")
	workspaceID, err := uuid.Parse(rawID)
	if err != nil {
		return uuid.Nil, "", false
	}
	role, err = s.workspaces.GetUserWorkspaceRole(r.Context(), callerID, workspaceID)
	if err != nil {
		return uuid.Nil, "", false
	}
	return workspaceID, role, true
}

// ── Local helpers ─────────────────────────────────────────────────────────────

// wsNormalizePathParam normalises a URL query param to a canonical workspace path.
func wsNormalizePathParam(p string) string {
	p = strings.TrimSpace(p)
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}

func wsCanWrite(role string) bool {
	return role == "owner" || role == "admin" || role == "editor"
}

func wsCanAdmin(role string) bool {
	return role == "owner" || role == "admin"
}

func wsCanWriteAPIKeys(role string) bool {
	return role == "owner" || role == "admin"
}

package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/operation"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

const (
	VersionActionUploadComplete = "upload_complete"
	VersionActionRestore        = "restore"
	VersionActionDelete         = "delete"
	VersionActionCommentUpdate  = "comment_update"
	VersionActionRetention      = "retention"
	VersionActionShareCreate    = "share_create"
	VersionActionShareRevoke    = "share_revoke"

	VersionOutcomeSucceeded = "succeeded"
	VersionOutcomeFailed    = "failed"
	VersionOutcomeDenied    = "denied"
	VersionOutcomeConflict  = "conflict"
	VersionOutcomeInvalid   = "invalid"

	defaultOperationPageLimit = 50
	maxOperationPageLimit     = 100
)

var ErrInvalidVersionOperationCursor = errors.New("invalid version operation cursor")

type VersionOperationTarget struct {
	PersonalFileID  *int32
	WorkspaceID     *uuid.UUID
	WorkspaceFileID *uuid.UUID
	UploadID        *uuid.UUID
}

type VersionOperationInput struct {
	Actor            *operation.Actor
	DefaultActorKind string
	DefaultActorID   string
	Action           string
	Target           VersionOperationTarget
	SourceVersion    *versionOperationVersion
	ResultVersion    *versionOperationVersion
	Outcome          string
	Reason           string
	Source           string
	Detail           map[string]any
}

type versionOperationVersion struct {
	ID     uuid.UUID
	Number int32
}

// VersionOperationRecorder appends one redacted row per logical attempt.
// Attempt keys make duplicate retries a no-op.
type VersionOperationRecorder struct {
	queries sqlc.Querier
}

func NewVersionOperationRecorder(queries sqlc.Querier) *VersionOperationRecorder {
	return &VersionOperationRecorder{queries: queries}
}

func (r *VersionOperationRecorder) Record(ctx context.Context, queries sqlc.Querier, input VersionOperationInput) error {
	if r == nil || queries == nil {
		return nil
	}
	actor, ok := operation.ActorFromContext(ctx)
	if input.Actor != nil {
		actor = *input.Actor
		ok = true
	}
	if !ok {
		kind := input.DefaultActorKind
		if kind == "" {
			kind = operation.ActorSession
		}
		actor = operation.NormalizeActor(operation.Actor{Kind: kind, ID: input.DefaultActorID})
	}
	if actor.Kind == "" || actor.ID == "" {
		actor = operation.Actor{Kind: operation.ActorWorker, ID: "system"}
	}

	correlationID := safeCorrelationID(logger.RequestID(ctx))
	detail := input.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	detailJSON, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("marshal version operation detail: %w", err)
	}
	if len(detailJSON) > 2048 {
		detailJSON = []byte(`{"truncated":true}`)
	}

	params := sqlc.InsertVersionOperationParams{
		ActorKind:     actor.Kind,
		ActorID:       actor.ID,
		ActorDisplay:  actor.Display,
		Action:        input.Action,
		Outcome:       input.Outcome,
		Reason:        boundedOperationText(input.Reason, 160),
		Source:        boundedOperationText(input.Source, 80),
		CorrelationID: correlationID,
		AttemptKey:    operationAttemptKey(correlationID, input.Action, input.Target),
		Detail:        detailJSON,
	}
	if input.Target.PersonalFileID != nil {
		params.PersonalFileID = sql.NullInt32{Int32: *input.Target.PersonalFileID, Valid: true}
	}
	if input.Target.WorkspaceFileID != nil {
		params.WorkspaceFileID = uuid.NullUUID{UUID: *input.Target.WorkspaceFileID, Valid: true}
	}
	if input.Target.WorkspaceID != nil {
		params.WorkspaceID = uuid.NullUUID{UUID: *input.Target.WorkspaceID, Valid: true}
	}
	if input.Target.UploadID != nil {
		params.TargetUploadID = uuid.NullUUID{UUID: *input.Target.UploadID, Valid: true}
	}
	if input.SourceVersion != nil {
		params.SourceVersionID = uuid.NullUUID{UUID: input.SourceVersion.ID, Valid: true}
		params.SourceVersionNumber = sql.NullInt32{Int32: input.SourceVersion.Number, Valid: true}
	}
	if input.ResultVersion != nil {
		params.ResultVersionID = uuid.NullUUID{UUID: input.ResultVersion.ID, Valid: true}
		params.ResultVersionNumber = sql.NullInt32{Int32: input.ResultVersion.Number, Valid: true}
	}
	if _, err := queries.InsertVersionOperation(ctx, params); err != nil {
		return fmt.Errorf("insert version operation: %w", err)
	}
	return nil
}

func VersionOperationVersion(id uuid.UUID, number int32) *versionOperationVersion {
	return &versionOperationVersion{ID: id, Number: number}
}

type VersionOperationRow struct {
	ID                  uuid.UUID      `json:"id"`
	ActorKind           string         `json:"actor_kind"`
	ActorID             string         `json:"actor_id"`
	ActorDisplay        string         `json:"actor_display,omitempty"`
	Action              string         `json:"action"`
	SourceVersionID     string         `json:"source_version_id,omitempty"`
	ResultVersionID     string         `json:"result_version_id,omitempty"`
	SourceVersionNumber *int32         `json:"source_version_number,omitempty"`
	ResultVersionNumber *int32         `json:"result_version_number,omitempty"`
	CreatedAt           time.Time      `json:"created_at"`
	Outcome             string         `json:"outcome"`
	Reason              string         `json:"reason,omitempty"`
	Source              string         `json:"source,omitempty"`
	CorrelationID       string         `json:"correlation_id"`
	Detail              map[string]any `json:"detail"`
}

type VersionOperationPage struct {
	Operations []VersionOperationRow `json:"operations"`
	NextCursor string                `json:"next_cursor,omitempty"`
}

type VersionOperationHistoryService interface {
	ListPersonalVersionOperations(ctx context.Context, userID uuid.UUID, fileID int32, cursor string, limit int) (*VersionOperationPage, error)
	ListWorkspaceVersionOperations(ctx context.Context, workspaceID, fileID, callerID uuid.UUID, cursor string, limit int) (*VersionOperationPage, error)
}

type versionOperationHistoryService struct {
	log     *zap.SugaredLogger
	queries sqlc.Querier
}

func NewVersionOperationHistoryService(log *zap.SugaredLogger, queries sqlc.Querier) VersionOperationHistoryService {
	return &versionOperationHistoryService{log: log, queries: queries}
}

func (s *versionOperationHistoryService) ListPersonalVersionOperations(ctx context.Context, userID uuid.UUID, fileID int32, cursor string, limit int) (*VersionOperationPage, error) {
	if _, err := s.queries.GetFileByOwnerAndID(ctx, sqlc.GetFileByOwnerAndIDParams{OwnerID: userID, ID: fileID}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrVersionOperationNotFound
		}
		return nil, err
	}
	pageLimit, before, hasCursor, err := operationPageArgs(cursor, limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.queries.ListPersonalVersionOperations(ctx, sqlc.ListPersonalVersionOperationsParams{
		PersonalFileID:  sql.NullInt32{Int32: fileID, Valid: true},
		HasCursor:       hasCursor,
		BeforeCreatedAt: before.CreatedAt,
		BeforeID:        before.ID,
		RowLimit:        int32(pageLimit + 1),
	})
	if err != nil {
		return nil, err
	}
	return versionOperationPage(rows, pageLimit), nil
}

func (s *versionOperationHistoryService) ListWorkspaceVersionOperations(ctx context.Context, workspaceID, fileID, callerID uuid.UUID, cursor string, limit int) (*VersionOperationPage, error) {
	if _, err := s.queries.GetUserWorkspaceRole(ctx, sqlc.GetUserWorkspaceRoleParams{WorkspaceID: workspaceID, UserID: callerID}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrWsForbidden
		}
		return nil, err
	}
	if _, err := s.queries.GetWorkspaceFileById(ctx, sqlc.GetWorkspaceFileByIdParams{ID: fileID, WorkspaceID: workspaceID}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrVersionOperationNotFound
		}
		return nil, err
	}
	pageLimit, before, hasCursor, err := operationPageArgs(cursor, limit)
	if err != nil {
		return nil, err
	}
	rows, err := s.queries.ListWorkspaceVersionOperations(ctx, sqlc.ListWorkspaceVersionOperationsParams{
		WorkspaceFileID: uuid.NullUUID{UUID: fileID, Valid: true},
		HasCursor:       hasCursor,
		BeforeCreatedAt: before.CreatedAt,
		BeforeID:        before.ID,
		RowLimit:        int32(pageLimit + 1),
	})
	if err != nil {
		return nil, err
	}
	return versionOperationPage(rows, pageLimit), nil
}

var ErrVersionOperationNotFound = errors.New("version operation history not found")

func versionOperationPage(rows []sqlc.FileVersionOperation, limit int) *VersionOperationPage {
	page := &VersionOperationPage{Operations: make([]VersionOperationRow, 0, min(len(rows), limit))}
	for i, row := range rows {
		if i == limit {
			break
		}
		page.Operations = append(page.Operations, versionOperationRow(row))
	}
	if len(rows) > limit && len(page.Operations) > 0 {
		last := rows[limit-1]
		page.NextCursor = encodeOperationCursor(operationCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	return page
}

func versionOperationRow(row sqlc.FileVersionOperation) VersionOperationRow {
	detail := map[string]any{}
	if len(row.Detail) > 0 {
		_ = json.Unmarshal(row.Detail, &detail)
	}
	result := VersionOperationRow{
		ID:              row.ID,
		ActorKind:       row.ActorKind,
		ActorID:         row.ActorID,
		ActorDisplay:    row.ActorDisplay,
		Action:          row.Action,
		CreatedAt:       row.CreatedAt,
		Outcome:         row.Outcome,
		Reason:          row.Reason,
		Source:          row.Source,
		CorrelationID:   row.CorrelationID,
		Detail:          detail,
		SourceVersionID: nullableUUIDText(row.SourceVersionID),
		ResultVersionID: nullableUUIDText(row.ResultVersionID),
	}
	if row.SourceVersionNumber.Valid {
		number := row.SourceVersionNumber.Int32
		result.SourceVersionNumber = &number
	}
	if row.ResultVersionNumber.Valid {
		number := row.ResultVersionNumber.Int32
		result.ResultVersionNumber = &number
	}
	return result
}

type operationCursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

func operationPageArgs(cursor string, limit int) (int, operationCursor, bool, error) {
	if limit <= 0 {
		limit = defaultOperationPageLimit
	}
	if limit > maxOperationPageLimit {
		limit = maxOperationPageLimit
	}
	cursor = strings.TrimSpace(cursor)
	if cursor == "" {
		return limit, operationCursor{}, false, nil
	}
	if len(cursor) > 512 {
		return 0, operationCursor{}, false, ErrInvalidVersionOperationCursor
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, operationCursor{}, false, ErrInvalidVersionOperationCursor
	}
	var payload struct {
		CreatedAt string `json:"created_at"`
		ID        string `json:"id"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return 0, operationCursor{}, false, ErrInvalidVersionOperationCursor
	}
	createdAt, err := time.Parse(time.RFC3339Nano, payload.CreatedAt)
	if err != nil {
		return 0, operationCursor{}, false, ErrInvalidVersionOperationCursor
	}
	id, err := uuid.Parse(payload.ID)
	if err != nil || id == uuid.Nil {
		return 0, operationCursor{}, false, ErrInvalidVersionOperationCursor
	}
	return limit, operationCursor{CreatedAt: createdAt, ID: id}, true, nil
}

func encodeOperationCursor(cursor operationCursor) string {
	payload, _ := json.Marshal(map[string]string{
		"created_at": cursor.CreatedAt.UTC().Format(time.RFC3339Nano),
		"id":         cursor.ID.String(),
	})
	return base64.RawURLEncoding.EncodeToString(payload)
}

func operationAttemptKey(correlationID, action string, target VersionOperationTarget) string {
	var targetKey string
	switch {
	case target.PersonalFileID != nil:
		targetKey = fmt.Sprintf("personal:%d", *target.PersonalFileID)
	case target.WorkspaceFileID != nil:
		targetKey = fmt.Sprintf("workspace:%s:%s", nullableUUIDKey(target.WorkspaceID), target.WorkspaceFileID.String())
	case target.UploadID != nil:
		targetKey = "upload:" + target.UploadID.String()
	default:
		targetKey = "unknown"
	}
	sum := sha256.Sum256([]byte(action + "\x00" + targetKey + "\x00" + correlationID))
	return hex.EncodeToString(sum[:])
}

func nullableUUIDKey(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

func safeCorrelationID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "internal:" + uuid.NewString()
	}
	if len(value) <= 160 {
		valid := true
		for _, r := range value {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') || strings.ContainsRune("._:-", r) {
				continue
			}
			valid = false
			break
		}
		if valid {
			return value
		}
	}
	sum := sha256.Sum256([]byte(value))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func boundedOperationText(value string, max int) string {
	value = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(value))
	runes := []rune(value)
	if len(runes) > max {
		runes = runes[:max]
	}
	return string(runes)
}

func nullableUUIDText(value uuid.NullUUID) string {
	if !value.Valid {
		return ""
	}
	return value.UUID.String()
}

func operationFailureOutcome(err error) (string, string) {
	switch {
	case errors.Is(err, ErrAccessDenied), errors.Is(err, ErrWsForbidden):
		return VersionOutcomeDenied, "forbidden"
	case errors.Is(err, ErrVersionConflict):
		return VersionOutcomeConflict, "current_version_changed"
	case errors.Is(err, ErrFileVersionIsCurrent):
		return VersionOutcomeConflict, "current_version"
	case errors.Is(err, ErrVersionCommentInvalid), errors.Is(err, ErrVersionCommentTooLong):
		return VersionOutcomeInvalid, "invalid_comment"
	case errors.Is(err, ErrMultipartUploadIncomplete):
		return VersionOutcomeInvalid, "upload_incomplete"
	case errors.Is(err, ErrMultipartUploadClosed):
		return VersionOutcomeConflict, "upload_closed"
	case errors.Is(err, storagetypes.ErrUploadFailed):
		return VersionOutcomeFailed, "storage_failed"
	default:
		return VersionOutcomeFailed, "operation_failed"
	}
}

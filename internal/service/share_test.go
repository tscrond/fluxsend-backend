package service

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/mocks"
	"github.com/tscrond/fluxsend-backend/internal/repo/sqlc"
)

func newShareTestSvc(q *mocks.MockQuerier, stor *mocks.MockObjectStorage, email *mocks.MockEmailSender) ShareService {
	return NewShareService(zap.NewNop().Sugar(), q, nil, stor, nil, email, "https://api.example.com", "https://app.example.com", "noreply@example.com")
}

func newShareTestSvcWithRepository(db *sql.DB, stor *mocks.MockObjectStorage, email *mocks.MockEmailSender) ShareService {
	repository := &apiKeyTestRepository{db: db, queries: sqlc.New(db)}
	return NewShareService(zap.NewNop().Sugar(), repository.Queries(), repository, stor, nil, email, "https://api.example.com", "https://app.example.com", "noreply@example.com")
}

// --- GetSharedForUser -----------------------------------------------------

func TestShareService_GetSharedForUser_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	now := time.Now().Add(24 * time.Hour)
	ownerID := uuid.New()

	rows := []sqlc.GetFilesSharedWithUserRow{{
		OwnerID:      ownerID,
		FileName:     "doc.pdf",
		FileType:     sql.NullString{Valid: true, String: "application/pdf"},
		Md5Checksum:  "abc",
		SharedBy:     sql.NullString{Valid: true, String: "alice@example.com"},
		SharedFor:    sql.NullString{Valid: true, String: "bob@example.com"},
		SharingToken: "tok123",
		ExpiresAt:    now,
		Size:         1024,
		FileID:       sql.NullInt32{Valid: true, Int32: 1},
	}}
	q.EXPECT().GetFilesSharedWithUser(gomock.Any(), sql.NullString{Valid: true, String: "bob@example.com"}).
		Return(rows, nil)

	result, err := svc.GetSharedForUser(context.Background(), "bob@example.com")
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "doc.pdf", result[0].FileName)
	assert.Equal(t, "alice@example.com", result[0].SharedBy)
	assert.Equal(t, "tok123", result[0].SharingToken)
	assert.Equal(t, "https://app.example.com/embed/tok123", result[0].EmbedLink)
}

func TestShareService_GetSharedForUser_EmptyList(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().GetFilesSharedWithUser(gomock.Any(), gomock.Any()).Return(nil, nil)

	result, err := svc.GetSharedForUser(context.Background(), "nobody@example.com")
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestShareService_GetSharedForUser_DBError(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	dbErr := errors.New("connection error")
	q.EXPECT().GetFilesSharedWithUser(gomock.Any(), gomock.Any()).Return(nil, dbErr)

	_, err := svc.GetSharedForUser(context.Background(), "user@example.com")
	assert.ErrorIs(t, err, dbErr)
}

// --- GetSharedByUser ------------------------------------------------------

func TestShareService_GetSharedByUser_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	ownerID := uuid.New()
	rows := []sqlc.GetFilesSharedByUserRow{{
		OwnerID:      ownerID,
		FileName:     "report.docx",
		Md5Checksum:  "def",
		SharedBy:     sql.NullString{Valid: true, String: "alice@example.com"},
		SharedFor:    sql.NullString{Valid: true, String: "bob@example.com"},
		SharingToken: "sharetok",
		ExpiresAt:    time.Now().Add(time.Hour),
	}}
	q.EXPECT().GetFilesSharedByUser(gomock.Any(), sql.NullString{Valid: true, String: "alice@example.com"}).
		Return(rows, nil)

	result, err := svc.GetSharedByUser(context.Background(), "alice@example.com")
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "report.docx", result[0].FileName)
	assert.Equal(t, "https://app.example.com/embed/sharetok", result[0].EmbedLink)
}

// --- CountUnseen ----------------------------------------------------------

func TestShareService_CountUnseen(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().CountUnseenShares(gomock.Any(), sql.NullString{Valid: true, String: "bob@example.com"}).
		Return(int64(3), nil)

	count, err := svc.CountUnseen(context.Background(), "bob@example.com")
	require.NoError(t, err)
	assert.Equal(t, int64(3), count)
}

// --- MarkSeen -------------------------------------------------------------

func TestShareService_MarkSeen_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().MarkShareSeen(gomock.Any(), sqlc.MarkShareSeenParams{
		SharingToken: "tok123",
		SharedFor:    sql.NullString{Valid: true, String: "bob@example.com"},
	}).Return(sqlc.Share{}, nil)

	err := svc.MarkSeen(context.Background(), "bob@example.com", "tok123")
	assert.NoError(t, err)
}

// --- GetPublicShareInfo ---------------------------------------------------

func TestShareService_GetPublicShareInfo_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	expiresAt := time.Now().Add(24 * time.Hour)
	q.EXPECT().GetPublicShareMetadata(gomock.Any(), "valid-token").
		Return(sqlc.GetPublicShareMetadataRow{
			FileName:       "important.zip",
			ExpiresAt:      expiresAt,
			PasswordHash:   sql.NullString{Valid: false},
			FailedAttempts: 0,
		}, nil)

	info, err := svc.GetPublicShareInfo(context.Background(), "valid-token")
	require.NoError(t, err)
	assert.Equal(t, "important.zip", info.FileName)
	assert.False(t, info.PasswordProtected)
}

func TestShareService_GetPublicShareInfo_PasswordProtected(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().GetPublicShareMetadata(gomock.Any(), "pw-token").
		Return(sqlc.GetPublicShareMetadataRow{
			FileName:  "secret.zip",
			ExpiresAt: time.Now().Add(time.Hour),
			PasswordHash: sql.NullString{
				Valid:  true,
				String: "$2a$10$somethinghashed",
			},
		}, nil)

	info, err := svc.GetPublicShareInfo(context.Background(), "pw-token")
	require.NoError(t, err)
	assert.True(t, info.PasswordProtected)
}

func TestShareService_GetPublicShareInfo_Expired(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().GetPublicShareMetadata(gomock.Any(), "expired-token").
		Return(sqlc.GetPublicShareMetadataRow{
			ExpiresAt: time.Now().Add(-time.Hour), // in the past
		}, nil)

	_, err := svc.GetPublicShareInfo(context.Background(), "expired-token")
	assert.ErrorIs(t, err, ErrTokenExpired)
}

func TestShareService_GetPublicShareInfo_TooManyFailedAttempts(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().GetPublicShareMetadata(gomock.Any(), "blocked-token").
		Return(sqlc.GetPublicShareMetadataRow{
			ExpiresAt:      time.Now().Add(time.Hour),
			FailedAttempts: maxShareFailedAttempts,
		}, nil)

	_, err := svc.GetPublicShareInfo(context.Background(), "blocked-token")
	assert.ErrorIs(t, err, ErrShareBlocked)
}

func TestShareService_GetPublicShareInfo_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().GetPublicShareMetadata(gomock.Any(), "ghost-token").
		Return(sqlc.GetPublicShareMetadataRow{}, sql.ErrNoRows)

	_, err := svc.GetPublicShareInfo(context.Background(), "ghost-token")
	assert.Error(t, err)
}

// --- ResolvePublicDownload ------------------------------------------------

func TestShareService_ResolvePublicDownload_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	storageID := uuid.New()
	const bucket = "fluxsend-user"

	q.EXPECT().GetTokenExpirationTime(gomock.Any(), "tok").
		Return(time.Now().Add(time.Hour), nil)
	q.EXPECT().GetSharedFileIdFromToken(gomock.Any(), "tok").
		Return(sql.NullInt32{Valid: true, Int32: 1}, nil)
	q.EXPECT().GetBucketAndObjectFromToken(gomock.Any(), "tok").
		Return(sqlc.GetBucketAndObjectFromTokenRow{
			UserBucket:     sql.NullString{Valid: true, String: bucket},
			StorageMapping: storageID,
			FileName:       "doc.pdf",
			PasswordHash:   sql.NullString{Valid: false},
			FailedAttempts: 0,
			SharedBy:       sql.NullString{Valid: true, String: "alice@example.com"},
		}, nil)
	stor.EXPECT().GenerateSignedURL(gomock.Any(), bucket, storageID.String(), gomock.Any(), gomock.Any()).
		Return("https://signed-url.example.com/file", nil)

	result, err := svc.ResolvePublicDownload(context.Background(), "tok", "view", "")
	require.NoError(t, err)
	assert.Equal(t, "https://signed-url.example.com/file", result.URL)
	assert.Equal(t, "doc.pdf", result.FileName)
}

func TestShareService_ResolvePublicDownload_TokenExpired(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().GetTokenExpirationTime(gomock.Any(), "expired-tok").
		Return(time.Now().Add(-time.Hour), nil)

	_, err := svc.ResolvePublicDownload(context.Background(), "expired-tok", "view", "")
	assert.ErrorIs(t, err, ErrTokenExpired)
}

func TestShareService_ResolvePublicDownload_WrongPassword(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	// bcrypt hash of "correct-password"
	const hashedPw = "$2a$10$ixdWDYlTjwBqgXZU3UQ7Oe.NqpBc0sZFiNFYqWv6uNH3mB6VkRm6e"

	q.EXPECT().GetTokenExpirationTime(gomock.Any(), "pw-tok").
		Return(time.Now().Add(time.Hour), nil)
	q.EXPECT().GetSharedFileIdFromToken(gomock.Any(), "pw-tok").
		Return(sql.NullInt32{Valid: true, Int32: 1}, nil)
	q.EXPECT().GetBucketAndObjectFromToken(gomock.Any(), "pw-tok").
		Return(sqlc.GetBucketAndObjectFromTokenRow{
			PasswordHash:   sql.NullString{Valid: true, String: hashedPw},
			FailedAttempts: 0,
			SharedBy:       sql.NullString{Valid: true, String: "owner@example.com"},
		}, nil)
	// Wrong password causes increment
	q.EXPECT().IncrementShareFailedAttempts(gomock.Any(), "pw-tok").Return(int32(1), nil)

	_, err := svc.ResolvePublicDownload(context.Background(), "pw-tok", "view", "wrong-password")
	assert.ErrorIs(t, err, ErrWrongPassword)
}

func TestShareService_ResolvePublicDownload_PasswordRequired(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().GetTokenExpirationTime(gomock.Any(), "pw-tok").
		Return(time.Now().Add(time.Hour), nil)
	q.EXPECT().GetSharedFileIdFromToken(gomock.Any(), "pw-tok").
		Return(sql.NullInt32{Valid: true, Int32: 1}, nil)
	q.EXPECT().GetBucketAndObjectFromToken(gomock.Any(), "pw-tok").
		Return(sqlc.GetBucketAndObjectFromTokenRow{
			PasswordHash:   sql.NullString{Valid: true, String: "somehash"},
			FailedAttempts: 0,
		}, nil)

	_, err := svc.ResolvePublicDownload(context.Background(), "pw-tok", "view", "")
	assert.ErrorIs(t, err, ErrPasswordRequired)
}

func TestShareService_ResolvePublicDownload_Blocked(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().GetTokenExpirationTime(gomock.Any(), "blocked-tok").
		Return(time.Now().Add(time.Hour), nil)
	q.EXPECT().GetSharedFileIdFromToken(gomock.Any(), "blocked-tok").
		Return(sql.NullInt32{Valid: true, Int32: 1}, nil)
	q.EXPECT().GetBucketAndObjectFromToken(gomock.Any(), "blocked-tok").
		Return(sqlc.GetBucketAndObjectFromTokenRow{
			FailedAttempts: maxShareFailedAttempts,
		}, nil)

	_, err := svc.ResolvePublicDownload(context.Background(), "blocked-tok", "view", "")
	assert.ErrorIs(t, err, ErrShareBlocked)
}

// --- ResolvePersonalDownload ---------------------------------------------

func TestShareService_ResolvePersonalDownload_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	ownerID := uuid.New()
	storageID := uuid.New()
	const bucket = "fluxsend-user"

	q.EXPECT().GetFileIdFromToken(gomock.Any(), sql.NullString{Valid: true, String: "priv-tok"}).
		Return(int32(1), nil)
	q.EXPECT().GetBucketObjectAndOwnerFromPrivateToken(gomock.Any(), sql.NullString{Valid: true, String: "priv-tok"}).
		Return(sqlc.GetBucketObjectAndOwnerFromPrivateTokenRow{
			OwnerID:    ownerID,
			BucketName: sql.NullString{Valid: true, String: bucket},
			ObjectName: storageID,
			FileName:   "private.zip",
		}, nil)
	stor.EXPECT().GenerateSignedURL(gomock.Any(), bucket, storageID.String(), gomock.Any(), gomock.Any()).
		Return("https://signed-url.example.com/private", nil)

	result, err := svc.ResolvePersonalDownload(context.Background(), ownerID, "priv-tok", "view")
	require.NoError(t, err)
	assert.Equal(t, "private.zip", result.FileName)
}

func TestShareService_ResolvePersonalDownload_WrongOwner(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	realOwnerID := uuid.New()
	requestorID := uuid.New()

	q.EXPECT().GetFileIdFromToken(gomock.Any(), gomock.Any()).Return(int32(1), nil)
	q.EXPECT().GetBucketObjectAndOwnerFromPrivateToken(gomock.Any(), gomock.Any()).
		Return(sqlc.GetBucketObjectAndOwnerFromPrivateTokenRow{
			OwnerID: realOwnerID, // different from requestor
		}, nil)

	_, err := svc.ResolvePersonalDownload(context.Background(), requestorID, "priv-tok", "view")
	assert.ErrorIs(t, err, ErrAccessDenied)
}

// --- QuickShare -----------------------------------------------------------

func TestShareService_QuickShare_HappyPath(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvcWithRepository(db, stor, emailSvc)

	ownerID := uuid.New()
	fileID := int32(10)
	createdAt := time.Now()
	expiresAt := createdAt.Add(24 * time.Hour)

	mock.ExpectQuery("GetFileByOwnerAndName").
		WithArgs(ownerID, "file.txt").
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "md5_checksum", "storage_mapping"}).
			AddRow(fileID, "file.txt", "csum", uuid.New()))
	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WithArgs(ownerID, int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	mock.ExpectQuery("InsertPublicShare").
		WithArgs(
			sql.NullString{Valid: true, String: "alice@example.com"},
			sql.NullInt32{Valid: true, Int32: fileID},
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "shared_by", "shared_for", "sharing_token", "file_id", "created_at", "expires_at",
			"received_seen_at", "shared_by_user_id", "password_hash", "failed_attempts",
			"is_version_pinned", "pinned_version_id",
		}).AddRow(
			int32(1),
			sql.NullString{Valid: true, String: "alice@example.com"},
			nil,
			"generated-token",
			sql.NullInt32{Valid: true, Int32: fileID},
			createdAt,
			expiresAt,
			nil,
			nil,
			nil,
			int32(0),
			false,
			nil,
		))
	mock.ExpectCommit()

	result, err := svc.QuickShare(context.Background(), "alice@example.com", ownerID, "file.txt", "24h", "", nil)
	require.NoError(t, err)
	assert.Equal(t, "generated-token", result.SharingToken)
	assert.Contains(t, result.SharingLink, "generated-token")
	assert.Equal(t, "https://app.example.com/embed/generated-token", result.EmbedLink)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShareService_QuickShare_RejectsQuota(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvcWithRepository(db, stor, emailSvc)

	ownerID := uuid.New()
	mock.ExpectQuery("GetFileByOwnerAndName").
		WithArgs(ownerID, "file.txt").
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "md5_checksum", "storage_mapping"}).
			AddRow(int32(10), "file.txt", "csum", uuid.New()))
	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WithArgs(ownerID, int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(true))
	mock.ExpectRollback()

	_, err = svc.QuickShare(context.Background(), "alice@example.com", ownerID, "file.txt", "24h", "", nil)
	require.ErrorIs(t, err, ErrShareQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShareService_QuickShare_PinnedVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	svc := newShareTestSvcWithRepository(
		db,
		mocks.NewMockObjectStorage(ctrl),
		mocks.NewMockEmailSender(ctrl),
	)
	ownerID := uuid.New()
	const fileID int32 = 10
	versionID := uuid.New()
	now := time.Now()
	expiresAt := now.Add(time.Hour)

	mock.ExpectQuery("GetFileByOwnerAndName").
		WithArgs(ownerID, "file.txt").
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "md5_checksum", "storage_mapping"}).
			AddRow(fileID, "file.txt", "logical-checksum", uuid.New()))
	mock.ExpectQuery("GetPersonalFileVersion").
		WithArgs(fileID, versionID).
		WillReturnRows(fileVersionSQLRows(versionID, fileID, 1, uuid.NewString(), 12, "retained-checksum", false, now))
	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WithArgs(ownerID, int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	mock.ExpectQuery("InsertPinnedPublicShare").
		WithArgs(
			sql.NullString{String: "alice@example.com", Valid: true},
			sql.NullInt32{Int32: fileID, Valid: true},
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			uuid.NullUUID{UUID: versionID, Valid: true},
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "shared_by", "shared_for", "sharing_token", "file_id", "created_at", "expires_at",
			"received_seen_at", "shared_by_user_id", "password_hash", "failed_attempts",
			"is_version_pinned", "pinned_version_id",
		}).AddRow(
			int32(1), sql.NullString{String: "alice@example.com", Valid: true}, nil, "pinned-token",
			sql.NullInt32{Int32: fileID, Valid: true}, now, expiresAt, nil, nil, nil, int32(0), true, versionID,
		))
	mock.ExpectCommit()

	result, err := svc.QuickShare(context.Background(), "alice@example.com", ownerID, "file.txt", "1h", "", &versionID)
	require.NoError(t, err)
	assert.Equal(t, "pinned-token", result.SharingToken)
	assert.Equal(t, versionID.String(), result.PinnedVersionID)
	assert.Equal(t, int32(1), result.PinnedVersionNumber)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShareService_QuickShare_RejectsForeignPinnedVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctrl := gomock.NewController(t)
	svc := newShareTestSvcWithRepository(
		db,
		mocks.NewMockObjectStorage(ctrl),
		mocks.NewMockEmailSender(ctrl),
	)
	ownerID := uuid.New()
	versionID := uuid.New()
	mock.ExpectQuery("GetFileByOwnerAndName").
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "md5_checksum", "storage_mapping"}).
			AddRow(int32(10), "file.txt", "checksum", uuid.New()))
	mock.ExpectQuery("GetPersonalFileVersion").
		WithArgs(int32(10), versionID).
		WillReturnError(sql.ErrNoRows)

	_, err = svc.QuickShare(context.Background(), "alice@example.com", ownerID, "file.txt", "1h", "", &versionID)
	require.ErrorIs(t, err, ErrFileVersionNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShareService_QuickShare_PasswordTooLong(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	ownerID := uuid.New()
	// Must resolve file first before password check in QuickShare
	q.EXPECT().GetFileByOwnerAndName(gomock.Any(), gomock.Any()).
		Return(sqlc.GetFileByOwnerAndNameRow{ID: 1}, nil)

	tooLongPw := string(make([]byte, maxPasswordBytes+1))
	_, err := svc.QuickShare(context.Background(), "alice@example.com", ownerID, "file.txt", "24h", tooLongPw, nil)
	assert.ErrorIs(t, err, ErrPasswordTooLong)
}

func TestShareService_QuickShare_InvalidDuration(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	_, err := svc.QuickShare(context.Background(), "alice@example.com", uuid.New(), "file.txt", "not-a-duration", "", nil)
	assert.Error(t, err)
}

// --- ShareWith ------------------------------------------------------------

func TestShareService_ShareWith_NoEmail(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvcWithRepository(db, stor, emailSvc)

	ownerID := uuid.New()
	fileID := int32(5)
	createdAt := time.Now()
	expiresAt := createdAt.Add(time.Hour)

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WithArgs(ownerID, int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, file_name, md5_checksum, storage_mapping\nFROM files\nWHERE owner_id = $1 AND file_name = $2")).
		WithArgs(ownerID, "doc.pdf").
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "md5_checksum", "storage_mapping"}).
			AddRow(fileID, "doc.pdf", "csum", uuid.New()))
	mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO shares (shared_by, shared_for, file_id, expires_at, sharing_token)")).
		WithArgs(
			sql.NullString{Valid: true, String: "alice@example.com"},
			sql.NullString{Valid: true, String: "bob@example.com"},
			sql.NullInt32{Valid: true, Int32: fileID},
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "shared_by", "shared_for", "sharing_token", "file_id", "created_at", "expires_at",
			"received_seen_at", "shared_by_user_id", "password_hash", "failed_attempts",
			"is_version_pinned", "pinned_version_id",
		}).AddRow(
			int32(1),
			sql.NullString{Valid: true, String: "alice@example.com"},
			sql.NullString{Valid: true, String: "bob@example.com"},
			"share-tok",
			sql.NullInt32{Valid: true, Int32: fileID},
			createdAt,
			expiresAt,
			nil,
			nil,
			nil,
			int32(0),
			false,
			nil,
		))
	mock.ExpectCommit()

	results, notifStatus, err := svc.ShareWith(
		context.Background(), "alice@example.com", ownerID, "bob@example.com",
		[]string{"doc.pdf"}, "1h", "", false, nil,
	)
	require.NoError(t, err)
	assert.Equal(t, "not_sent", notifStatus)
	require.Len(t, results, 1)
	assert.Equal(t, "doc.pdf", results[0].File)
	assert.Equal(t, "share-tok", results[0].SharingToken)
	assert.Equal(t, "https://app.example.com/embed/share-tok", results[0].EmbedLink)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShareService_ShareWith_BatchExceedsQuotaRollsBack(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvcWithRepository(db, stor, emailSvc)

	ownerID := uuid.New()
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WithArgs(ownerID, int64(3)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(true))
	mock.ExpectRollback()

	_, _, err = svc.ShareWith(
		context.Background(), "alice@example.com", ownerID, "bob@example.com",
		[]string{"one.pdf", "two.pdf", "three.pdf"}, "1h", "", false, nil,
	)
	require.ErrorIs(t, err, ErrShareQuotaExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShareService_ShareWith_PasswordPinnedVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctrl := gomock.NewController(t)
	svc := newShareTestSvcWithRepository(
		db,
		mocks.NewMockObjectStorage(ctrl),
		mocks.NewMockEmailSender(ctrl),
	)
	ownerID := uuid.New()
	const fileID int32 = 5
	versionID := uuid.New()
	now := time.Now()

	mock.ExpectBegin()
	mock.ExpectQuery("LockUserForUpdate").
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WithArgs(ownerID, int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	mock.ExpectQuery("GetFileByOwnerAndName").
		WithArgs(ownerID, "doc.pdf").
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "md5_checksum", "storage_mapping"}).
			AddRow(fileID, "doc.pdf", "logical-checksum", uuid.New()))
	mock.ExpectQuery("GetPersonalFileVersion").
		WithArgs(fileID, versionID).
		WillReturnRows(fileVersionSQLRows(versionID, fileID, 2, uuid.NewString(), 20, "retained-checksum", false, now))
	mock.ExpectQuery("InsertPinnedShareWithPassword").
		WithArgs(
			sql.NullString{String: "alice@example.com", Valid: true},
			sql.NullString{String: "bob@example.com", Valid: true},
			sql.NullInt32{Int32: fileID, Valid: true},
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			sqlmock.AnyArg(),
			uuid.NullUUID{UUID: versionID, Valid: true},
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "shared_by", "shared_for", "sharing_token", "file_id", "created_at", "expires_at",
			"received_seen_at", "shared_by_user_id", "password_hash", "failed_attempts",
			"is_version_pinned", "pinned_version_id",
		}).AddRow(
			int32(1), sql.NullString{String: "alice@example.com", Valid: true},
			sql.NullString{String: "bob@example.com", Valid: true}, "pinned-token",
			sql.NullInt32{Int32: fileID, Valid: true}, now, now.Add(time.Hour),
			nil, nil, sql.NullString{String: "hash", Valid: true}, int32(0), true, versionID,
		))
	mock.ExpectCommit()

	results, status, err := svc.ShareWith(
		context.Background(), "alice@example.com", ownerID, "bob@example.com",
		[]string{"doc.pdf"}, "1h", "secret", false, &versionID,
	)
	require.NoError(t, err)
	assert.Equal(t, "not_sent", status)
	require.Len(t, results, 1)
	assert.Equal(t, "retained-checksum", results[0].Checksum)
	assert.Equal(t, versionID.String(), results[0].PinnedVersionID)
	assert.Equal(t, int32(2), results[0].PinnedVersionNumber)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShareService_ShareWith_InsertFailureRollsBack(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	ctrl := gomock.NewController(t)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvcWithRepository(db, stor, emailSvc)

	ownerID := uuid.New()
	fileID := int32(5)
	insertErr := errors.New("insert failed")

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM users WHERE id = $1 FOR UPDATE")).
		WithArgs(ownerID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(ownerID))
	mock.ExpectQuery("CheckShareQuotaIncoming").
		WithArgs(ownerID, int64(1)).
		WillReturnRows(sqlmock.NewRows([]string{"shares_exceeded"}).AddRow(false))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, file_name, md5_checksum, storage_mapping\nFROM files\nWHERE owner_id = $1 AND file_name = $2")).
		WithArgs(ownerID, "doc.pdf").
		WillReturnRows(sqlmock.NewRows([]string{"id", "file_name", "md5_checksum", "storage_mapping"}).
			AddRow(fileID, "doc.pdf", "csum", uuid.New()))
	mock.ExpectQuery(regexp.QuoteMeta("INSERT INTO shares (shared_by, shared_for, file_id, expires_at, sharing_token)")).
		WillReturnError(insertErr)
	mock.ExpectRollback()

	_, _, err = svc.ShareWith(
		context.Background(), "alice@example.com", ownerID, "bob@example.com",
		[]string{"doc.pdf"}, "1h", "", false, nil,
	)
	require.ErrorIs(t, err, insertErr)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestShareService_ShareWith_PasswordTooLong(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	tooLongPw := string(make([]byte, maxPasswordBytes+1))
	_, _, err := svc.ShareWith(
		context.Background(), "alice@example.com", uuid.New(), "bob@example.com",
		[]string{"file.txt"}, "1h", tooLongPw, false, nil,
	)
	assert.ErrorIs(t, err, ErrPasswordTooLong)
}

func TestShareService_ShareWith_InvalidDuration(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	_, _, err := svc.ShareWith(
		context.Background(), "alice@example.com", uuid.New(), "bob@example.com",
		[]string{"file.txt"}, "bad-duration", "", false, nil,
	)
	assert.Error(t, err)
}

// --- RevokeShare ----------------------------------------------------------

func TestShareService_RevokeShare_HappyPath(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().DeleteShareByToken(gomock.Any(), sqlc.DeleteShareByTokenParams{
		SharingToken: "revoke-tok",
		SharedBy:     sql.NullString{Valid: true, String: "owner@example.com"},
	}).Return(int64(1), nil)

	err := svc.RevokeShare(context.Background(), "revoke-tok", "owner@example.com")
	assert.NoError(t, err)
}

func TestShareService_RevokeShare_NotOwner(t *testing.T) {
	ctrl := gomock.NewController(t)
	q := mocks.NewMockQuerier(ctrl)
	stor := mocks.NewMockObjectStorage(ctrl)
	emailSvc := mocks.NewMockEmailSender(ctrl)
	svc := newShareTestSvc(q, stor, emailSvc)

	q.EXPECT().DeleteShareByToken(gomock.Any(), gomock.Any()).Return(int64(0), nil)

	err := svc.RevokeShare(context.Background(), "tok", "notowner@example.com")
	assert.ErrorIs(t, err, ErrShareNotFound)
}

package runtime

import (
	"fmt"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/tscrond/fluxsend-backend/internal/cdn"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/config"
	mailtypes "github.com/tscrond/fluxsend-backend/internal/mailservice/types"
	appmetrics "github.com/tscrond/fluxsend-backend/internal/metrics"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/service"
	"go.uber.org/zap"
)

type baseRuntime struct {
	Repository             repo.Repository
	BucketHandler          storagetypes.ObjectStorage
	CloudFrontSigner       *cdn.CloudFrontURLSigner
	ProxyDownloads         bool
	EmailSender            mailtypes.EmailSender
	HTMLSanitizationPolicy *bluemonday.Policy
	FileService            service.FileService
	FileVersionService     service.FileVersionService
	VersionOperations      service.VersionOperationHistoryService
	ShareService           service.ShareService
	UserService            service.UserService
	WorkspaceService       service.WorkspaceService
	WorkspaceFileService   service.WorkspaceFileService
	WorkspaceShareService  service.WorkspaceShareService
	SendMeService          service.SendMeService
	WorkspaceRetention     service.WorkspaceRetentionService
	FileRetention          service.FileRetentionService
	VersionRetention       *service.VersionRetentionService
	ApiKeyService          service.APIKeyService
	PasswordAuthService    service.PasswordAuthService
	AdminService           service.AdminService
	Metrics                *appmetrics.Metrics
}

func (rt *baseRuntime) Close(log *zap.SugaredLogger) {
	if rt == nil {
		return
	}
	if rt.Metrics != nil {
		rt.Metrics.Close()
	}
	if rt.BucketHandler != nil {
		if err := rt.BucketHandler.Close(); err != nil {
			log.Warnw("failed to close bucket handler", "error", err)
		}
	}
	if rt.Repository != nil {
		if err := rt.Repository.Close(); err != nil {
			log.Warnw("failed to close repository", "error", err)
		}
	}
}

func BuildBaseRuntime(log *zap.SugaredLogger, baseConfig *config.BaseRuntimeConfig, metrics *appmetrics.Metrics) (*baseRuntime, error) {
	if metrics == nil {
		metrics = appmetrics.NewDisabled()
	}

	log.Infof("backend endpoint: %s\n frontend endpoint: %s", baseConfig.BackendEndpoint, baseConfig.FrontendEndpoint)

	repository, err := InitRepository(baseConfig.DB.ConnString(), metrics)
	if err != nil {
		return nil, fmt.Errorf("failed to init repository: %w", err)
	}

	storageProvider := baseConfig.Storage.Provider
	log.Infof("selected storage provider: %s", storageProvider)

	enableCloudFrontDownloads := baseConfig.CloudFront.EnableDownloads

	bucketHandler, err := InitObjectStorage(log, baseConfig.BackendEndpoint, baseConfig.Storage)
	if err != nil {
		repository.Close()
		return nil, fmt.Errorf("failed to init object storage: %w", err)
	}
	bucketHandler = metrics.WrapObjectStorage(storageProvider, bucketHandler)

	var cloudFrontSigner *cdn.CloudFrontURLSigner
	if enableCloudFrontDownloads {
		if storageProvider != "s3" {
			bucketHandler.Close()
			repository.Close()
			return nil, fmt.Errorf("ENABLE_CLOUDFRONT_DOWNLOADS requires STORAGE_PROVIDER=s3")
		}

		cloudFrontSigner, err = cdn.NewCloudFrontURLSigner(
			bucketHandler.GetBucketBaseName(),
			baseConfig.CloudFront.Domain,
			baseConfig.CloudFront.KeyPairID,
			baseConfig.CloudFront.PrivateKeyPath,
		)
		if err != nil {
			bucketHandler.Close()
			repository.Close()
			return nil, fmt.Errorf("failed to init CloudFront signer: %w", err)
		}

		log.Info("CloudFront download signing enabled")
	} else {
		log.Info("CloudFront download signing disabled; using storage signed URLs")
	}

	// Self-hosted MinIO is only reachable on the internal Docker network. Unless
	// a public download endpoint (or CloudFront) is configured, presigned URLs
	// would point at minio:9000 and be unusable for end users, so stream
	// downloads through the backend instead of redirecting.
	proxyDownloads := storageProvider == "minio" &&
		strings.TrimSpace(baseConfig.Storage.MinioPublicEndpoint) == "" &&
		!enableCloudFrontDownloads
	if proxyDownloads {
		log.Info("minio has no public endpoint; downloads will be proxied through the backend")
	}

	htmlSanitizationPolicy := bluemonday.UGCPolicy()

	emailSender, err := InitMailSender(baseConfig.Mail.Provider, baseConfig.Mail)
	if err != nil {
		bucketHandler.Close()
		repository.Close()
		return nil, fmt.Errorf("failed to init mail sender: %w", err)
	}
	emailSender = metrics.WrapEmailSender(baseConfig.Mail.Provider, emailSender)

	operationRecorder := service.NewVersionOperationRecorder(repository.Queries())
	fileSvc := service.NewFileServiceWithVersionOperations(log, repository.Queries(), bucketHandler, htmlSanitizationPolicy, repository, operationRecorder)
	fileVersionSvc := service.NewFileVersionServiceWithVersionOperations(log, repository.Queries(), bucketHandler, repository, operationRecorder)
	shareSvc := service.NewShareService(log, repository.Queries(), repository, bucketHandler, cloudFrontSigner, emailSender, baseConfig.BackendEndpoint, baseConfig.FrontendEndpoint, baseConfig.MailFrom)
	userSvc := service.NewUserService(log, repository.Queries(), bucketHandler)
	workspaceSvc := service.NewWorkspaceService(log, repository.Queries(), repository, bucketHandler)
	workspaceFileSvc := service.NewWorkspaceFileServiceWithVersionOperations(log, repository.Queries(), bucketHandler, repository, operationRecorder)
	workspaceShareSvc := service.NewWorkspaceShareService(
		log,
		repository.Queries(),
		repository,
		bucketHandler,
		cloudFrontSigner,
		baseConfig.BackendEndpoint,
		baseConfig.FrontendEndpoint,
		operationRecorder,
	)
	sendMeSvc := service.NewSendMeService(
		log,
		repository.Queries(),
		repository,
		bucketHandler,
		baseConfig.BackendEndpoint,
		baseConfig.FrontendEndpoint,
		operationRecorder,
	)
	workspaceRetentionSvc := service.NewWorkspaceRetentionService(log, repository.Queries(), repository)
	fileRetentionSvc := service.NewFileRetentionService(log, repository.Queries(), repository)
	versionOperationsSvc := service.NewVersionOperationHistoryService(log, repository.Queries())
	versionRetentionSvc := service.NewVersionRetentionService(
		log,
		repository.Queries(),
		repository,
		bucketHandler,
		service.VersionRetentionOptions{
			Interval:   baseConfig.VersionRetention.Interval,
			BatchSize:  baseConfig.VersionRetention.BatchSize,
			MaxBytes:   baseConfig.VersionRetention.MaxBytes,
			RetryDelay: baseConfig.VersionRetention.RetryDelay,
			Observer:   metrics,
		},
	)
	apiKeySvc := service.NewAPIKeyService(log, repository)
	passwordAuthSvc := service.NewPasswordAuthService(log, emailSender, repository.Queries(), repository, baseConfig.MailFrom)
	adminSvc := service.NewAdminService(log, repository, bucketHandler)
	metrics.AttachDatabase(repository.DB(), repository.Queries())

	return &baseRuntime{
		Repository:             repository,
		BucketHandler:          bucketHandler,
		CloudFrontSigner:       cloudFrontSigner,
		ProxyDownloads:         proxyDownloads,
		EmailSender:            emailSender,
		HTMLSanitizationPolicy: htmlSanitizationPolicy,
		FileService:            fileSvc,
		FileVersionService:     fileVersionSvc,
		VersionOperations:      versionOperationsSvc,
		ShareService:           shareSvc,
		UserService:            userSvc,
		WorkspaceService:       workspaceSvc,
		WorkspaceFileService:   workspaceFileSvc,
		WorkspaceShareService:  workspaceShareSvc,
		SendMeService:          sendMeSvc,
		WorkspaceRetention:     workspaceRetentionSvc,
		FileRetention:          fileRetentionSvc,
		VersionRetention:       versionRetentionSvc,
		ApiKeyService:          apiKeySvc,
		PasswordAuthService:    passwordAuthSvc,
		AdminService:           adminSvc,
		Metrics:                metrics,
	}, nil
}

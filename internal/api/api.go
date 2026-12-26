package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/rs/cors"
	"github.com/tscrond/fluxsend-backend/internal/auth"
	"github.com/tscrond/fluxsend-backend/internal/cdn"
	storagetypes "github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/config"
	mailtypes "github.com/tscrond/fluxsend-backend/internal/mailservice/types"
	appmetrics "github.com/tscrond/fluxsend-backend/internal/metrics"
	"github.com/tscrond/fluxsend-backend/internal/middleware"
	"github.com/tscrond/fluxsend-backend/internal/repo"
	"github.com/tscrond/fluxsend-backend/internal/service"
	"github.com/tscrond/fluxsend-backend/internal/tokencrypto"
	"go.uber.org/zap"
)

type CoreHandlers struct {
	log              *zap.SugaredLogger
	backendConfig    config.BackendConfig
	bucketHandler    storagetypes.ObjectStorage
	cloudFrontSigner *cdn.CloudFrontURLSigner
	// proxyDownloads streams objects through the backend instead of redirecting
	// to a presigned URL. Used when the storage endpoint is only reachable on
	// the internal network (e.g. minio:9000 with no public endpoint configured).
	proxyDownloads bool
	emailSender    mailtypes.EmailSender
	metrics        *appmetrics.Metrics
	repository     repo.Repository

	files            service.FileService
	versions         service.FileVersionService
	operationHistory service.VersionOperationHistoryService
	shares           service.ShareService
	users            service.UserService
	workspaces       service.WorkspaceService
	workspaceFiles   service.WorkspaceFileService
	workspaceShares  service.WorkspaceShareService
	sendMe           service.SendMeService
	retention        service.WorkspaceRetentionService
	fileRetention    service.FileRetentionService
	apiKeys          service.APIKeyService
	passwordAuth     service.PasswordAuthService
}

type APIServer struct {
	*CoreHandlers
	authProviders  map[string]auth.AuthProvider
	tokenEncryptor *tokencrypto.Encryptor
}

type routeMiddleware func(http.Handler) http.Handler

type CoreHandlersDependencies struct {
	Log                *zap.SugaredLogger
	EmailSender        mailtypes.EmailSender
	BucketHandler      storagetypes.ObjectStorage
	CloudFrontSigner   *cdn.CloudFrontURLSigner
	ProxyDownloads     bool
	Metrics            *appmetrics.Metrics
	Repository         repo.Repository
	Files              service.FileService
	Versions           service.FileVersionService
	VersionOperations  service.VersionOperationHistoryService
	Shares             service.ShareService
	Users              service.UserService
	Workspaces         service.WorkspaceService
	WorkspaceFiles     service.WorkspaceFileService
	WorkspaceShares    service.WorkspaceShareService
	SendMe             service.SendMeService
	WorkspaceRetention service.WorkspaceRetentionService
	FileRetention      service.FileRetentionService
	ApiKeys            service.APIKeyService
	PasswordAuth       service.PasswordAuthService
}

type APIServerDependencies struct {
	CoreHandlersDependencies
	AuthProviders  map[string]auth.AuthProvider
	TokenEncryptor *tokencrypto.Encryptor
}

func NewCoreHandlers(backendConfig config.BackendConfig, deps CoreHandlersDependencies) *CoreHandlers {
	metrics := deps.Metrics
	if metrics == nil {
		metrics = appmetrics.NewDisabled()
	}

	return &CoreHandlers{
		log:              deps.Log,
		backendConfig:    backendConfig,
		bucketHandler:    deps.BucketHandler,
		cloudFrontSigner: deps.CloudFrontSigner,
		proxyDownloads:   deps.ProxyDownloads,
		emailSender:      deps.EmailSender,
		metrics:          metrics,
		repository:       deps.Repository,
		files:            deps.Files,
		versions:         deps.Versions,
		operationHistory: deps.VersionOperations,
		shares:           deps.Shares,
		users:            deps.Users,
		workspaces:       deps.Workspaces,
		workspaceFiles:   deps.WorkspaceFiles,
		workspaceShares:  deps.WorkspaceShares,
		sendMe:           deps.SendMe,
		retention:        deps.WorkspaceRetention,
		fileRetention:    deps.FileRetention,
		apiKeys:          deps.ApiKeys,
		passwordAuth:     deps.PasswordAuth,
	}
}

func applyRouteMiddleware(handler http.HandlerFunc, middlewares ...routeMiddleware) http.Handler {
	var wrapped http.Handler = handler
	for i := len(middlewares) - 1; i >= 0; i-- {
		if middlewares[i] != nil {
			wrapped = middlewares[i](wrapped)
		}
	}
	return wrapped
}

func (s *CoreHandlers) registerFileRoutes(r chi.Router, protected routeMiddleware) {
	r.Handle("/files/upload", applyRouteMiddleware(s.uploadHandler, protected, s.ensureUploadBucket))
	r.Handle("/files/uploads", applyRouteMiddleware(s.uploadInitHandler, protected, s.ensureUploadBucket))
	r.Handle("/files/uploads/{upload_id}", applyRouteMiddleware(s.abortUploadHandler, protected))
	r.Handle("/files/uploads/{upload_id}/parts/{part_id}", applyRouteMiddleware(s.uploadPartHandler, protected))
	r.Handle("/files/uploads/{upload_id}/complete", applyRouteMiddleware(s.completeUploadHandler, protected))
	r.Handle("/files/share", applyRouteMiddleware(s.shareWith, protected))
	r.Handle("/files/tree", applyRouteMiddleware(s.getFilesTree, protected))
	r.Handle("/files/move", applyRouteMiddleware(s.moveFile, protected))
	r.Handle("/files/{file_id}/versions", applyRouteMiddleware(s.listPersonalFileVersions, protected))
	r.Handle("/files/{file_id}/version-operations", applyRouteMiddleware(s.listPersonalVersionOperations, protected))
	r.Method(http.MethodGet, "/files/{file_id}/retention", applyRouteMiddleware(s.getPersonalFileRetention, protected))
	r.Method(http.MethodPatch, "/files/{file_id}/retention", applyRouteMiddleware(s.updatePersonalFileRetention, protected))
	r.Method(http.MethodGet, "/files/{file_id}/versions/{version_id}", applyRouteMiddleware(s.getPersonalFileVersion, protected))
	r.Method(http.MethodPatch, "/files/{file_id}/versions/{version_id}", applyRouteMiddleware(s.updatePersonalFileVersionComment, protected))
	r.Method(http.MethodDelete, "/files/{file_id}/versions/{version_id}", applyRouteMiddleware(s.deletePersonalFileVersion, protected))
	r.Handle("/files/{file_id}/versions/{version_id}/download", applyRouteMiddleware(s.downloadPersonalFileVersion, protected))
	r.Handle("/files/{file_id}/versions/{version_id}/restore", applyRouteMiddleware(s.restorePersonalFileVersion, protected))

	r.Handle("/files/received", applyRouteMiddleware(s.getDataSharedForUser, protected))
	r.Handle("/files/received/unseen_count", applyRouteMiddleware(s.getUnseenReceivedCount, protected))
	r.Handle("/files/received/mark_seen", applyRouteMiddleware(s.markReceivedSeen, protected))
	r.Handle("/files/shared_by_user", applyRouteMiddleware(s.getDataSharedByUser, protected))
	r.Handle("/files/quick_share", applyRouteMiddleware(s.quickShare, protected))
	r.Handle("/files/delete", applyRouteMiddleware(s.deleteFile, protected))
	r.Handle("/files/delete/batch", applyRouteMiddleware(s.deleteFilesBatch, protected))
	r.Handle("/files/{checksum}/note", applyRouteMiddleware(s.fileNotesHandler, protected))

	r.Handle("/folders", applyRouteMiddleware(s.foldersHandler, protected))
	r.Handle("/folders/move", applyRouteMiddleware(s.moveFolder, protected))
}

func (s *CoreHandlers) registerWorkspaceRoutes(r chi.Router, protected routeMiddleware) {
	r.Handle("/workspaces/create", applyRouteMiddleware(s.createWorkspace, protected))
	r.Handle("/workspaces/list", applyRouteMiddleware(s.listWorkspaces, protected))
	r.Handle("/workspaces/members", applyRouteMiddleware(s.getWorkspaceMembers, protected))
	r.Handle("/workspaces/members/remove", applyRouteMiddleware(s.removeWorkspaceMember, protected))
	r.Handle("/workspaces/invites", applyRouteMiddleware(s.getWorkspaceInvites, protected))
	r.Handle("/workspaces/invites/mine", applyRouteMiddleware(s.getMyWorkspaceInvites, protected))
	r.Handle("/workspaces/invites/create", applyRouteMiddleware(s.createWorkspaceInvite, protected))
	r.Handle("/workspaces/invites/accept", applyRouteMiddleware(s.acceptWorkspaceInvite, protected))
	r.Handle("/workspaces/invites/reject", applyRouteMiddleware(s.rejectWorkspaceInvite, protected))
	r.Handle("/workspaces/invites/delete", applyRouteMiddleware(s.deleteWorkspaceInvite, protected))
	r.Handle("/workspaces/delete", applyRouteMiddleware(s.deleteWorkspace, protected))
	r.Handle("/workspaces/rename", applyRouteMiddleware(s.renameWorkspace, protected))
	r.Handle("/workspaces/members/role", applyRouteMiddleware(s.changeMemberRole, protected))
	r.Handle("/workspaces/members/share-permission", applyRouteMiddleware(s.changeMemberSharePermission, protected))

	r.Handle("/workspaces/{workspace_id}/files/tree", applyRouteMiddleware(s.getWorkspaceFilesTree, protected))
	r.Handle("/workspaces/{workspace_id}/files/upload", applyRouteMiddleware(s.uploadWorkspaceFile, protected, s.ensureUploadBucket))
	r.Handle("/workspaces/{workspace_id}/files/uploads", applyRouteMiddleware(s.initWorkspaceUploadHandler, protected, s.ensureUploadBucket))
	r.Handle("/workspaces/{workspace_id}/files/uploads/{upload_id}", applyRouteMiddleware(s.abortWorkspaceUploadHandler, protected))
	r.Handle("/workspaces/{workspace_id}/files/uploads/{upload_id}/parts/{part_id}", applyRouteMiddleware(s.uploadWorkspacePartHandler, protected))
	r.Handle("/workspaces/{workspace_id}/files/uploads/{upload_id}/complete", applyRouteMiddleware(s.completeWorkspaceUploadHandler, protected))
	r.Handle("/workspaces/{workspace_id}/files/mkdir", applyRouteMiddleware(s.mkdirWorkspace, protected))
	r.Handle("/workspaces/{workspace_id}/files/delete", applyRouteMiddleware(s.deleteWorkspaceFile, protected))
	r.Handle("/workspaces/{workspace_id}/files/folder/delete", applyRouteMiddleware(s.deleteWorkspaceFolder, protected))
	r.Handle("/workspaces/{workspace_id}/files/move", applyRouteMiddleware(s.moveWorkspaceFile, protected))
	r.Handle("/workspaces/{workspace_id}/files/folder/move", applyRouteMiddleware(s.moveWorkspaceFolder, protected))
	r.Handle("/workspaces/{workspace_id}/files/download", applyRouteMiddleware(s.downloadWorkspaceFile, protected))
	r.Handle("/workspaces/{workspace_id}/files/{file_id}/versions", applyRouteMiddleware(s.listWorkspaceFileVersions, protected))
	r.Handle("/workspaces/{workspace_id}/files/{file_id}/version-operations", applyRouteMiddleware(s.listWorkspaceVersionOperations, protected))
	r.Method(http.MethodGet, "/workspaces/{workspace_id}/files/{file_id}/retention", applyRouteMiddleware(s.getWorkspaceFileRetention, protected))
	r.Method(http.MethodPatch, "/workspaces/{workspace_id}/files/{file_id}/retention", applyRouteMiddleware(s.updateWorkspaceFileRetention, protected))
	r.Method(http.MethodGet, "/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}", applyRouteMiddleware(s.getWorkspaceFileVersion, protected))
	r.Method(http.MethodPatch, "/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}", applyRouteMiddleware(s.updateWorkspaceFileVersionComment, protected))
	r.Method(http.MethodDelete, "/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}", applyRouteMiddleware(s.deleteWorkspaceFileVersion, protected))
	r.Handle("/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}/download", applyRouteMiddleware(s.downloadWorkspaceFileVersion, protected))
	r.Handle("/workspaces/{workspace_id}/files/{file_id}/versions/{version_id}/restore", applyRouteMiddleware(s.restoreWorkspaceFileVersion, protected))
	r.Handle("/workspaces/{workspace_id}/files/{file_id}/shares", applyRouteMiddleware(s.createWorkspaceShare, protected))
	r.Handle("/workspaces/{workspace_id}/shares", applyRouteMiddleware(s.listWorkspaceShares, protected))
	r.Handle("/workspaces/{workspace_id}/shares/{share_id}/revoke", applyRouteMiddleware(s.revokeWorkspaceShare, protected))
	r.Method(http.MethodPost, "/workspaces/{workspace_id}/send-me-links", applyRouteMiddleware(s.createSendMeLink, protected))
	r.Method(http.MethodGet, "/workspaces/{workspace_id}/send-me-links", applyRouteMiddleware(s.listSendMeLinks, protected))
	r.Method(http.MethodPost, "/workspaces/{workspace_id}/send-me-links/{link_id}/revoke", applyRouteMiddleware(s.revokeSendMeLink, protected))
	r.Method(http.MethodGet, "/workspaces/{workspace_id}/send-me-links/{link_id}/uploads", applyRouteMiddleware(s.listSendMeLinkUploads, protected))
	r.Method(http.MethodPost, "/send-me-links", applyRouteMiddleware(s.createPersonalSendMeLink, protected))
	r.Method(http.MethodGet, "/send-me-links", applyRouteMiddleware(s.listPersonalSendMeLinks, protected))
	r.Method(http.MethodPost, "/send-me-links/{link_id}/revoke", applyRouteMiddleware(s.revokePersonalSendMeLink, protected))
	r.Method(http.MethodGet, "/send-me-links/{link_id}/uploads", applyRouteMiddleware(s.listPersonalSendMeLinkUploads, protected))
	r.Handle("/workspaces/{workspace_id}/quota", applyRouteMiddleware(s.getWorkspaceQuota, protected))
	r.Method(http.MethodGet, "/workspaces/{workspace_id}/retention", applyRouteMiddleware(s.getWorkspaceRetention, protected))
	r.Method(http.MethodPatch, "/workspaces/{workspace_id}/retention", applyRouteMiddleware(s.updateWorkspaceRetention, protected))
}

func (s *CoreHandlers) registerSharingRoutes(r chi.Router, protected routeMiddleware) {
	r.Handle("/d/private/{token}", applyRouteMiddleware(s.downloadThroughProxyPersonal, protected))
	r.Handle("/d/{token}", applyRouteMiddleware(s.downloadThroughProxy, nil))
	r.Handle("/share/info/{token}", applyRouteMiddleware(s.publicShareInfo, nil))
	r.Handle("/share/resolve/{token}", applyRouteMiddleware(s.resolvePublicShare, nil))
	r.Handle("/share/revoke/{token}", applyRouteMiddleware(s.revokeShare, protected))
	r.Handle("/workspace-d/{token}", applyRouteMiddleware(s.downloadThroughProxyWorkspace, nil))
	r.Handle("/workspace-d/private/{token}", applyRouteMiddleware(s.downloadThroughProxyWorkspaceTargeted, protected))
	r.Handle("/workspace-shares/info/{token}", applyRouteMiddleware(s.publicWorkspaceShareInfo, nil))
	r.Handle("/workspace-shares/resolve/{token}", applyRouteMiddleware(s.resolvePublicWorkspaceShare, nil))
	r.Handle("/workspace-shares/targeted/info/{token}", applyRouteMiddleware(s.targetedWorkspaceShareInfo, protected))
	r.Handle("/workspace-shares/targeted/resolve/{token}", applyRouteMiddleware(s.resolveTargetedWorkspaceShare, protected))
	r.Method(http.MethodGet, "/embed/{token}", applyRouteMiddleware(s.publicEmbedPage, nil))
	r.Method(http.MethodHead, "/embed/{token}", applyRouteMiddleware(s.publicEmbedPage, nil))
	r.Method(http.MethodGet, "/send-me/info/{token}", applyRouteMiddleware(s.publicSendMeInfo, nil))
	r.Method(http.MethodPost, "/send-me/{token}/uploads", applyRouteMiddleware(s.publicSendMeUploadInit, nil))
	r.Handle("/send-me/{token}/uploads/{upload_id}/parts/{part_id}", applyRouteMiddleware(s.publicSendMeUploadPart, nil))
	r.Method(http.MethodPost, "/send-me/{token}/uploads/{upload_id}/complete", applyRouteMiddleware(s.publicSendMeCompleteUpload, nil))
	r.Method(http.MethodDelete, "/send-me/{token}/uploads/{upload_id}", applyRouteMiddleware(s.publicSendMeAbortUpload, nil))
}

func (s *CoreHandlers) registerUserRoutes(r chi.Router, protected routeMiddleware) {
	r.Handle("/user/data", applyRouteMiddleware(s.getUserData, protected))
	r.Handle("/user/identities", applyRouteMiddleware(s.getUserIdentities, protected))
	r.Handle("/user/bucket", applyRouteMiddleware(s.getUserBucketData, protected))
	r.Handle("/user/private/download_token", applyRouteMiddleware(s.getUserPrivateFileByName, protected))
	r.Handle("/user/account/delete", applyRouteMiddleware(s.deleteAccount, protected))
	r.Handle("/user/stats", applyRouteMiddleware(s.getUserStats, protected))
}

func (s *CoreHandlers) registerAPIKeyRoutes(r chi.Router, protected routeMiddleware) {
	r.Handle("/api_keys/{workspace_id}/create", applyRouteMiddleware(s.createWorkspaceAPIKey, protected))
	r.Handle("/api_keys/{workspace_id}/list", applyRouteMiddleware(s.listWorkspaceAPIKeys, protected))
	r.Handle("/api_keys/{workspace_id}/delete", applyRouteMiddleware(s.deleteWorkspaceAPIKey, protected))
	r.Handle("/api_keys/private/create", applyRouteMiddleware(s.createPrivateAPIKey, protected))
	r.Handle("/api_keys/private/list", applyRouteMiddleware(s.listPrivateAPIKeys, protected))
	r.Handle("/api_keys/private/delete", applyRouteMiddleware(s.deletePrivateAPIKey, protected))
}

func NewAPIServer(backendConfig config.BackendConfig, deps APIServerDependencies) *APIServer {
	return &APIServer{
		CoreHandlers:   NewCoreHandlers(backendConfig, deps.CoreHandlersDependencies),
		authProviders:  deps.AuthProviders,
		tokenEncryptor: deps.TokenEncryptor,
	}
}

func (s *APIServer) Handler() http.Handler {

	r := chi.NewRouter()
	r.Use(middleware.RequestLogger(s.log), middleware.TrustedProxyClientIP(s.backendConfig.TrustedProxyCIDRs), s.metrics.HTTPMiddleware())

	c := cors.New(cors.Options{
		AllowedOrigins:   []string{s.backendConfig.FrontendEndpoint},
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Content-Type", "Authorization"},
		AllowCredentials: true,
	})

	r.Use(c.Handler)

	// The in-flight gauge needs the matched route pattern, so it is applied to
	// the endpoint handler chain instead of as a root middleware.
	metered := r.With(s.metrics.HTTPInFlightMiddleware())
	s.registerAuthRoutes(metered)
	s.registerFileRoutes(metered, s.authMiddleware)
	s.registerWorkspaceRoutes(metered, s.authMiddleware)
	s.registerSharingRoutes(metered, s.authMiddleware)
	s.registerUserRoutes(metered, s.authMiddleware)
	s.registerAPIKeyRoutes(metered, s.authMiddleware)

	return r
}

func (s *APIServer) Start() {
	s.log.Infof("listening on %s", s.backendConfig.ListenPort)
	http.ListenAndServe("0.0.0.0"+s.backendConfig.ListenPort, s.Handler())
}

func (s *APIServer) registerAuthRoutes(r chi.Router) {
	// auth
	if s.authProviders["google"] != nil {
		r.With(middleware.WithOAuthProvider("google")).Handle("/auth/google/login", http.HandlerFunc(s.oauthLoginHandler))
		r.With(middleware.WithOAuthProvider("google")).Handle("/auth/google/callback", http.HandlerFunc(s.authCallbackHandler))
	} else {
		r.Handle("/auth/google/login", http.HandlerFunc(s.authNotEnabledHandler))
		r.Handle("/auth/google/callback", http.HandlerFunc(s.authCallbackNotEnabledHandler))
	}
	if s.authProviders["github"] != nil {
		r.With(middleware.WithOAuthProvider("github")).Handle("/auth/github/login", http.HandlerFunc(s.oauthLoginHandler))
		r.With(middleware.WithOAuthProvider("github")).Handle("/auth/github/callback", http.HandlerFunc(s.authCallbackHandler))
	} else {
		r.Handle("/auth/github/login", http.HandlerFunc(s.authNotEnabledHandler))
		r.Handle("/auth/github/callback", http.HandlerFunc(s.authCallbackNotEnabledHandler))
	}
	if s.authProviders["password"] != nil {
		r.Handle("/auth/password/register", http.HandlerFunc(s.createRegistrationRequest))
		r.Handle("/auth/password/new/verify/{id}", http.HandlerFunc(s.verifyRegistrationRequest))
		r.Handle("/auth/password/login", http.HandlerFunc(s.passwordLoginHandler))
		r.Handle("/auth/password/reset", http.HandlerFunc(s.createPasswordResetRequestHandler))
		r.Handle("/auth/password/reset/verify/{id}", http.HandlerFunc(s.verifyPasswordResetRequestHandler))
		r.Handle("/auth/password/reset/self", s.authMiddleware(http.HandlerFunc(s.createSelfPasswordResetRequestHandler)))
		r.Handle("/auth/password/attach", s.authMiddleware(http.HandlerFunc(s.createPasswordAttachRequestHandler)))
		r.Handle("/auth/password/attach/verify/{id}", http.HandlerFunc(s.verifyPasswordAttachRequestHandler))
	} else {
		r.Handle("/auth/password/register", http.HandlerFunc(s.authNotEnabledHandler))
		r.Handle("/auth/password/login", http.HandlerFunc(s.authNotEnabledHandler))
		r.Handle("/auth/password/reset", http.HandlerFunc(s.authNotEnabledHandler))
		r.Handle("/auth/password/reset/verify/{id}", http.HandlerFunc(s.authNotEnabledHandler))
		r.Handle("/auth/password/reset/self", http.HandlerFunc(s.authNotEnabledHandler))
		r.Handle("/auth/password/attach", http.HandlerFunc(s.authNotEnabledHandler))
		r.Handle("/auth/password/attach/verify/{id}", http.HandlerFunc(s.authNotEnabledHandler))
	}

	r.Handle("/auth/is_valid", http.HandlerFunc(s.isValid))
	r.Handle("/auth/providers", http.HandlerFunc(s.authProvidersHandler))
	r.Handle("/auth/logout", http.HandlerFunc(s.logout))
}

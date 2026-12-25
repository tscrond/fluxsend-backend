package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type BaseRuntimeConfig struct {
	DB               DBConfig
	BackendEndpoint  string
	FrontendEndpoint string
	MailFrom         string
	Storage          StorageConfig
	Mail             MailConfig
	CloudFront       CloudFrontConfig
	VersionRetention VersionRetentionConfig
}

type VersionRetentionConfig struct {
	Enabled    bool
	Interval   time.Duration
	BatchSize  int
	MaxBytes   int64
	RetryDelay time.Duration
}

type StorageConfig struct {
	Provider                     string
	GCSBucketName                string
	GoogleApplicationCredentials string
	GoogleProjectID              string
	S3BucketName                 string
	AWSRegion                    string
	MinioBucketName              string
	MinioEndpoint                string
	MinioPublicEndpoint          string
	MinioRegion                  string
	MinioAccessKey               string
	MinioSecretKey               string
	MinioUseSSL                  bool
}

type MailConfig struct {
	Provider           string
	AWSRegion          string
	AWSAccessKeyID     string
	AWSSecretAccessKey string
	SMTPHost           string
	SMTPPort           string
	SMTPUsername       string
	SMTPPassword       string
}

type CloudFrontConfig struct {
	EnableDownloads bool
	Domain          string
	PrivateKeyPath  string
	KeyPairID       string
}

func NewBaseRuntimeConfig(v *viper.Viper) (*BaseRuntimeConfig, error) {
	dbHost, err := requiredString(v, "api.db.host")
	if err != nil {
		return nil, err
	}
	dbUser, err := requiredString(v, "api.db.user")
	if err != nil {
		return nil, err
	}
	dbPassword, err := requiredString(v, "api.db.password")
	if err != nil {
		return nil, err
	}
	dbName, err := requiredString(v, "api.db.name")
	if err != nil {
		return nil, err
	}
	backendEndpoint, err := requiredString(v, "api.backend_endpoint")
	if err != nil {
		return nil, err
	}
	frontendEndpoint, err := requiredString(v, "api.frontend_endpoint")
	if err != nil {
		return nil, err
	}
	mailFrom, err := requiredString(v, "api.mail_from")
	if err != nil {
		return nil, err
	}
	storageProvider := strings.ToLower(strings.TrimSpace(v.GetString("api.storage_provider")))
	if storageProvider == "" {
		if v.GetString("storage.aws_region") != "" ||
			v.GetString("storage.aws_access_key_id") != "" ||
			v.GetString("storage.aws_secret_access_key") != "" {
			storageProvider = "s3"
		} else if v.GetString("storage.minio_endpoint") != "" || v.GetString("storage.minio_access_key") != "" || v.GetString("storage.minio_secret_key") != "" {
			storageProvider = "minio"
		} else {
			storageProvider = "gcs"
		}
	}

	baseRuntimeConfig := &BaseRuntimeConfig{
		DB: DBConfig{
			Host:     dbHost,
			User:     dbUser,
			Password: dbPassword,
			Name:     dbName,
		},
		BackendEndpoint:  backendEndpoint,
		FrontendEndpoint: frontendEndpoint,
		MailFrom:         mailFrom,
		Storage: StorageConfig{
			Provider:                     storageProvider,
			GCSBucketName:                v.GetString("storage.gcs_bucket_name"),
			GoogleApplicationCredentials: v.GetString("storage.google_application_credentials"),
			GoogleProjectID:              v.GetString("storage.google_project_id"),
			S3BucketName:                 v.GetString("storage.s3_bucket_name"),
			AWSRegion:                    v.GetString("storage.aws_region"),
			MinioBucketName:              v.GetString("storage.minio_bucket_name"),
			MinioEndpoint:                v.GetString("storage.minio_endpoint"),
			MinioPublicEndpoint:          v.GetString("storage.minio_public_endpoint"),
			MinioRegion:                  v.GetString("storage.minio_region"),
			MinioAccessKey:               v.GetString("storage.minio_access_key"),
			MinioSecretKey:               v.GetString("storage.minio_secret_key"),
			MinioUseSSL:                  v.GetBool("storage.minio_use_ssl"),
		},
		Mail: MailConfig{
			Provider:           strings.ToLower(strings.TrimSpace(v.GetString("mail.provider"))),
			AWSRegion:          v.GetString("mail.aws_region"),
			AWSAccessKeyID:     v.GetString("mail.aws_access_key_id"),
			AWSSecretAccessKey: v.GetString("mail.aws_secret_access_key"),
			SMTPHost:           v.GetString("mail.smtp_host"),
			SMTPPort:           v.GetString("mail.smtp_port"),
			SMTPUsername:       v.GetString("mail.smtp_username"),
			SMTPPassword:       v.GetString("mail.smtp_password"),
		},
		CloudFront: CloudFrontConfig{
			EnableDownloads: v.GetBool("api.cloudfront.enable_downloads"),
			Domain:          v.GetString("api.cloudfront.domain"),
			PrivateKeyPath:  v.GetString("api.cloudfront.private_key_path"),
			KeyPairID:       v.GetString("api.cloudfront.key_pair_id"),
		},
		VersionRetention: VersionRetentionConfig{
			Enabled:    v.GetBool("api.version_retention.enabled"),
			Interval:   v.GetDuration("api.version_retention.interval"),
			BatchSize:  v.GetInt("api.version_retention.batch_size"),
			MaxBytes:   v.GetInt64("api.version_retention.max_bytes"),
			RetryDelay: v.GetDuration("api.version_retention.retry_delay"),
		},
	}
	if baseRuntimeConfig.VersionRetention.Interval <= 0 ||
		baseRuntimeConfig.VersionRetention.BatchSize <= 0 ||
		baseRuntimeConfig.VersionRetention.MaxBytes <= 0 ||
		baseRuntimeConfig.VersionRetention.RetryDelay <= 0 {
		return nil, fmt.Errorf("version retention interval, batch_size, max_bytes, and retry_delay must be positive")
	}

	if baseRuntimeConfig.Mail.Provider == "" {
		baseRuntimeConfig.Mail.Provider = "standard"
	}

	return baseRuntimeConfig, nil
}

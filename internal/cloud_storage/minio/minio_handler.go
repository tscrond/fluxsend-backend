package minio

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/mappings"
	"github.com/tscrond/fluxsend-backend/pkg"
	"go.uber.org/zap"
)

type MinioBucketHandler struct {
	log    *zap.SugaredLogger
	Client *minio.Client
	Core   *minio.Core
	// PresignClient signs download URLs against the public endpoint when one is
	// configured; it is nil when downloads must stay on the internal endpoint.
	PresignClient  *minio.Client
	UseSSL         bool
	BaseBucketName string
}

// splitEndpoint accepts both "host:port" and "http(s)://host:port" and returns
// the bare host:port together with the scheme implied by the prefix. The
// explicit ssl argument is used when the endpoint carries no scheme.
func splitEndpoint(endpoint string, ssl bool) (host string, secure bool) {
	host = strings.TrimSpace(endpoint)
	secure = ssl
	if strings.HasPrefix(host, "https://") {
		secure = true
		host = strings.TrimPrefix(host, "https://")
	} else if strings.HasPrefix(host, "http://") {
		secure = false
		host = strings.TrimPrefix(host, "http://")
	}
	return strings.TrimSuffix(host, "/"), secure
}

// defaultMinioRegion matches MinIO's own default; presigning needs a region and
// fixing it avoids a bucket-location round trip against the public endpoint.
const defaultMinioRegion = "us-east-1"

func NewMinioBucketHandler(log *zap.SugaredLogger, bucketName string, endpoint, publicEndpoint, accessKeyID, secretAccessKey, region string, useSSL bool) (types.ObjectStorage, error) {
	// Accept both "host:port" and "http(s)://host:port" endpoints; minio-go
	// expects a bare host:port and derives the scheme from the Secure flag.
	endpoint, useSSL = splitEndpoint(endpoint, useSSL)
	if endpoint == "" {
		return nil, errors.New("MINIO_ENDPOINT is empty for STORAGE_PROVIDER=minio")
	}

	creds := credentials.NewStaticV4(accessKeyID, secretAccessKey, "")
	minioClient, err := minio.NewCore(endpoint, &minio.Options{
		Creds:  creds,
		Secure: useSSL,
	})
	if err != nil {
		log.Errorf("Failed to initialize MinIO client: %v", err)
		return nil, err
	}

	handler := &MinioBucketHandler{
		log:            log,
		Client:         minioClient.Client,
		Core:           minioClient,
		UseSSL:         useSSL,
		BaseBucketName: bucketName,
	}

	if publicEndpoint = strings.TrimSpace(publicEndpoint); publicEndpoint != "" {
		// Downloads are handed to end users, so the public endpoint must be TLS.
		if !strings.HasPrefix(publicEndpoint, "https://") {
			return nil, errors.New("MINIO_PUBLIC_ENDPOINT must use https:// (public download URLs are sent to end users)")
		}
		publicHost, _ := splitEndpoint(publicEndpoint, true)
		if publicHost == "" {
			return nil, errors.New("MINIO_PUBLIC_ENDPOINT is invalid")
		}
		if region = strings.TrimSpace(region); region == "" {
			region = defaultMinioRegion
		}
		presignClient, err := minio.New(publicHost, &minio.Options{
			Creds:        creds,
			Secure:       true,
			Region:       region,
			BucketLookup: minio.BucketLookupPath,
		})
		if err != nil {
			log.Errorf("Failed to initialize MinIO public (presign) client: %v", err)
			return nil, err
		}
		handler.PresignClient = presignClient
		log.Infof("minio public download endpoint: %s", publicEndpoint)
	}

	return handler, nil
}

// s3Key builds the S3 object key with the user prefix.
func s3Key(userId, fileName string) string {
	return userId + "/" + fileName
}

// extractUserIdFromBucket parses the userId from "<baseName>-<userId>" format.
func (b *MinioBucketHandler) extractUserIdFromBucket(bucket string) string {
	return pkg.ExtractUserIdFromBucketName(b.BaseBucketName, bucket)
}

func (b *MinioBucketHandler) CreateMultipartUpload(ctx context.Context, bucket, uploadPath, contentType string) (*string, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := uploadPath
	if userId != "" {
		objectKey = s3Key(userId, uploadPath)
	}

	out, err := b.Core.NewMultipartUpload(ctx, b.BaseBucketName, objectKey, minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", types.ErrUploadFailed, err)
	}
	return &out, nil
}

func (b *MinioBucketHandler) UploadPart(ctx context.Context, bucket string, key string, uploadID string, partNumber int32, body io.Reader, size int64) (*types.UploadPartResult, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	out, err := b.Core.PutObjectPart(ctx, b.BaseBucketName, objectKey, uploadID, int(partNumber), body, size, minio.PutObjectPartOptions{})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", types.ErrUploadFailed, err)

	}
	metadata := map[string]any{}
	if etag := strings.TrimSpace(strings.Trim(out.ETag, "\"")); etag != "" {
		metadata["etag"] = etag
	}

	return &types.UploadPartResult{
		PartNumber:      partNumber,
		Size:            out.Size,
		StorageMetadata: metadata,
	}, nil
}

func (b *MinioBucketHandler) CompleteMultipartUpload(ctx context.Context, bucket string, key string, uploadID string, parts []types.CompletedPart) (*types.CompleteMultipartUploadResult, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	completedParts := make([]minio.CompletePart, 0, len(parts))
	for _, part := range parts {
		etagValue, ok := part.StorageMetadata["etag"]
		if !ok {
			return nil, fmt.Errorf("%w: missing etag for part %d", types.ErrTypeConversion, part.PartNumber)
		}

		etag, ok := etagValue.(string)
		if !ok || strings.TrimSpace(etag) == "" {
			return nil, fmt.Errorf("%w: invalid etag for part %d", types.ErrTypeConversion, part.PartNumber)
		}

		completedParts = append(completedParts, minio.CompletePart{
			PartNumber: int(part.PartNumber),
			ETag:       etag,
		})
	}

	out, err := b.Core.CompleteMultipartUpload(ctx, b.BaseBucketName, objectKey, uploadID, completedParts, minio.PutObjectOptions{})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", types.ErrUploadFailed, err)
	}

	return &types.CompleteMultipartUploadResult{
		ETag: strings.TrimSpace(strings.Trim(aws.ToString(&out.ETag), "\"")),
	}, nil
}
func (b *MinioBucketHandler) GetBucketBaseName() string {
	return b.BaseBucketName
}

func (b *MinioBucketHandler) AbortMultipartUpload(ctx context.Context, bucket string, key string, uploadID string) error {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	err := b.Core.AbortMultipartUpload(ctx, b.BaseBucketName, objectKey, uploadID)
	if err != nil {
		return fmt.Errorf("%w: %v", types.ErrUploadFailed, err)
	}
	return nil
}

func (b *MinioBucketHandler) BucketExists(ctx context.Context, fullBucketName string) (bool, error) {
	exists, err := b.Core.BucketExists(ctx, fullBucketName)
	if err != nil {
		return false, fmt.Errorf("%w: %v", errors.New("ErrBucketCheckFailed"), err)
	}
	return exists, nil
}
func (b *MinioBucketHandler) CreateBucketIfNotExists(ctx context.Context, userId string) error {
	exists, err := b.BucketExists(ctx, b.BaseBucketName)
	if err != nil {
		return err
	}
	if !exists {
		err := b.Core.MakeBucket(ctx, b.BaseBucketName, minio.MakeBucketOptions{})
		if err != nil {
			return fmt.Errorf("%w: %v", errors.New("ErrBucketCreationFailed"), err)
		}
		b.log.Infow("created bucket", "bucket", b.BaseBucketName)
	}
	return nil
}

func (b *MinioBucketHandler) GetUserBucketData(ctx context.Context, id string) (any, error) {
	prefix := id + "/"
	output := b.Client.ListObjects(ctx, b.BaseBucketName, minio.ListObjectsOptions{
		Prefix:    prefix,
		Recursive: true,
	})

	var objects []mappings.ObjectMedatata
	for obj := range output {
		key := obj.Key
		if obj.Err != nil {
			b.log.Errorw("error listing objects in bucket", "bucket", b.BaseBucketName, "error", obj.Err)
			return nil, fmt.Errorf("%s: %v", "ErrListObjectsFailed", obj.Err)
		}
		name := strings.TrimPrefix(key, prefix)

		objects = append(objects, mappings.ObjectMedatata{
			Name:        name,
			ContentType: obj.ContentType,
			Created:     obj.LastModified,
			Updated:     obj.LastModified,
			MD5:         strings.TrimSpace(strings.Trim(obj.ETag, "\"")),
			Size:        obj.Size,
			Bucket:      b.BaseBucketName,
		})
	}

	bucketData := &mappings.BucketData{
		BucketName: pkg.GetUserBucketName(b.BaseBucketName, id),
		Objects:    objects,
	}

	return bucketData, nil
}

func (b *MinioBucketHandler) GenerateSignedURL(ctx context.Context, bucket, object string, expiresAt time.Time, contentDisposition string) (string, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := object
	if userId != "" {
		objectKey = s3Key(userId, object)
	}

	reqParams := url.Values{}
	if contentDisposition != "" {
		reqParams.Set("response-content-disposition", contentDisposition)
	}

	// Sign against the public endpoint when configured so the URL is reachable
	// by end users; the internal client keeps talking to minio:9000.
	presignClient := b.Client
	if b.PresignClient != nil {
		presignClient = b.PresignClient
	}

	signedURL, err := presignClient.PresignedGetObject(ctx, b.BaseBucketName, objectKey, time.Until(expiresAt), reqParams)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errors.New("ErrGenerateSignedURLFailed"), err)
	}
	return signedURL.String(), nil
}
func (b *MinioBucketHandler) DeleteObjectFromBucket(ctx context.Context, object, bucket string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	userId := b.extractUserIdFromBucket(bucket)
	objectKey := object
	if userId != "" {
		objectKey = s3Key(userId, object)
	}

	if err := b.Client.RemoveObject(ctx, b.BaseBucketName, objectKey, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("remove %q failed: %w", objectKey, err)
	}
	b.log.Infow("deleted object from bucket", "bucket", b.BaseBucketName, "object", objectKey)
	return nil
}

func (b *MinioBucketHandler) DeleteObjectsFromBucket(ctx context.Context, objects []string, bucket string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	userId := b.extractUserIdFromBucket(bucket)
	var failed []string
	for _, object := range objects {
		objectKey := object
		if userId != "" {
			objectKey = s3Key(userId, object)
		}

		if err := b.Client.RemoveObject(ctx, b.BaseBucketName, objectKey, minio.RemoveObjectOptions{}); err != nil {
			failed = append(failed, object)
			continue
		}
		b.log.Infow("deleted object from bucket", "bucket", b.BaseBucketName, "object", objectKey)
	}
	if len(failed) > 0 {
		return failed, fmt.Errorf("failed deleting %d objects", len(failed))
	}
	return nil, nil
}

func (b *MinioBucketHandler) CopyObject(ctx context.Context, source, destination, bucket string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	userId := b.extractUserIdFromBucket(bucket)
	if userId == "" {
		return fmt.Errorf("cannot extract userId from bucket name: %s", bucket)
	}
	sourceKey := source
	destinationKey := destination
	if userId != "" {
		sourceKey = s3Key(userId, source)
		destinationKey = s3Key(userId, destination)
	}

	_, err := b.Client.CopyObject(ctx, minio.CopyDestOptions{
		Bucket: b.BaseBucketName,
		Object: destinationKey,
	}, minio.CopySrcOptions{
		Bucket: b.BaseBucketName,
		Object: sourceKey,
	})
	if err != nil {
		return fmt.Errorf("copy %q -> %q failed: %w", sourceKey, destinationKey, err)
	}
	return nil
}

func (b *MinioBucketHandler) MoveObjectInBucket(ctx context.Context, source, destination, bucket string) error {
	if err := b.CopyObject(ctx, source, destination, bucket); err != nil {
		return err
	}
	return b.DeleteObjectFromBucket(ctx, source, bucket)
}

func (b *MinioBucketHandler) DeleteBucket(ctx context.Context, bucket string) error {
	userId := b.extractUserIdFromBucket(bucket)
	if userId == "" {
		return fmt.Errorf("cannot extract userId from bucket name: %s", bucket)
	}

	return b.DeletePrefix(ctx, userId+"/")
}

func (b *MinioBucketHandler) DeletePrefix(ctx context.Context, prefix string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	uploads := b.Client.ListIncompleteUploads(ctx, b.BaseBucketName, prefix, true)
	for upload := range uploads {
		if upload.Err != nil {
			b.log.Errorw("error listing incomplete multipart uploads", "bucket", b.BaseBucketName, "error", upload.Err)
			return fmt.Errorf("listing incomplete multipart uploads for %q: %w", prefix, upload.Err)
		}
		if err := b.Core.AbortMultipartUpload(ctx, b.BaseBucketName, upload.Key, upload.UploadID); err != nil {
			b.log.Errorw("error aborting multipart upload", "object", upload.Key, "upload_id", upload.UploadID, "error", err)
			return fmt.Errorf("aborting multipart upload %q: %w", upload.UploadID, err)
		}
	}

	output := b.Client.ListObjects(ctx, b.BaseBucketName, minio.ListObjectsOptions{
		Prefix:       prefix,
		Recursive:    true,
		WithVersions: true,
	})

	var objects []minio.ObjectInfo
	for obj := range output {
		if obj.Err != nil {
			b.log.Errorw("error listing object versions in bucket", "bucket", b.BaseBucketName, "error", obj.Err)
			return fmt.Errorf("listing object versions for %q: %w", prefix, obj.Err)
		}
		objects = append(objects, obj)
	}

	for _, object := range objects {
		err := b.Client.RemoveObject(ctx, b.BaseBucketName, object.Key, minio.RemoveObjectOptions{VersionID: object.VersionID})
		if err != nil {
			b.log.Errorw("error removing object version from bucket", "bucket", b.BaseBucketName, "object", object.Key, "version_id", object.VersionID, "error", err)
			return fmt.Errorf("removing object version %q: %w", object.VersionID, err)
		}
	}

	b.log.Infow("deleted all objects for user prefix", "prefix", prefix)
	return nil
}

func (b *MinioBucketHandler) Close() error {
	if b.Client != nil {
		b.Client.CredContext().Client.CloseIdleConnections()
	}
	if b.Core != nil {
		b.Core.CredContext().Client.CloseIdleConnections()
	}
	return nil
}

func (b *MinioBucketHandler) PutObject(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string) (*types.PutObjectResult, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	hasher := md5.New()
	_, err := b.Client.PutObject(ctx, b.BaseBucketName, objectKey, io.TeeReader(r, hasher), size, minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", types.ErrStorageUnavailable, err)
	}

	return &types.PutObjectResult{
		MD5:         hex.EncodeToString(hasher.Sum(nil)),
		Size:        size,
		ContentType: contentType,
	}, nil
}

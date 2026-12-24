package s3

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/mappings"
	"github.com/tscrond/fluxsend-backend/pkg"
)

type S3BucketHandler struct {
	log            *zap.SugaredLogger
	Client         *s3.Client
	PresignClient  *s3.PresignClient
	BaseBucketName string
	Region         string
}

func NewS3BucketHandler(log *zap.SugaredLogger, bucketName, region string) (types.ObjectStorage, error) {
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(region))
	if err != nil {
		log.Errorw("error loading AWS config", "error", err)
		return nil, err
	}

	client := s3.NewFromConfig(cfg)
	presignClient := s3.NewPresignClient(client)

	return &S3BucketHandler{
		log:            log,
		Client:         client,
		PresignClient:  presignClient,
		BaseBucketName: bucketName,
		Region:         region,
	}, nil
}

// s3Key builds the S3 object key with the user prefix.
func s3Key(userId, fileName string) string {
	return userId + "/" + fileName
}

// extractUserIdFromBucket parses the userId from "<baseName>-<userId>" format.
func (b *S3BucketHandler) extractUserIdFromBucket(bucket string) string {
	return pkg.ExtractUserIdFromBucketName(b.BaseBucketName, bucket)
}

func (b *S3BucketHandler) UploadPart(ctx context.Context, bucket string, key string, uploadID string, partNumber int32, body io.Reader, size int64) (*types.UploadPartResult, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	out, err := b.Client.UploadPart(ctx, &s3.UploadPartInput{
		Bucket:        aws.String(b.BaseBucketName),
		Key:           aws.String(objectKey),
		UploadId:      aws.String(uploadID),
		PartNumber:    aws.Int32(partNumber),
		Body:          body,
		ContentLength: aws.Int64(size),
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", types.ErrUploadFailed, err)
	}

	metadata := map[string]any{}
	if etag := strings.TrimSpace(strings.Trim(aws.ToString(out.ETag), "\"")); etag != "" {
		metadata["etag"] = etag
	}

	return &types.UploadPartResult{
		PartNumber:      partNumber,
		Size:            size,
		StorageMetadata: metadata,
	}, nil
}

func (b *S3BucketHandler) AbortMultipartUpload(ctx context.Context, bucket string, key string, uploadID string) error {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	_, err := b.Client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
		Bucket:   aws.String(b.BaseBucketName),
		Key:      aws.String(objectKey),
		UploadId: aws.String(uploadID),
	})
	if err != nil {
		return fmt.Errorf("%w: %v", types.ErrUploadFailed, err)
	}

	return nil
}

func (b *S3BucketHandler) CompleteMultipartUpload(ctx context.Context, bucket string, key string, uploadID string, parts []types.CompletedPart) (*types.CompleteMultipartUploadResult, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	completedParts := make([]s3types.CompletedPart, 0, len(parts))
	for _, part := range parts {
		etagValue, ok := part.StorageMetadata["etag"]
		if !ok {
			return nil, fmt.Errorf("%w: missing etag for part %d", types.ErrTypeConversion, part.PartNumber)
		}

		etag, ok := etagValue.(string)
		if !ok || strings.TrimSpace(etag) == "" {
			return nil, fmt.Errorf("%w: invalid etag for part %d", types.ErrTypeConversion, part.PartNumber)
		}

		completedParts = append(completedParts, s3types.CompletedPart{
			ETag:       aws.String(etag),
			PartNumber: aws.Int32(part.PartNumber),
		})
	}

	out, err := b.Client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:   aws.String(b.BaseBucketName),
		Key:      aws.String(objectKey),
		UploadId: aws.String(uploadID),
		MultipartUpload: &s3types.CompletedMultipartUpload{
			Parts: completedParts,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", types.ErrUploadFailed, err)
	}

	return &types.CompleteMultipartUploadResult{
		ETag: strings.TrimSpace(strings.Trim(aws.ToString(out.ETag), "\"")),
	}, nil
}

func (b *S3BucketHandler) CreateMultipartUpload(ctx context.Context, bucket, key, contentType string) (*string, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	out, err := b.Client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket:      aws.String(b.BaseBucketName),
		Key:         aws.String(objectKey),
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return nil, fmt.Errorf("create multipart upload: %w", err)
	}

	return out.UploadId, nil
}

func (b *S3BucketHandler) PutObject(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string) (*types.PutObjectResult, error) {
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := key
	if userId != "" {
		objectKey = s3Key(userId, key)
	}

	hasher := md5.New()
	teeReader := io.TeeReader(r, hasher)

	_, err := b.Client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(b.BaseBucketName),
		Key:           aws.String(objectKey),
		Body:          teeReader,
		ContentType:   aws.String(contentType),
		ContentLength: aws.Int64(size),
	})
	if err != nil {
		logger.FromContext(ctx).Errorw("error uploading file", "error", err)
		return nil, fmt.Errorf("%w: %v", types.ErrStorageUnavailable, err)
	}

	md5Hash := hex.EncodeToString(hasher.Sum(nil))

	return &types.PutObjectResult{
		MD5:         md5Hash,
		Size:        size,
		ContentType: contentType,
	}, nil
}

func (b *S3BucketHandler) BucketExists(ctx context.Context, fullBucketName string) (bool, error) {
	_, err := b.Client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: aws.String(b.BaseBucketName),
	})
	if err != nil {
		var notFound *s3types.NotFound
		if errors.As(err, &notFound) {
			logger.FromContext(ctx).Infow("bucket does not exist", "bucket", b.BaseBucketName)
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (b *S3BucketHandler) CreateBucketIfNotExists(ctx context.Context, userId string) error {
	exists, err := b.BucketExists(ctx, b.BaseBucketName)
	if err != nil {
		logger.FromContext(ctx).Errorw("error checking for bucket", "error", err)
		return err
	}
	if !exists {
		_, err := b.Client.CreateBucket(ctx, &s3.CreateBucketInput{
			Bucket: aws.String(b.BaseBucketName),
			CreateBucketConfiguration: &s3types.CreateBucketConfiguration{
				LocationConstraint: s3types.BucketLocationConstraint(b.Region),
			},
		})
		if err != nil {
			logger.FromContext(ctx).Errorw("error creating storage bucket", "error", err)
			return err
		}
		logger.FromContext(ctx).Infow("bucket created", "bucket", b.BaseBucketName)
	}
	return nil
}

func (b *S3BucketHandler) GetUserBucketData(ctx context.Context, id string) (any, error) {
	prefix := id + "/"

	output, err := b.Client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(b.BaseBucketName),
		Prefix: aws.String(prefix),
	})
	if err != nil {
		logger.FromContext(ctx).Errorw("error listing objects", "bucket", b.BaseBucketName, "error", err)
		return nil, err
	}

	var objects []mappings.ObjectMedatata
	for _, obj := range output.Contents {
		key := aws.ToString(obj.Key)
		// strip the userId prefix for the display name
		name := strings.TrimPrefix(key, prefix)
		if name == "" {
			continue
		}

		// get detailed attrs per object
		head, err := b.Client.HeadObject(ctx, &s3.HeadObjectInput{
			Bucket: aws.String(b.BaseBucketName),
			Key:    obj.Key,
		})

		contentType := ""
		if err == nil && head.ContentType != nil {
			contentType = *head.ContentType
		}

		etag := ""
		if obj.ETag != nil {
			etag = strings.Trim(*obj.ETag, "\"")
		}

		objects = append(objects, mappings.ObjectMedatata{
			Name:        name,
			ContentType: contentType,
			Created:     safeTime(obj.LastModified),
			Updated:     safeTime(obj.LastModified),
			MD5:         etag,
			Size:        derefInt64(obj.Size),
			Bucket:      b.BaseBucketName,
		})
	}

	bucketData := &mappings.BucketData{
		BucketName:   pkg.GetUserBucketName(b.BaseBucketName, id),
		StorageClass: "STANDARD",
		TimeCreated:  time.Time{},
		Labels:       nil,
		Objects:      objects,
	}

	return bucketData, nil
}

func (b *S3BucketHandler) getUserBucketName(userInternalID string) string {
	return pkg.GetUserBucketName(b.BaseBucketName, userInternalID)
}

func (b *S3BucketHandler) GetBucketBaseName() string {
	return b.BaseBucketName
}

func (b *S3BucketHandler) GenerateSignedURL(ctx context.Context, bucket, object string, expiresAt time.Time, contentDisposition string) (string, error) {
	// bucket may be "<base>-<userId>" from DB; extract userId to build the real S3 key
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := object
	if userId != "" {
		objectKey = s3Key(userId, object)
	}

	input := &s3.GetObjectInput{
		Bucket: aws.String(b.BaseBucketName),
		Key:    aws.String(objectKey),
	}
	if contentDisposition != "" {
		input.ResponseContentDisposition = aws.String(contentDisposition)
	}

	presignResult, err := b.PresignClient.PresignGetObject(ctx, input, s3.WithPresignExpires(time.Until(expiresAt)))
	if err != nil {
		return "", fmt.Errorf("Bucket(%q).PresignGetObject: %w", b.BaseBucketName, err)
	}

	return presignResult.URL, nil
}

func (b *S3BucketHandler) DeleteObjectFromBucket(ctx context.Context, object, bucket string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// bucket is "<base>-<userId>"; extract userId to build the S3 key
	userId := b.extractUserIdFromBucket(bucket)
	objectKey := object
	if userId != "" {
		objectKey = s3Key(userId, object)
	}

	_, err := b.Client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(b.BaseBucketName),
		Key:    aws.String(objectKey),
	})
	if err != nil {
		return fmt.Errorf("Object(%q).Delete: %w", objectKey, err)
	}

	logger.FromContext(ctx).Infow("object deleted", "bucket", b.BaseBucketName, "key", objectKey)
	return nil
}

func (b *S3BucketHandler) DeleteObjectsFromBucket(ctx context.Context, objects []string, bucket string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	userId := b.extractUserIdFromBucket(bucket)
	objectKey := func(object string) string {
		if userId != "" {
			return s3Key(userId, object)
		}
		return object
	}

	var failed []string
	for start := 0; start < len(objects); start += 1000 {
		batch := objects[start:min(start+1000, len(objects))]
		ids := make([]s3types.ObjectIdentifier, 0, len(batch))
		for _, object := range batch {
			ids = append(ids, s3types.ObjectIdentifier{Key: aws.String(objectKey(object))})
		}

		out, err := b.Client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(b.BaseBucketName),
			Delete: &s3types.Delete{Objects: ids},
		})
		if err != nil {
			return append(failed, objects[start:]...), fmt.Errorf("deleting objects: %w", err)
		}
		for _, objErr := range out.Errors {
			key := strings.TrimPrefix(aws.ToString(objErr.Key), userId+"/")
			failed = append(failed, key)
		}
	}

	if len(failed) > 0 {
		return failed, fmt.Errorf("failed deleting %d objects", len(failed))
	}
	return nil, nil
}

func (b *S3BucketHandler) CopyObject(ctx context.Context, source, destination, bucket string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	userId := b.extractUserIdFromBucket(bucket)
	sourceKey := source
	destinationKey := destination
	if userId != "" {
		sourceKey = s3Key(userId, source)
		destinationKey = s3Key(userId, destination)
	}

	copySource := b.BaseBucketName + "/" + sourceKey
	_, err := b.Client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(b.BaseBucketName),
		CopySource: aws.String(copySource),
		Key:        aws.String(destinationKey),
	})
	if err != nil {
		return fmt.Errorf("copy %q -> %q failed: %w", sourceKey, destinationKey, err)
	}
	return nil
}

func (b *S3BucketHandler) MoveObjectInBucket(ctx context.Context, source, destination, bucket string) error {
	if err := b.CopyObject(ctx, source, destination, bucket); err != nil {
		return err
	}
	return b.DeleteObjectFromBucket(ctx, source, bucket)
}

func (b *S3BucketHandler) DeleteBucket(ctx context.Context, bucket string) error {
	// bucket is "<base>-<userId>"; delete all objects under the user's prefix
	userId := b.extractUserIdFromBucket(bucket)
	if userId == "" {
		return fmt.Errorf("cannot extract userId from bucket name: %s", bucket)
	}

	return b.DeletePrefix(ctx, userId+"/")
}

func (b *S3BucketHandler) DeletePrefix(ctx context.Context, prefix string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	uploadPaginator := s3.NewListMultipartUploadsPaginator(b.Client, &s3.ListMultipartUploadsInput{
		Bucket: aws.String(b.BaseBucketName),
		Prefix: aws.String(prefix),
	})

	for uploadPaginator.HasMorePages() {
		page, err := uploadPaginator.NextPage(ctx)
		if err != nil {
			logger.FromContext(ctx).Errorw("failed fetching next page of multipart uploads", "error", err)
			return fmt.Errorf("listing multipart uploads for %q: %w", prefix, err)
		}
		for _, upload := range page.Uploads {
			_, err := b.Client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{
				Bucket:   aws.String(b.BaseBucketName),
				Key:      upload.Key,
				UploadId: upload.UploadId,
			})
			if err != nil {
				logger.FromContext(ctx).Errorw("failed aborting multipart upload", "key", aws.ToString(upload.Key), "upload_id", aws.ToString(upload.UploadId), "error", err)
				return fmt.Errorf("aborting multipart upload %q: %w", aws.ToString(upload.UploadId), err)
			}
		}
	}

	versionPaginator := s3.NewListObjectVersionsPaginator(b.Client, &s3.ListObjectVersionsInput{
		Bucket: aws.String(b.BaseBucketName),
		Prefix: aws.String(prefix),
	})

	for versionPaginator.HasMorePages() {
		page, err := versionPaginator.NextPage(ctx)
		if err != nil {
			logger.FromContext(ctx).Errorw("failed fetching next page of object versions", "error", err)
			return fmt.Errorf("listing object versions for %q: %w", prefix, err)
		}
		var objectsToDelete []s3types.ObjectIdentifier
		for _, version := range page.Versions {
			objectsToDelete = append(objectsToDelete, s3types.ObjectIdentifier{
				Key:       version.Key,
				VersionId: version.VersionId,
			})
		}
		for _, marker := range page.DeleteMarkers {
			objectsToDelete = append(objectsToDelete, s3types.ObjectIdentifier{
				Key:       marker.Key,
				VersionId: marker.VersionId,
			})
		}
		if len(objectsToDelete) > 0 {
			output, err := b.Client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
				Bucket: aws.String(b.BaseBucketName),
				Delete: &s3types.Delete{
					Objects: objectsToDelete,
				},
			})
			if err != nil {
				logger.FromContext(ctx).Errorw("failed deleting objects from bucket", "error", err)
				return err
			} else if len(output.Errors) > 0 {
				logger.FromContext(ctx).Errorw("failed deleting some objects from bucket", "errors", output.Errors)
				return fmt.Errorf("failed deleting %d objects: %v", len(output.Errors), output.Errors)
			}
		}
	}

	logger.FromContext(ctx).Infow("deleted all objects for user prefix", "prefix", prefix)
	return nil
}

func (b *S3BucketHandler) Close() error {
	return nil
}

func safeTime(t *time.Time) time.Time {
	if t != nil {
		return *t
	}
	return time.Time{}
}

func derefInt64(p *int64) int64 {
	if p != nil {
		return *p
	}
	return 0
}

package gcs

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"cloud.google.com/go/storage"
	"go.uber.org/zap"

	"github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
	"github.com/tscrond/fluxsend-backend/internal/logger"
	"github.com/tscrond/fluxsend-backend/internal/mappings"
	"github.com/tscrond/fluxsend-backend/pkg"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

const (
	gcsMultipartPrefix        = "multipart/"
	gcsMaxComposeSources      = 32
	gcsMaxCompositeComponents = 1024
)

type GCSBucketHandler struct {
	log                   *zap.SugaredLogger
	Client                *storage.Client
	ServiceAccountKeyPath string
	BaseBucketName        string
	GoogleProjectID       string
}

func NewGCSBucketHandler(log *zap.SugaredLogger, svcaccountPath, bucketName, projId string) (types.ObjectStorage, error) {
	if strings.TrimSpace(svcaccountPath) == "" {
		return nil, errors.New("GOOGLE_APPLICATION_CREDENTIALS is empty for STORAGE_PROVIDER=gcs")
	}

	var err error
	for i := 0; i < 5; i++ {
		_, err = os.Stat(svcaccountPath)
		if err == nil {
			break
		}
		log.Warnw("retrying to find credentials file", "path", svcaccountPath, "error", err)
		time.Sleep(1 * time.Second)
	}
	if err != nil {
		log.Errorw("failed to find credentials file after retries", "path", svcaccountPath, "error", err)
		return nil, err
	}

	client, err := storage.NewClient(context.Background(), option.WithCredentialsFile(svcaccountPath))
	if err != nil {
		log.Errorw("error initializing GCS client", "error", err)
		return nil, err
	}

	return &GCSBucketHandler{
		log:                   log,
		Client:                client,
		ServiceAccountKeyPath: svcaccountPath,
		BaseBucketName:        bucketName,
		GoogleProjectID:       projId,
	}, nil
}

func gcsMultipartToken(uploadID string) string {
	token, _, _ := strings.Cut(uploadID, ".")
	return token
}

func gcsMultipartPartKey(uploadID string, partNumber int32) string {
	return fmt.Sprintf("%s%s/part-%05d", gcsMultipartPrefix, gcsMultipartToken(uploadID), partNumber)
}

func gcsMultipartContentType(uploadID string) string {
	_, encoded, ok := strings.Cut(uploadID, ".")
	if !ok || encoded == "" {
		return ""
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return ""
	}
	return string(decoded)
}

func (b *GCSBucketHandler) CreateMultipartUpload(ctx context.Context, bucket, uploadPath, contentType string) (*string, error) {
	token, err := pkg.RandToken(16)
	if err != nil {
		return nil, fmt.Errorf("%w: generating multipart upload id: %v", types.ErrUploadFailed, err)
	}
	uploadID := token + "." + base64.RawURLEncoding.EncodeToString([]byte(contentType))
	return &uploadID, nil
}

func (b *GCSBucketHandler) UploadPart(ctx context.Context, bucket string, key string, uploadID string, partNumber int32, body io.Reader, size int64) (*types.UploadPartResult, error) {
	if partNumber <= 0 || size <= 0 {
		return nil, fmt.Errorf("%w: invalid multipart part", types.ErrUploadFailed)
	}

	objectKey := gcsMultipartPartKey(uploadID, partNumber)
	writer := b.Client.Bucket(bucket).Object(objectKey).NewWriter(ctx)
	writer.ContentType = gcsMultipartContentType(uploadID)

	written, err := io.Copy(writer, body)
	if err != nil {
		_ = writer.CloseWithError(err)
		return nil, fmt.Errorf("%w: uploading multipart part: %v", types.ErrUploadFailed, err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("%w: closing multipart part writer: %v", types.ErrUploadFailed, err)
	}
	if written != size {
		return nil, fmt.Errorf("%w: multipart part size mismatch: got %d, want %d", types.ErrUploadFailed, written, size)
	}

	return &types.UploadPartResult{
		PartNumber:      partNumber,
		Size:            written,
		StorageMetadata: map[string]any{"object": objectKey},
	}, nil
}

func (b *GCSBucketHandler) AbortMultipartUpload(ctx context.Context, bucket string, key string, uploadID string) error {
	return b.deleteMultipartObjects(ctx, bucket, uploadID)
}

func (b *GCSBucketHandler) CompleteMultipartUpload(ctx context.Context, bucket string, key string, uploadID string, parts []types.CompletedPart) (*types.CompleteMultipartUploadResult, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: no multipart parts", types.ErrUploadFailed)
	}
	// shortcut: GCS composite objects cap at 1024 components; enforce a lower file cap if plans grow past that.
	if len(parts) > gcsMaxCompositeComponents {
		return nil, fmt.Errorf("%w: GCS supports at most %d multipart parts", types.ErrUploadFailed, gcsMaxCompositeComponents)
	}

	contentType := gcsMultipartContentType(uploadID)
	sources := make([]*storage.ObjectHandle, 0, len(parts))
	for _, part := range parts {
		objectKey := gcsMultipartPartKey(uploadID, part.PartNumber)
		if raw, ok := part.StorageMetadata["object"]; ok {
			if stored, ok := raw.(string); ok && strings.TrimSpace(stored) != "" {
				objectKey = stored
			}
		}
		sources = append(sources, b.Client.Bucket(bucket).Object(objectKey))
	}

	level := 0
	for len(sources) > gcsMaxComposeSources {
		next := make([]*storage.ObjectHandle, 0, (len(sources)+gcsMaxComposeSources-1)/gcsMaxComposeSources)
		for i := 0; i < len(sources); i += gcsMaxComposeSources {
			end := min(i+gcsMaxComposeSources, len(sources))
			dstKey := fmt.Sprintf("%s%s/compose-%d-%d", gcsMultipartPrefix, gcsMultipartToken(uploadID), level, i/gcsMaxComposeSources)
			dst := b.Client.Bucket(bucket).Object(dstKey)
			composer := dst.ComposerFrom(sources[i:end]...)
			composer.ObjectAttrs.ContentType = contentType
			if _, err := composer.Run(ctx); err != nil {
				return nil, fmt.Errorf("%w: composing multipart upload: %v", types.ErrUploadFailed, err)
			}
			next = append(next, dst)
		}
		sources = next
		level++
	}

	dst := b.Client.Bucket(bucket).Object(key)
	composer := dst.ComposerFrom(sources...)
	composer.ObjectAttrs.ContentType = contentType
	attrs, err := composer.Run(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: composing multipart upload: %v", types.ErrUploadFailed, err)
	}

	if err := b.deleteMultipartObjects(ctx, bucket, uploadID); err != nil {
		b.log.Warnw("failed cleaning up GCS multipart objects", "bucket", bucket, "upload_id", uploadID, "error", err)
	}

	return &types.CompleteMultipartUploadResult{ETag: attrs.Etag}, nil
}

func (b *GCSBucketHandler) deleteMultipartObjects(ctx context.Context, bucket, uploadID string) error {
	prefix := gcsMultipartPrefix + gcsMultipartToken(uploadID) + "/"
	it := b.Client.Bucket(bucket).Objects(ctx, &storage.Query{Prefix: prefix})
	for {
		attrs, err := it.Next()
		if err == iterator.Done {
			return nil
		}
		if errors.Is(err, storage.ErrBucketNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: listing multipart upload parts: %v", types.ErrUploadFailed, err)
		}
		if err := b.Client.Bucket(bucket).Object(attrs.Name).Delete(ctx); err != nil && !errors.Is(err, storage.ErrObjectNotExist) {
			return fmt.Errorf("%w: deleting multipart part %q: %v", types.ErrUploadFailed, attrs.Name, err)
		}
	}
}

func (b *GCSBucketHandler) PutObject(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string) (*types.PutObjectResult, error) {
	writer := b.Client.Bucket(bucket).Object(key).NewWriter(ctx)
	writer.ContentType = contentType

	if _, err := io.Copy(writer, r); err != nil {
		logger.FromContext(ctx).Errorw("error uploading file", "error", err)
		return nil, fmt.Errorf("%w: %v", types.ErrStorageUnavailable, err)
	}
	if err := writer.Close(); err != nil {
		logger.FromContext(ctx).Errorw("error closing writer", "error", err)
		return nil, fmt.Errorf("%w: %v", types.ErrStorageUnavailable, err)
	}

	attrs, err := b.Client.Bucket(bucket).Object(key).Attrs(ctx)
	if err != nil {
		logger.FromContext(ctx).Errorw("error reading object attrs", "error", err)
		return nil, fmt.Errorf("%w: %v", types.ErrStorageUnavailable, err)
	}

	return &types.PutObjectResult{
		MD5:         hex.EncodeToString(attrs.MD5),
		Size:        attrs.Size,
		ContentType: attrs.ContentType,
	}, nil
}

func (b *GCSBucketHandler) BucketExists(ctx context.Context, fullBucketName string) (bool, error) {
	_, err := b.Client.Bucket(fullBucketName).Attrs(ctx)
	if err == storage.ErrBucketNotExist {
		logger.FromContext(ctx).Infow("bucket does not exist", "bucket", fullBucketName)
		return false, nil
	}
	return err == nil, err
}

func (b *GCSBucketHandler) checkObjExists(ctx context.Context, bucketName, objName string) (bool, error) {
	obj := b.Client.Bucket(bucketName).Object(objName)

	_, err := obj.Attrs(ctx)
	if err == storage.ErrObjectNotExist {
		return false, nil
	}
	if err != nil {
		logger.FromContext(ctx).Errorw("error checking object existence", "error", err)
		return false, err
	}

	return true, nil
}

func (b *GCSBucketHandler) CreateBucketIfNotExists(ctx context.Context, userId string) error {

	bucketName := pkg.GetUserBucketName(b.BaseBucketName, userId)

	exists, err := b.BucketExists(ctx, bucketName)
	if !exists {
		if err := b.CreateBucket(ctx, bucketName, b.GoogleProjectID); err != nil {
			logger.FromContext(ctx).Errorw("error creating storage bucket", "bucket", bucketName, "error", err)
			return err
		}
		return nil
	}
	if err != nil {
		logger.FromContext(ctx).Errorw("error checking for bucket", "bucket", bucketName, "error", err)
		return err
	}

	return nil
}

func (b *GCSBucketHandler) getBucketAttrs(ctx context.Context, bucketName string) (*mappings.BucketData, error) {
	bucketDataAttrs, err := b.Client.Bucket(bucketName).Attrs(ctx)
	if err != nil {
		return nil, err
	}

	if bucketDataAttrs.Labels != nil {
		// fmt.Printf("\n\n\nLabels:")
		for key, value := range bucketDataAttrs.Labels {
			fmt.Printf("\t%v = %v\n", key, value)
		}
	}

	return &mappings.BucketData{
		BucketName:   bucketDataAttrs.Name,
		StorageClass: bucketDataAttrs.StorageClass,
		TimeCreated:  bucketDataAttrs.Created,
		Labels:       bucketDataAttrs.Labels,
	}, nil
}

func (b *GCSBucketHandler) getObjectsAttrs(ctx context.Context, bucketName string) ([]mappings.ObjectMedatata, error) {
	var objects []mappings.ObjectMedatata
	it := b.Client.Bucket(bucketName).Objects(ctx, nil)
	for {
		objAttrs, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			logger.FromContext(ctx).Warnw("error iterating objects", "error", err)
			continue
		}
		// log.Printf("%+v\n", objAttrs)

		objects = append(objects, mappings.ObjectMedatata{
			Name:        objAttrs.Name,
			ContentType: objAttrs.ContentType,
			Created:     objAttrs.Created,
			Deleted:     objAttrs.Deleted,
			Updated:     objAttrs.Updated,
			MD5:         string(hex.EncodeToString(objAttrs.MD5)),
			Size:        objAttrs.Size,
			MediaLink:   objAttrs.MediaLink,
			Bucket:      objAttrs.Bucket,
		})
	}

	return objects, nil
}

func (b *GCSBucketHandler) getObjectsAttrsByObjName(ctx context.Context, bucketName, objName string) (*mappings.ObjectMedatata, error) {
	var selectedObj *mappings.ObjectMedatata
	objects, err := b.getObjectsAttrs(ctx, bucketName)
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting objects attributes", "error", err)
		return nil, err
	}
	for _, o := range objects {
		if o.Name == objName {
			selectedObj = &o
		}
	}
	return selectedObj, nil
}

func (b *GCSBucketHandler) GetUserBucketData(ctx context.Context, id string) (any, error) {

	bucketName := pkg.GetUserBucketName(b.BaseBucketName, id)

	bucketData, err := b.getBucketAttrs(ctx, bucketName)
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting bucket metadata", "bucket", bucketName, "error", err)
		return nil, err
	}

	objects, err := b.getObjectsAttrs(ctx, bucketName)
	if err != nil {
		logger.FromContext(ctx).Errorw("error getting objects metadata", "bucket", bucketName, "error", err)
		return nil, err
	}

	bucketData.Objects = objects

	return bucketData, nil
}

func (b *GCSBucketHandler) getUserBucketName(userInternalID string) string {
	return pkg.GetUserBucketName(b.BaseBucketName, userInternalID)
}

func (b *GCSBucketHandler) CreateBucket(ctx context.Context, fullBucketName, projectID string) error {
	bucket := b.Client.Bucket(fullBucketName)
	// userData, _ := ctx.Value(userdata.AuthorizedUserContextKey).(*userdata.AuthorizedUserInfo)

	err := bucket.Create(ctx, projectID, &storage.BucketAttrs{
		Location: "europe-west1",
		UniformBucketLevelAccess: storage.UniformBucketLevelAccess{
			Enabled: true,
		},
		PublicAccessPrevention: storage.PublicAccessPreventionEnforced,
	})
	if err != nil {
		return err
	}

	logger.FromContext(ctx).Infow("bucket created", "bucket", fullBucketName)
	return err
}

func (b *GCSBucketHandler) Close() error {
	if b.Client != nil {
		return b.Client.Close()
	}
	return nil
}

func (b *GCSBucketHandler) GenerateSignedURL(ctx context.Context, bucket, object string, expiresAt time.Time, contentDisposition string) (string, error) {

	email, pkey, err := pkg.LoadServiceAccount(b.ServiceAccountKeyPath)
	if err != nil {
		return "", fmt.Errorf("Bucket(%q) error reading svc account: %w", bucket, err)
	}

	opts := &storage.SignedURLOptions{
		Scheme:         storage.SigningSchemeV4,
		Method:         "GET",
		Expires:        expiresAt,
		GoogleAccessID: email,
		PrivateKey:     pkey,
	}
	if contentDisposition != "" {
		opts.QueryParameters = url.Values{
			"response-content-disposition": []string{contentDisposition},
		}
	}

	u, err := storage.SignedURL(bucket, object, opts)

	if err != nil {
		return "", fmt.Errorf("Bucket(%q).SignedURL: %w", bucket, err)
	}

	u = html.UnescapeString(u)

	// fmt.Println(u)

	return u, nil
}

func (b *GCSBucketHandler) GetBucketBaseName() string {
	return b.BaseBucketName
}

func (b *GCSBucketHandler) DeleteObjectsFromBucket(ctx context.Context, objects []string, bucket string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	var failed []string
	for _, object := range objects {
		o := b.Client.Bucket(bucket).Object(object)
		attrs, err := o.Attrs(ctx)
		if errors.Is(err, storage.ErrObjectNotExist) || errors.Is(err, storage.ErrBucketNotExist) {
			continue
		}
		if err != nil {
			failed = append(failed, object)
			continue
		}
		o = o.If(storage.Conditions{GenerationMatch: attrs.Generation})

		if err := o.Delete(ctx); err != nil && !errors.Is(err, storage.ErrObjectNotExist) {
			failed = append(failed, object)
			continue
		}

		logger.FromContext(ctx).Infow("object deleted", "bucket", o.BucketName(), "key", o.ObjectName())
	}

	if len(failed) > 0 {
		return failed, fmt.Errorf("failed deleting %d objects", len(failed))
	}
	return nil, nil
}

func (b *GCSBucketHandler) DeleteObjectFromBucket(ctx context.Context, object, bucket string) error {

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	o := b.Client.Bucket(bucket).Object(object)

	// From GCP official docs: https://cloud.google.com/storage/docs/deleting-objects
	// Optional: set a generation-match precondition to avoid potential race
	// conditions and data corruptions. The request to delete the file is aborted
	// if the object's generation number does not match your precondition.
	attrs, err := o.Attrs(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) || errors.Is(err, storage.ErrBucketNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("object.Attrs: %w", err)
	}
	o = o.If(storage.Conditions{GenerationMatch: attrs.Generation})

	if err := o.Delete(ctx); err != nil && !errors.Is(err, storage.ErrObjectNotExist) {
		return fmt.Errorf("Object(%q).Delete: %w", object, err)
	}

	logger.FromContext(ctx).Infow("object deleted", "bucket", o.BucketName(), "key", o.ObjectName())
	return nil
}

func (b *GCSBucketHandler) CopyObject(ctx context.Context, source, destination, bucket string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	srcObj := b.Client.Bucket(bucket).Object(source)
	dstObj := b.Client.Bucket(bucket).Object(destination)

	if _, err := dstObj.CopierFrom(srcObj).Run(ctx); err != nil {
		return fmt.Errorf("copy %q -> %q failed: %w", source, destination, err)
	}
	return nil
}

func (b *GCSBucketHandler) MoveObjectInBucket(ctx context.Context, source, destination, bucket string) error {
	if err := b.CopyObject(ctx, source, destination, bucket); err != nil {
		return err
	}
	return b.DeleteObjectFromBucket(ctx, source, bucket)
}

func (b *GCSBucketHandler) getAllObjectNames(ctx context.Context, bucket string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second*10)
	defer cancel()

	objectNames := []string{}

	it := b.Client.Bucket(bucket).Objects(ctx, nil)
	for {
		attrs, err := it.Next()

		if err == iterator.Done {
			break
		}
		if err != nil {
			return objectNames, fmt.Errorf("Bucket(%q).Objects: %w", bucket, err)
		}
		objectNames = append(objectNames, attrs.Name)
	}

	return objectNames, nil
}

func (b *GCSBucketHandler) DeleteBucket(ctx context.Context, bucket string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute*1)
	defer cancel()

	objectsInBucket, err := b.getAllObjectNames(ctx, bucket)
	if err != nil {
		logger.FromContext(ctx).Errorw("failed fetching bucket info", "bucket", bucket, "error", err)
	}

	gcsBucket := b.Client.Bucket(bucket)
	for _, o := range objectsInBucket {
		object := gcsBucket.Object(o)
		if err := object.Delete(ctx); err != nil {
			logger.FromContext(ctx).Errorw("failed deleting object", "object", o, "error", err)
		}
		logger.FromContext(ctx).Infow("deleted object", "object", o)
	}

	if err := gcsBucket.Delete(ctx); err != nil {
		if errors.Is(err, storage.ErrBucketNotExist) {
			return nil
		}
		logger.FromContext(ctx).Errorw("failed deleting bucket", "bucket", bucket, "error", err)
		return fmt.Errorf("failed_deleting_bucket")
	}

	logger.FromContext(ctx).Infow("deleted bucket", "bucket", bucket)
	return nil
}

func (b *GCSBucketHandler) DeletePrefix(ctx context.Context, prefix string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	bucket := b.Client.Bucket(b.BaseBucketName)
	it := bucket.Objects(ctx, &storage.Query{Prefix: prefix})
	for {
		attrs, err := it.Next()
		if err == iterator.Done {
			return nil
		}
		if err != nil {
			if errors.Is(err, storage.ErrBucketNotExist) {
				return nil
			}
			return fmt.Errorf("listing prefix %q: %w", prefix, err)
		}
		if err := bucket.Object(attrs.Name).Delete(ctx); err != nil && !errors.Is(err, storage.ErrObjectNotExist) {
			return fmt.Errorf("deleting object %q: %w", attrs.Name, err)
		}
	}
}

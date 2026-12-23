package gcs

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"cloud.google.com/go/storage"
	"go.uber.org/zap"
	"google.golang.org/api/option"

	"github.com/tscrond/fluxsend-backend/internal/cloud_storage/types"
)

type fakeGCS struct {
	mu       sync.Mutex
	objects  map[string]string
	composes []fakeCompose
	server   *httptest.Server
	t        *testing.T
}

type fakeCompose struct {
	Destination string
	ContentType string
	Sources     []string
}

func newFakeGCS(t *testing.T) *fakeGCS {
	t.Helper()
	f := &fakeGCS{objects: map[string]string{}, t: t}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeGCS) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	apiPath := strings.TrimPrefix(r.URL.Path, "/storage/v1")

	switch {
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/upload/storage/v1/b/fluxsend/o"):
		name := r.URL.Query().Get("name")
		_, _ = io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.objects[name] = "application/octet-stream"
		f.mu.Unlock()
		writeGCSObject(w, "fluxsend", name, "application/octet-stream", 1)
		return
	case r.Method == http.MethodPost && strings.HasSuffix(apiPath, "/compose"):
		prefix := "/b/fluxsend/o/"
		dest := strings.TrimPrefix(strings.TrimSuffix(apiPath, "/compose"), prefix)
		var request struct {
			Destination struct {
				ContentType string `json:"contentType"`
			} `json:"destination"`
			SourceObjects []struct {
				Name string `json:"name"`
			} `json:"sourceObjects"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			f.t.Errorf("decoding compose request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		compose := fakeCompose{Destination: dest, ContentType: request.Destination.ContentType}
		for _, source := range request.SourceObjects {
			compose.Sources = append(compose.Sources, source.Name)
		}
		f.mu.Lock()
		f.composes = append(f.composes, compose)
		f.objects[dest] = compose.ContentType
		f.mu.Unlock()
		writeGCSObject(w, "fluxsend", dest, compose.ContentType, 1)
		return
	case r.Method == http.MethodGet && apiPath == "/b/fluxsend/o":
		prefix := r.URL.Query().Get("prefix")
		f.mu.Lock()
		items := make([]map[string]any, 0)
		for name := range f.objects {
			if strings.HasPrefix(name, prefix) {
				items = append(items, map[string]any{
					"name":       name,
					"bucket":     "fluxsend",
					"generation": "1",
					"size":       "1",
				})
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		return
	case r.Method == http.MethodDelete && strings.HasPrefix(apiPath, "/b/fluxsend/o/"):
		name := strings.TrimPrefix(apiPath, "/b/fluxsend/o/")
		f.mu.Lock()
		delete(f.objects, name)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		f.t.Errorf("unexpected GCS request: %s %s", r.Method, r.URL.String())
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeGCSObject(w http.ResponseWriter, bucket, name, contentType string, size int64) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kind":           "storage#object",
		"bucket":         bucket,
		"name":           name,
		"generation":     "1",
		"metageneration": "1",
		"contentType":    contentType,
		"size":           strconv.FormatInt(size, 10),
		"md5Hash":        "XUFAKrxLKna5cZ2REBfFkg==",
		"etag":           "test-etag",
	})
}

func newTestGCSHandler(t *testing.T, fake *fakeGCS) *GCSBucketHandler {
	t.Helper()
	client, err := storage.NewClient(context.Background(), option.WithEndpoint(fake.server.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("storage.NewClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return &GCSBucketHandler{
		log:            zap.NewNop().Sugar(),
		Client:         client,
		BaseBucketName: "fluxsend",
	}
}

func TestCompleteMultipartUploadComposesParts(t *testing.T) {
	fake := newFakeGCS(t)
	handler := newTestGCSHandler(t, fake)

	uploadID, err := handler.CreateMultipartUpload(context.Background(), "fluxsend", "final.bin", "application/pdf")
	if err != nil {
		t.Fatalf("CreateMultipartUpload() error = %v", err)
	}

	parts := make([]types.CompletedPart, 0, 35)
	for i := int32(1); i <= 35; i++ {
		part, err := handler.UploadPart(context.Background(), "fluxsend", "final.bin", *uploadID, i, strings.NewReader("x"), 1)
		if err != nil {
			t.Fatalf("UploadPart(%d) error = %v", i, err)
		}
		parts = append(parts, types.CompletedPart{
			PartNumber:      i,
			Size:            part.Size,
			StorageMetadata: part.StorageMetadata,
		})
	}

	result, err := handler.CompleteMultipartUpload(context.Background(), "fluxsend", "final.bin", *uploadID, parts)
	if err != nil {
		t.Fatalf("CompleteMultipartUpload() error = %v", err)
	}
	if result.ETag != "test-etag" {
		t.Errorf("ETag = %q, want test-etag", result.ETag)
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.composes) != 3 {
		t.Fatalf("compose calls = %d, want 3", len(fake.composes))
	}
	if fake.composes[len(fake.composes)-1].ContentType != "application/pdf" {
		t.Errorf("final content type = %q, want application/pdf", fake.composes[len(fake.composes)-1].ContentType)
	}
	if _, ok := fake.objects["final.bin"]; !ok {
		t.Error("final.bin was not created")
	}
	for name := range fake.objects {
		if strings.HasPrefix(name, gcsMultipartPrefix) {
			t.Errorf("temporary object %q was not cleaned up", name)
		}
	}
}

func TestAbortMultipartUploadDeletesParts(t *testing.T) {
	fake := newFakeGCS(t)
	handler := newTestGCSHandler(t, fake)

	uploadID, err := handler.CreateMultipartUpload(context.Background(), "fluxsend", "final.bin", "text/plain")
	if err != nil {
		t.Fatalf("CreateMultipartUpload() error = %v", err)
	}
	if _, err := handler.UploadPart(context.Background(), "fluxsend", "final.bin", *uploadID, 1, strings.NewReader("part"), 4); err != nil {
		t.Fatalf("UploadPart() error = %v", err)
	}
	if err := handler.AbortMultipartUpload(context.Background(), "fluxsend", "final.bin", *uploadID); err != nil {
		t.Fatalf("AbortMultipartUpload() error = %v", err)
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.objects) != 0 {
		t.Errorf("objects remaining after abort = %v", fake.objects)
	}
}

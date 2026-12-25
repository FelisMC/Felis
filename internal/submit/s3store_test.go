package submit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/minio/minio-go/v7"
)

// memoryBucket takes io.ErrUnexpectedEOF for the end of an object, like minio's streaming upload.
type memoryBucket struct {
	objects map[string]string
}

func (b *memoryBucket) PutObject(_ context.Context, _, object string, r io.Reader, _ int64, _ minio.PutObjectOptions) (minio.UploadInfo, error) {
	body, err := io.ReadAll(r)
	if err != nil && err != io.ErrUnexpectedEOF {
		return minio.UploadInfo{}, err
	}
	b.objects[object] = string(body)
	return minio.UploadInfo{Size: int64(len(body))}, nil
}

func (b *memoryBucket) StatObject(_ context.Context, _, object string, _ minio.StatObjectOptions) (minio.ObjectInfo, error) {
	body, ok := b.objects[object]
	if !ok {
		return minio.ObjectInfo{}, minio.ErrorResponse{Code: "NoSuchKey", StatusCode: http.StatusNotFound}
	}
	return minio.ObjectInfo{Size: int64(len(body))}, nil
}

func (b *memoryBucket) GetObject(context.Context, string, string, minio.GetObjectOptions) (s3Object, error) {
	return nil, errors.New("not used")
}

func (b *memoryBucket) RemoveObject(_ context.Context, _, object string, _ minio.RemoveObjectOptions) error {
	delete(b.objects, object)
	return nil
}

func TestACutOffUploadKeepsTheStoredObject(t *testing.T) {
	const id, key = "sub-1", "sub-1/" + contextBlobName
	bucket := &memoryBucket{objects: map[string]string{key: "stored"}}
	store := &S3ContextStore{client: bucket, bucket: "uploads"}

	cutOff := io.MultiReader(strings.NewReader("repl"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if _, err := store.Put(t.Context(), id, cutOff); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("Put of a cut-off body = %v, want its read error", err)
	}
	if got, ok := bucket.objects[key]; !ok || got != "stored" {
		t.Fatalf("object after the cut-off upload = %q (present %t), want the stored one", got, ok)
	}
}

package submit

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/minio/minio-go/v7"
)

// memoryBucket takes io.ErrUnexpectedEOF for the end of an object, like minio's streaming upload.
type memoryBucket struct {
	objects    map[string]string
	unfinished map[int]string // upload number → object
	started    int
}

func (b *memoryBucket) PutObject(_ context.Context, _, object string, r io.Reader, _ int64, _ minio.PutObjectOptions) (minio.UploadInfo, error) {
	b.started++
	upload := b.started
	if b.unfinished == nil {
		b.unfinished = map[int]string{}
	}
	b.unfinished[upload] = object
	body, err := io.ReadAll(r)
	if _, ok := b.unfinished[upload]; !ok {
		return minio.UploadInfo{}, minio.ErrorResponse{Code: "NoSuchUpload", StatusCode: http.StatusNotFound}
	}
	delete(b.unfinished, upload)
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

func (b *memoryBucket) RemoveIncompleteUpload(_ context.Context, _, object string) error {
	maps.DeleteFunc(b.unfinished, func(_ int, of string) bool { return of == object })
	return nil
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestAnUploadThatEndsKeepsARunningOneOfTheSameSubmission(t *testing.T) {
	const id, key = "sub-1", "sub-1/" + contextBlobName
	bucket := &memoryBucket{objects: map[string]string{}, unfinished: map[int]string{0: key}}
	store := &S3ContextStore{client: bucket, bucket: "uploads"}

	otherUpload := readerFunc(func([]byte) (int, error) {
		if _, err := store.Put(t.Context(), id, strings.NewReader("other")); err != nil {
			t.Errorf("Put during a running upload = %v, want success", err)
		}
		return 0, io.EOF
	})
	if _, err := store.Put(t.Context(), id, io.MultiReader(strings.NewReader("running"), otherUpload)); err != nil {
		t.Fatalf("Put that outlasts another upload = %v, want success", err)
	}
	if got := bucket.objects[key]; got != "running" {
		t.Fatalf("stored object = %q, want the upload that ended last", got)
	}
	if len(bucket.unfinished) != 0 {
		t.Fatalf("unfinished uploads after the last one ended = %v, want none", bucket.unfinished)
	}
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

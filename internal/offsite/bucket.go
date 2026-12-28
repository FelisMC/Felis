package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type Object struct {
	Key      string
	Size     int64
	Modified time.Time
}

type Bucket interface {
	Put(ctx context.Context, key string, r io.Reader, size int64) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	List(ctx context.Context, prefix string) ([]Object, error)
	Remove(ctx context.Context, key string) error
}

var ErrNotFound = errors.New("offsite: no such object")

var ErrNoBucket = errors.New("offsite: the bucket does not exist")

// S3Config defaults bare endpoint hosts to TLS; explicit http permits plaintext.
type S3Config struct {
	Endpoint  string
	Region    string
	Bucket    string
	Prefix    string
	AccessKey string
	SecretKey string
}

type S3 struct {
	client *minio.Client
	bucket string
	prefix string
}

const (
	partSize = 16 << 20
	// maxParts is the S3 limit on the parts of one object.
	maxParts = 10000
)

// partSizeFor grows the parts in whole MiB for objects that would need more than maxParts of them.
func partSizeFor(size int64) uint64 {
	const mib = 1 << 20
	return uint64(max(partSize, (size/maxParts/mib+1)*mib))
}

// NewS3 does no network I/O; Check validates access.
func NewS3(c S3Config) (*S3, error) {
	host, secure, err := splitEndpoint(c.Endpoint)
	if err != nil {
		return nil, err
	}
	if c.Bucket == "" {
		return nil, errors.New("offsite: no bucket configured")
	}
	if c.AccessKey == "" || c.SecretKey == "" {
		return nil, errors.New("offsite: the access key or the secret key is empty")
	}
	cl, err := minio.New(host, &minio.Options{
		Creds:        credentials.NewStaticV4(c.AccessKey, c.SecretKey, ""),
		Secure:       secure,
		Region:       c.Region,
		BucketLookup: bucketLookup(host),
	})
	if err != nil {
		return nil, fmt.Errorf("offsite: %w", err)
	}
	return &S3{client: cl, bucket: c.Bucket, prefix: cleanPrefix(c.Prefix)}, nil
}

// bucketLookup puts the bucket name in the host for Tencent Cloud COS, which refuses it in the path.
func bucketLookup(host string) minio.BucketLookupType {
	name, _, _ := strings.Cut(host, ":")
	if strings.HasSuffix(name, ".myqcloud.com") {
		return minio.BucketLookupDNS
	}
	return minio.BucketLookupAuto
}

func splitEndpoint(ep string) (host string, secure bool, err error) {
	ep = strings.TrimSpace(ep)
	switch {
	case ep == "":
		return "", false, errors.New("offsite: no endpoint configured")
	case strings.HasPrefix(ep, "https://"):
		return strings.Trim(strings.TrimPrefix(ep, "https://"), "/"), true, nil
	case strings.HasPrefix(ep, "http://"):
		return strings.Trim(strings.TrimPrefix(ep, "http://"), "/"), false, nil
	default:
		return strings.Trim(ep, "/"), true, nil
	}
}

func cleanPrefix(p string) string {
	p = strings.Trim(p, "/")
	if p == "" {
		return ""
	}
	return p + "/"
}

func (s *S3) Check(ctx context.Context) error {
	ok, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return fmt.Errorf("offsite: cannot reach bucket %q (endpoint unreachable or credentials rejected): %w", s.bucket, err)
	}
	if !ok {
		return fmt.Errorf("%w: %q; create it first", ErrNoBucket, s.bucket)
	}
	return nil
}

func (s *S3) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	_, err := s.client.PutObject(ctx, s.bucket, s.prefix+key, r, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
		PartSize:    partSizeFor(size),
	})
	return err
}

// wholeObject reports an end before the object's size as a broken connection, so that only damaged objects read as cut short.
type wholeObject struct {
	io.ReadCloser
	left int64
}

func (o *wholeObject) Read(p []byte) (int, error) {
	n, err := o.ReadCloser.Read(p)
	o.left -= int64(n)
	if o.left > 0 && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
		return n, errors.New("offsite: the bucket closed the connection before the end of the object")
	}
	return n, err
}

func (s *S3) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	obj, err := s.client.GetObject(ctx, s.bucket, s.prefix+key, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	// Stat the lazy object before returning it so missing keys are reported before the first read.
	st, err := obj.Stat()
	if err != nil {
		obj.Close()
		if isNotFound(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, key)
		}
		return nil, err
	}
	return &wholeObject{ReadCloser: obj, left: st.Size}, nil
}

func (s *S3) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	for o := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: s.prefix + prefix, Recursive: true}) {
		if o.Err != nil {
			return nil, o.Err
		}
		out = append(out, Object{Key: strings.TrimPrefix(o.Key, s.prefix), Size: o.Size, Modified: o.LastModified})
	}
	return out, nil
}

func (s *S3) Remove(ctx context.Context, key string) error {
	return s.client.RemoveObject(ctx, s.bucket, s.prefix+key, minio.RemoveObjectOptions{})
}

const writeProbe = "felis-write-test"

// ProbeWrite writes one small object and deletes it, as a sync does.
func ProbeWrite(ctx context.Context, b Bucket) error {
	const body = "felis\n"
	if err := b.Put(ctx, writeProbe, strings.NewReader(body), int64(len(body))); err != nil {
		return fmt.Errorf("offsite: the credentials cannot write to the bucket: %w", err)
	}
	if err := b.Remove(ctx, writeProbe); err != nil {
		return fmt.Errorf("offsite: the credentials cannot delete %s from the bucket: %w", writeProbe, err)
	}
	return nil
}

func isNotFound(err error) bool {
	resp := minio.ToErrorResponse(err)
	return resp.Code == "NoSuchKey" || resp.StatusCode == http.StatusNotFound
}

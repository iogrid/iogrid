package s3artifact

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// partSize is what one upload holds in memory at a time. The S3 client's own
// default for a stream is a buffer of more than 500 MB. S3 allows 10,000 parts,
// so this is enough for objects of 80 GB.
const partSize = 8 << 20

// Config says where the bucket is.
type Config struct {
	// Endpoint is https://host[:port]; http:// only inside the cluster.
	Endpoint string
	Region   string
	Bucket   string
	// PathStyle: https://host/bucket/key, what SeaweedFS and MinIO expect.
	// Otherwise https://bucket.host/key.
	PathStyle       bool
	AccessKeyID     string
	SecretAccessKey string
	// CAFile is a PEM file for an endpoint whose certificate is not publicly
	// trusted. It may be empty or missing.
	CAFile string
}

// S3 is a Storage on one bucket of a server that speaks the S3 protocol.
type S3 struct {
	client *minio.Client
	bucket string
}

// NewS3 checks cfg. It does not call the server: Check does.
func NewS3(cfg Config) (*S3, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || strings.Trim(u.Path, "/") != "" {
		return nil, errors.New("the address of the object store must be https://host[:port]")
	}
	if cfg.Bucket == "" || cfg.AccessKeyID == "" || cfg.SecretAccessKey == "" {
		return nil, errors.New("bucket, access key id and secret access key of the object store must all be set")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 2 * time.Minute // for one part, not for a file
	transport.DisableCompression = true
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("the CA file of the object store cannot be read: %w", err)
		}
		if len(strings.TrimSpace(string(pem))) > 0 {
			pool, err := x509.SystemCertPool()
			if err != nil {
				pool = x509.NewCertPool()
			}
			if !pool.AppendCertsFromPEM(pem) {
				return nil, errors.New("the CA file of the object store holds no certificate")
			}
			transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
		}
	}
	lookup := minio.BucketLookupDNS
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	client, err := minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		Secure:       u.Scheme == "https",
		Region:       cfg.Region,
		BucketLookup: lookup,
		Transport:    transport,
		MaxRetries:   4,
	})
	if err != nil {
		return nil, fmt.Errorf("object store: %w", err)
	}
	return &S3{client: client, bucket: cfg.Bucket}, nil
}

// Check asks the server for the bucket.
func (s *S3) Check(ctx context.Context) error {
	ok, err := s.client.BucketExists(ctx, s.bucket)
	if err == nil && !ok {
		err = fmt.Errorf("there is no bucket %q", s.bucket)
	}
	return err
}

// Put implements Storage.
func (s *S3) Put(ctx context.Context, key, contentType string, body io.Reader) error {
	// Without a size the client reads to the end of body, where the checksum is
	// compared; with one it would stop just before it. An upload is visible only
	// once it is complete.
	_, err := s.client.PutObject(ctx, s.bucket, key, body, -1, minio.PutObjectOptions{
		ContentType: contentType, PartSize: partSize,
	})
	if full(err) {
		return fmt.Errorf("%w: %w", ErrFull, err)
	}
	if err != nil {
		return fmt.Errorf("object store: put: %w", err)
	}
	return nil
}

// full knows the answers of MinIO to a quota and to a full disk, and of others the usual
// name and status for them.
func full(err error) bool {
	answer := minio.ToErrorResponse(err)
	switch answer.Code {
	case "XMinioAdminBucketQuotaExceeded", "XMinioStorageFull", "QuotaExceeded":
		return true
	}
	return answer.StatusCode == http.StatusInsufficientStorage
}

// Open implements Storage.
func (s *S3) Open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error) {
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, 0, fmt.Errorf("object store: get: %w", err)
	}
	info, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, 0, ErrNotFound
		}
		return nil, 0, fmt.Errorf("object store: stat: %w", err)
	}
	return obj, info.Size, nil
}

// DeletePrefix implements Storage.
func (s *S3) DeletePrefix(ctx context.Context, prefix string) error {
	ctx, cancel := context.WithCancel(ctx) // ends the listing when we leave early
	defer cancel()
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return fmt.Errorf("object store: list: %w", obj.Err)
		}
		if err := s.client.RemoveObject(ctx, s.bucket, obj.Key, minio.RemoveObjectOptions{}); err != nil {
			return fmt.Errorf("object store: remove: %w", err)
		}
	}
	// Parts of an upload during which the gateway died. Not every server lets a
	// bucket's own key list them; the bucket's lifecycle rule removes them then.
	for up := range s.client.ListIncompleteUploads(ctx, s.bucket, prefix, true) {
		if up.Err != nil || s.client.RemoveIncompleteUpload(ctx, s.bucket, up.Key) != nil {
			break
		}
	}
	return ctx.Err()
}

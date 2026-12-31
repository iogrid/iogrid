//go:build integration

// Runs against a real S3 server. BUILD_GATEWAY_TEST_S3_ENDPOINT is its address; the
// key "test"/"test-secret" must be allowed to do everything there, and the bucket
// "builds" must exist. scripts/go-integration.sh starts a SeaweedFS like that.

package s3artifact_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/s3artifact"
)

func open(t *testing.T) *s3artifact.S3 {
	t.Helper()
	endpoint := os.Getenv("BUILD_GATEWAY_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("BUILD_GATEWAY_TEST_S3_ENDPOINT is not set")
	}
	s, err := s3artifact.NewS3(s3artifact.Config{
		Endpoint: endpoint, Region: "us-east-1", Bucket: "builds", PathStyle: true, AccessKeyID: "test", SecretAccessKey: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func get(t *testing.T, s *s3artifact.S3, key string) []byte {
	t.Helper()
	f, size, err := s.Open(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil || int64(len(b)) != size {
		t.Fatalf("%d bytes of %d, %v", len(b), size, err)
	}
	return b
}

func TestS3_RoundTrip(t *testing.T) {
	s, ctx := open(t), context.Background()
	defer func() { _ = s.DeletePrefix(ctx, "round-trip/") }()
	for name, content := range map[string][]byte{
		"empty": {}, "small": []byte("the app"), "one part": bytes.Repeat([]byte("p"), 8<<20), "three parts": bytes.Repeat([]byte("0123456789"), 2<<20),
	} {
		key := "round-trip/" + strings.ReplaceAll(name, " ", "-")
		if err := s.Put(ctx, key, "application/octet-stream", bytes.NewReader(content)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := get(t, s, key); !bytes.Equal(got, content) {
			t.Fatalf("%s: other content, %d bytes", name, len(got))
		}
	}
	// What http.ServeContent does for a Range.
	f, _, err := s.Open(ctx, "round-trip/three-parts")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Seek(15<<20+3, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	part := make([]byte, 10)
	if _, err := io.ReadFull(f, part); err != nil || string(part) != "3456789012" {
		t.Fatalf("%q, %v", part, err)
	}
	if err := s.DeletePrefix(ctx, "round-trip/"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Open(ctx, "round-trip/small"); !errors.Is(err, s3artifact.ErrNotFound) {
		t.Fatalf("after the deletion: %v", err)
	}
	if err := s.DeletePrefix(ctx, "round-trip/"); err != nil {
		t.Fatalf("nothing to delete: %v", err)
	}
}

// Whatever ends the stream early, nothing is stored: neither below the size of one
// part, nor above it.
func TestS3_BrokenUploadLeavesNothing(t *testing.T) {
	s, ctx := open(t), context.Background()
	gone := errors.New("the sender is gone")
	for _, size := range []int64{5, 20 << 20} {
		body := io.MultiReader(io.LimitReader(zeros{}, size), iotest.ErrReader(gone))
		if err := s.Put(ctx, "broken/file", "", body); err == nil {
			t.Fatalf("%d bytes and an error were stored", size)
		}
		if _, _, err := s.Open(ctx, "broken/file"); !errors.Is(err, s3artifact.ErrNotFound) {
			t.Fatalf("%d bytes: %v", size, err)
		}
	}
}

// The size of a file must not show in the memory of the service. The S3 client's
// own default for a stream is a buffer of more than 500 MB.
func TestS3_FilesDoNotGoThroughMemory(t *testing.T) {
	s, ctx := open(t), context.Background()
	defer func() { _ = s.DeletePrefix(ctx, "large/") }()
	// Like GOMEMLIMIT in infra/k8s. Without it the peak is what a busy host lets the
	// collector leave behind, up to two times what is in use.
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(100 << 20))
	runtime.GC() // what the tests before this one left is not from this file
	var peak uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapInuse)
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	const size = 200 << 20
	if err := s.Put(ctx, "large/file", "", io.LimitReader(zeros{}, size)); err != nil {
		t.Fatal(err)
	}
	f, _, err := s.Open(ctx, "large/file")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if n, err := io.Copy(io.Discard, f); n != size || err != nil {
		t.Fatalf("%d bytes, %v", n, err)
	}
	close(stop)
	<-done
	if peak > 128<<20 {
		t.Fatalf("%d MB of memory for a file of 200 MB", peak>>20)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

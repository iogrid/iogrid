// Package s3artifact stores the files of a build: the source a customer uploads
// and the results a Mac returns. Files pass through as streams.
package s3artifact

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Storage is the seam between the gateway and the object store. A key looks like
// "builds/<build id>/results/<random>/App.ipa".
type Storage interface {
	// Put stores everything body delivers until io.EOF. Any other error of body
	// ends the upload, and then nothing is stored. ErrFull if there is no room.
	Put(ctx context.Context, key, contentType string, body io.Reader) error
	// Open returns the object for reading from any position, and its size.
	// ErrNotFound if there is none. The caller closes it.
	Open(ctx context.Context, key string) (io.ReadSeekCloser, int64, error)
	// DeletePrefix removes every object whose key begins with prefix, and the
	// remains of uploads that broke off. That there is none is no error.
	DeletePrefix(ctx context.Context, prefix string) error
}

// ErrNotFound is what Open returns for an object that does not exist.
var ErrNotFound = errors.New("s3artifact: no such object")

// ErrFull is what Put returns if the server has no room left: a quota, or its disk.
var ErrFull = errors.New("s3artifact: no room left")

// InMemory is a Storage for tests. The service never uses it: a store that
// forgets everything at a restart would lose customers' results (ADR 0003).
type InMemory struct {
	mu      sync.Mutex
	objects map[string][]byte
	err     error
	// See FailPuts and FailDeletes.
	putErr, deleteErr error
	// See FailReads.
	readErr error
	whole   int
}

// NewInMemory returns an empty InMemory.
func NewInMemory() *InMemory { return &InMemory{objects: map[string][]byte{}} }

// Fail makes every call return err until it is called with nil.
func (s *InMemory) Fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// FailPuts is Fail for Put only. The body is read to its end first.
func (s *InMemory) FailPuts(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.putErr = err
}

// FailDeletes is Fail for DeletePrefix only.
func (s *InMemory) FailDeletes(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteErr = err
}

// FailReads makes each object that is opened from now on end with err after n bytes, until
// it is called with nil.
func (s *InMemory) FailReads(n int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.whole, s.readErr = n, err
}

type brokenObject struct {
	*bytes.Reader
	end int
	err error
}

func (o brokenObject) Read(p []byte) (int, error) {
	at := int(o.Size()) - o.Len()
	if at >= o.end {
		return 0, o.err
	}
	return o.Reader.Read(p[:min(len(p), o.end-at)])
}

func (o brokenObject) ReadAt([]byte, int64) (int, error) { return 0, o.err }

func (o brokenObject) WriteTo(io.Writer) (int64, error) { return 0, o.err }

// Keys returns the keys of all objects that begin with prefix.
func (s *InMemory) Keys(prefix string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k := range s.objects {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out
}

func (s *InMemory) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Put implements Storage.
func (s *InMemory) Put(_ context.Context, key, _ string, body io.Reader) error {
	if err := s.failure(); err != nil {
		return err
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return fmt.Errorf("s3artifact: read body: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil {
		return s.putErr
	}
	s.objects[key] = data
	return nil
}

type nopCloser struct{ io.ReadSeeker }

func (nopCloser) Close() error { return nil }

// Open implements Storage.
func (s *InMemory) Open(_ context.Context, key string) (io.ReadSeekCloser, int64, error) {
	if err := s.failure(); err != nil {
		return nil, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.objects[key]
	if !ok {
		return nil, 0, ErrNotFound
	}
	if s.readErr != nil {
		return nopCloser{brokenObject{bytes.NewReader(data), s.whole, s.readErr}}, int64(len(data)), nil
	}
	return nopCloser{bytes.NewReader(data)}, int64(len(data)), nil
}

// DeletePrefix implements Storage.
func (s *InMemory) DeletePrefix(_ context.Context, prefix string) error {
	if err := s.failure(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteErr != nil {
		return s.deleteErr
	}
	for k := range s.objects {
		if strings.HasPrefix(k, prefix) {
			delete(s.objects, k)
		}
	}
	return nil
}

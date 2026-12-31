package roller

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// archive is the whole main branch as one file, of one commit, which the file names. It is
// one call, without a key, and it does not count against the 60 calls an hour that
// api.github.com gives one address.
const archive = "https://codeload.github.com/iogrid/iogrid/tar.gz/refs/heads/main"

const (
	archiveTime = 2 * time.Minute
	base        = "infra/k8s/base/"
	fileSize    = 1 << 20 // of a manifest; the largest one today has 20 KB
)

// readMain reads the files of all workloads. It stops at the last of them, after about
// two thirds of the archive.
func (r *Roller) readMain(ctx context.Context) (*branch, error) {
	ctx, cancel := context.WithTimeout(ctx, archiveTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archive, nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.GitHub.Do(req)
	if err != nil {
		return nil, fmt.Errorf("main cannot be read: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("main cannot be read: GitHub answers %d", resp.StatusCode)
	}
	m, err := unpack(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("main cannot be read: %w", err)
	}
	return m, nil
}

func unpack(body io.Reader) (*branch, error) {
	plain, err := gzip.NewReader(body)
	if err != nil {
		return nil, err
	}
	m := &branch{files: map[string][]byte{}}
	missing := map[string]bool{Own.File: true}
	for _, w := range Workloads {
		missing[w.File] = true
	}
	for files := tar.NewReader(plain); len(missing) > 0; {
		h, err := files.Next()
		if errors.Is(err, io.EOF) {
			break // a file that main does not have is the matter of its workload
		}
		if err != nil {
			return nil, err // also an archive that ends too early
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			m.commit = h.PAXRecords["comment"]
			continue
		}
		_, file, _ := strings.Cut(h.Name, "/") // the first folder is iogrid-main
		name, ok := strings.CutPrefix(file, base)
		if !ok || !missing[name] || h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > fileSize {
			return nil, fmt.Errorf("%s has %d bytes", file, h.Size)
		}
		if m.files[name], err = io.ReadAll(files); err != nil {
			return nil, err
		}
		m.time = h.ModTime // that of the commit, the same for every file
		delete(missing, name)
	}
	if m.commit == "" || len(m.files) == 0 {
		return nil, errors.New("the archive does not say which commit it is, or has none of our files")
	}
	return m, nil
}

//go:build integration

package builds

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// mac stands in for a Mac: it speaks the contract of ADR 0003, and runs the build
// command in a folder of its own instead of in a VM. It does not replace secrets in
// the log, so that the tests see that the service does.
type mac struct {
	t                    *testing.T
	name, id, cred, base string
	query                string // what it says about itself in its poll
	// before is called with each new assignment. An error means that the Mac could
	// not do its part, and that another one can.
	before func(a *assignment) error

	mu   sync.Mutex
	jobs []*assignment
}

type assignment struct {
	AttemptID     string            `json:"attempt_id"`
	Protocol      int               `json:"protocol"`
	Source        string            `json:"source"`
	SourceSHA256  string            `json:"source_sha256"`
	SourceSize    int64             `json:"source_size_bytes"`
	RepoURL       string            `json:"repo_url"`
	GitRef        string            `json:"git_ref"`
	BuildCommand  string            `json:"build_command"`
	TartImage     string            `json:"tart_image"`
	XcodeVersion  string            `json:"xcode_version"`
	Env           map[string]string `json:"env"`
	Secrets       map[string]string `json:"secrets"`
	ArtifactPaths []string          `json:"artifact_paths"`
	TimeoutSecs   int               `json:"timeout_secs"`
	NativeAllowed bool              `json:"native_allowed"`
	raw           string
}

// start lets the Mac poll until the test ends.
func (m *mac) start(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() { cancel(); wg.Wait() })
	wg.Add(1)
	go func() {
		defer wg.Done()
		begun := map[string]bool{}
		for ctx.Err() == nil {
			jobs, _, err := m.poll(ctx)
			for _, a := range jobs {
				if err == nil && !begun[a.AttemptID] {
					begun[a.AttemptID] = true
					m.mu.Lock()
					m.jobs = append(m.jobs, a)
					m.mu.Unlock()
					wg.Add(1)
					go func() { defer wg.Done(); m.run(ctx, a) }()
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
}

// got returns the assignments so far.
func (m *mac) got() []*assignment {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.jobs)
}

// poll asks once.
func (m *mac) poll(ctx context.Context) (jobs []*assignment, active []string, err error) {
	raw, code, err := m.send(ctx, http.MethodGet, m.query, nil, nil)
	if err != nil || code != http.StatusOK {
		return nil, nil, fmt.Errorf("poll: %d %s %w", code, raw, err)
	}
	var out struct {
		Assignments []json.RawMessage `json:"assignments"`
		Active      []string          `json:"active"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, nil, err
	}
	for _, r := range out.Assignments {
		a := &assignment{raw: string(r)}
		if err := json.Unmarshal(r, a); err != nil {
			return nil, nil, err
		}
		jobs = append(jobs, a)
	}
	return jobs, out.Active, nil
}

func (m *mac) send(ctx context.Context, method, path string, body io.Reader, header map[string]string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, m.base+path, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+m.cred)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return raw, resp.StatusCode, err
}

// deliver repeats a call while the service is away, as a Mac does.
func (m *mac) deliver(ctx context.Context, method, path string, open func() (io.Reader, map[string]string)) (int, error) {
	for {
		body, header := open()
		raw, code, err := m.send(ctx, method, path, body, header)
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if err == nil && code < 500 && code != http.StatusTooManyRequests && code != http.StatusRequestTimeout {
			if code >= 300 {
				err = fmt.Errorf("%s %s: %d %s", method, path, code, raw)
			}
			return code, err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (m *mac) post(ctx context.Context, a *assignment, what string, v any) (int, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return 0, err
	}
	return m.deliver(ctx, http.MethodPost, "/"+a.AttemptID+"/"+what, func() (io.Reader, map[string]string) {
		return bytes.NewReader(raw), map[string]string{"Content-Type": "application/json"}
	})
}

type report struct {
	Status   string `json:"status"`
	ExitCode int    `json:"exit_code"`
	Note     string `json:"note"`
	Retry    bool   `json:"retry,omitempty"`
}

func (m *mac) run(ctx context.Context, a *assignment) {
	if m.before != nil {
		if err := m.before(a); err != nil {
			if _, err := m.post(ctx, a, "status", report{"failed", -1, err.Error(), true}); err != nil && ctx.Err() == nil {
				m.t.Errorf("%s: %v", m.name, err)
			}
			return
		}
	}
	r := report{Status: "failed", ExitCode: -1}
	code, err := m.build(ctx, a, &r)
	if err != nil {
		r.Note = err.Error()
	}
	if ctx.Err() != nil || code == http.StatusConflict {
		return // over
	}
	if code, err := m.post(ctx, a, "status", r); err != nil && code != http.StatusConflict && ctx.Err() == nil {
		m.t.Errorf("%s: %v", m.name, err)
	}
}

// build returns the last HTTP status with its error.
func (m *mac) build(ctx context.Context, a *assignment, r *report) (int, error) {
	if code, err := m.post(ctx, a, "status", report{Status: "running"}); err != nil {
		return code, err
	}
	dir, err := os.MkdirTemp("", "mac-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	project := filepath.Join(dir, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		return 0, err
	}
	if a.Source == "upload" {
		if err := m.fetchSource(ctx, a, dir, project); err != nil {
			return 0, err
		}
	}
	cmd := exec.CommandContext(ctx, "bash", "-e")
	cmd.Stdin = strings.NewReader(a.BuildCommand)
	cmd.Dir, cmd.Env = project, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	for _, vars := range []map[string]string{a.Env, a.Secrets} {
		for k, v := range vars {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	for lines := bufio.NewScanner(out); lines.Scan(); {
		if code, err := m.post(ctx, a, "logs", map[string]any{"stream": "stdout", "lines": []string{lines.Text()}}); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return code, err
		}
	}
	var ended *exec.ExitError
	if err := cmd.Wait(); err != nil && !errors.As(err, &ended) {
		return 0, err
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		r.ExitCode = code
		return 0, nil
	}
	results, err := match(project, a.ArtifactPaths)
	if err != nil {
		return 0, err
	}
	for _, f := range results {
		if code, err := m.putResult(ctx, a, f); err != nil {
			return code, err
		}
	}
	r.Status, r.ExitCode = "succeeded", 0
	return 0, nil
}

// fetchSource loads the source in two parts, as after a lost connection.
func (m *mac) fetchSource(ctx context.Context, a *assignment, dir, project string) error {
	archive, err := os.Create(filepath.Join(dir, "source.tar.gz"))
	if err != nil {
		return err
	}
	defer archive.Close()
	sum := sha256.New()
	half := a.SourceSize / 2
	for _, part := range []string{fmt.Sprintf("bytes=0-%d", half-1), fmt.Sprintf("bytes=%d-", half)} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.base+"/"+a.AttemptID+"/source", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+m.cred)
		req.Header.Set("Range", part)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("X-Iogrid-Sha256") != a.SourceSHA256 {
			resp.Body.Close()
			return fmt.Errorf("source: %d, checksum %q", resp.StatusCode, resp.Header.Get("X-Iogrid-Sha256"))
		}
		_, err = io.Copy(io.MultiWriter(archive, sum), resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
	}
	if hex.EncodeToString(sum.Sum(nil)) != a.SourceSHA256 {
		return errors.New("the source is damaged")
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	zr, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	for tr := tar.NewReader(zr); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg || !filepath.IsLocal(h.Name) {
			return fmt.Errorf("%q in the source", h.Name)
		}
		target := filepath.Join(project, h.Name)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY, h.FileInfo().Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, tr); err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
}

func (m *mac) putResult(ctx context.Context, a *assignment, path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	sum := sha256.New()
	size, err := io.Copy(sum, f)
	if err != nil {
		return 0, err
	}
	return m.deliver(ctx, http.MethodPut, "/"+a.AttemptID+"/artifacts/"+filepath.Base(path), func() (io.Reader, map[string]string) {
		_, _ = f.Seek(0, io.SeekStart)
		return io.NewSectionReader(f, 0, size), map[string]string{"X-Iogrid-Sha256": hex.EncodeToString(sum.Sum(nil))}
	})
}

// match returns the files below dir that a pattern names.
func match(dir string, patterns []string) (found []string, err error) {
	for _, p := range patterns {
		re := regexp.QuoteMeta(p)
		re = strings.ReplaceAll(re, `\*\*/`, `(.*/)?`)
		re = strings.ReplaceAll(re, `\*`, `[^/]*`)
		rx := regexp.MustCompile("^" + re + "$")
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			rel, _ := filepath.Rel(dir, path)
			if err == nil && !d.IsDir() && rx.MatchString(filepath.ToSlash(rel)) && !slices.Contains(found, path) {
				found = append(found, path)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return found, nil
}

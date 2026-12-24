package main

import (
	"archive/tar"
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
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// source is the packed project folder.
type source struct {
	path   string // a temporary file
	sha256 string
	size   int64
	files  int
}

// keyFilesError names the files that look like keys.
type keyFilesError struct{ files []string }

func (e *keyFilesError) Error() string {
	return "these files look like keys, logins, or lists of people's iPhones, so nothing was sent:\n    " + strings.Join(e.files, "\n    ") +
		"\n  Keep them here: name them in .gitignore, take those that are committed out of Git" +
		"\n  (git rm --cached FILE), and pass what the build needs with --secret." +
		"\n  Or send a file all the same: --allow-key-file PATH, in the GitHub action allow-key-files."
}

// pack writes the files that git would take from dir (all but the ignored ones,
// also those that are not committed) to a tar.gz. skip is a folder inside dir that
// is left out, allowed are files that may look like keys.
func pack(ctx context.Context, dir, skip string, allowed []string) (_ *source, err error) {
	names, err := listFiles(ctx, dir)
	if err != nil {
		return nil, err
	}
	if skip != "" {
		names = slices.DeleteFunc(names, func(n string) bool { return n == skip || strings.HasPrefix(n, skip+"/") })
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("there is no file to send in %s", dir)
	}
	var keys []string
	for _, n := range names {
		if slices.Contains(allowed, n) {
			continue
		}
		is, err := looksLikeKey(dir, n)
		if err != nil {
			return nil, err
		}
		if is {
			keys = append(keys, n)
		}
	}
	if len(keys) > 0 {
		return nil, &keyFilesError{keys}
	}

	f, err := os.CreateTemp("", "iogrid-source-*.tar.gz")
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	sum := sha256.New()
	zw, err := gzip.NewWriterLevel(io.MultiWriter(f, sum), gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(zw)
	for _, n := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := packFile(tw, dir, n); err != nil {
			return nil, err
		}
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		return nil, err
	}
	size, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	return &source{path: f.Name(), sha256: hex.EncodeToString(sum.Sum(nil)), size: size, files: len(names)}, nil
}

func packFile(tw *tar.Writer, dir, name string) error {
	full := filepath.Join(dir, filepath.FromSlash(name))
	info, err := os.Lstat(full)
	if err != nil {
		return err
	}
	link := ""
	if info.Mode()&fs.ModeSymlink != 0 {
		if link, err = os.Readlink(full); err != nil {
			return err
		}
	} else if !info.Mode().IsRegular() {
		return nil // a socket or a pipe
	}
	h, err := tar.FileInfoHeader(info, filepath.ToSlash(link))
	if err != nil {
		return err
	}
	// Nothing about the machine that packs it.
	h.Name, h.Uid, h.Gid, h.Uname, h.Gname = name, 0, 0, "", ""
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if link != "" {
		return nil
	}
	f, err := os.Open(full)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(tw, f)
	if err == nil && n != info.Size() {
		err = fmt.Errorf("it became smaller meanwhile")
	}
	if err != nil {
		return fmt.Errorf("packing %s: %w", name, err)
	}
	return nil
}

// listFiles returns the files below dir as git sees them, with forward slashes. A
// submodule, or another repository inside, is a folder in git's list and is listed
// on its own.
func listFiles(ctx context.Context, dir string) ([]string, error) {
	out, err := git(ctx, dir, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil && strings.Contains(err.Error(), "not a git repository") {
		// An empty repository beside the folder: only the .gitignore files count.
		tmp, terr := os.MkdirTemp("", "iogrid-git-*")
		if terr != nil {
			return nil, terr
		}
		defer os.RemoveAll(tmp)
		abs, aerr := filepath.Abs(dir)
		if aerr != nil {
			return nil, aerr
		}
		if _, err := git(ctx, tmp, nil, "init", "--quiet", "--bare", "."); err != nil {
			return nil, err
		}
		out, err = git(ctx, dir, []string{"GIT_DIR=" + tmp, "GIT_WORK_TREE=" + abs}, "ls-files", "-z", "--others", "--exclude-standard")
	}
	if err != nil {
		return nil, err
	}
	var files []string
	for _, n := range strings.Split(string(out), "\x00") {
		n = strings.TrimSuffix(n, "/")
		if n == "" || n == "." { // the folder itself: a submodule that was never fetched
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(n)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue // deleted, but still in git's index
		case err != nil:
			return nil, err
		case !info.IsDir():
			files = append(files, n)
			continue
		}
		inner, err := listFiles(ctx, filepath.Join(dir, filepath.FromSlash(n)))
		if err != nil {
			return nil, err
		}
		for _, i := range inner {
			files = append(files, path.Join(n, i))
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil // a file with a merge conflict is listed three times
}

func git(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "LC_ALL=C"), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("git is needed to read .gitignore, and it is not installed")
	}
	if err != nil {
		return nil, fmt.Errorf("git %s in %s: %w: %s", args[0], dir, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

var (
	// A provisioning profile, and what cmd/adhoc keeps, hold the numbers or the names of iPhones.
	keyNames = regexp.MustCompile(`(?i)(\.(p8|p12|pfx|jks|keystore|mobileprovision|provisionprofile)|(^|/)(apple-says\.txt|[^/]*adhoc-plan[^/]*\.json)|(^|/)(id_(rsa|dsa|ecdsa|ed25519)|\.netrc|\.env(\..+)?))$`)
	// An example of an .env file has no values, and the debug key that React Native puts
	// into every project is the same for all.
	publicNames = regexp.MustCompile(`(?i)(\.env\.(example|sample|template|dist)|(^|/)android/app/debug\.keystore)$`)
	// With content, so that code which only looks for the first line is none.
	pemKey = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----\s+([A-Za-z-]+: .*\s+)*[A-Za-z0-9+/=]{32}`)
)

func looksLikeKey(dir, name string) (bool, error) {
	if keyNames.MatchString(name) && !publicNames.MatchString(name) {
		return true, nil
	}
	full := filepath.Join(dir, filepath.FromSlash(name))
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return false, err
	}
	raw, err := os.ReadFile(full)
	return pemKey.Match(raw) || isAdhocPlan(name, raw), err
}

// isAdhocPlan reports whether a file is a plan of cmd/adhoc, whatever its name is.
func isAdhocPlan(name string, raw []byte) bool {
	var plan struct {
		Devices []string
		Apps    []struct{ Identifier, Profile string }
	}
	return strings.EqualFold(path.Ext(name), ".json") && json.Unmarshal(raw, &plan) == nil &&
		len(plan.Devices) > 0 && len(plan.Apps) > 0 && plan.Apps[0].Identifier != "" && plan.Apps[0].Profile != ""
}

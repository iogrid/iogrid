package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const isInGit = " lies inside of a Git work tree, so the next commit or build could publish it. Take a folder outside of every repository"

// inGit reports whether a path is inside of a Git work tree, of any repository. The path need
// not exist yet. If that cannot be found out, it is.
func inGit(path string) bool {
	path, err := filepath.Abs(path)
	if err != nil {
		return true
	}
	// Where it really is: a link may lead into a work tree. What does not exist is no link.
	for rest := ""; ; {
		real, err := filepath.EvalSymlinks(path)
		if err == nil {
			path = filepath.Join(real, rest)
			break
		}
		if !errors.Is(err, fs.ErrNotExist) || path == filepath.Dir(path) {
			return true
		}
		if _, err := os.Lstat(path); err == nil {
			return true // a link to something that is not there
		}
		path, rest = filepath.Dir(path), filepath.Join(filepath.Base(path), rest)
	}
	for dir := path; ; dir = filepath.Dir(dir) {
		// A folder, or in a second work tree and in a submodule a file.
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

// checkOut wants a folder that is not there yet, or an empty one. The certificate of an earlier run
// has the same name as a new one: somebody could take it for that when this run stops.
func checkOut(dir string) error {
	if inGit(dir) {
		return errors.New("--out" + isInGit)
	}
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return errors.New("--out is no folder that can be read")
	case len(entries) > 0:
		return errors.New("the folder of --out is not empty. What an earlier run has left there could be taken for a result of this one: name a new folder")
	}
	return nil
}

// writePrivate puts a file into dir that only its owner can read, whole or not at all.
func writePrivate(dir, name string, content []byte) error {
	failed := func() error { return fmt.Errorf("%s could not be written to the folder of --out", name) }
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return failed()
	}
	f, err := os.CreateTemp(dir, ".new-*") // mode 600
	if err != nil {
		return failed()
	}
	_, err = f.Write(content)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return failed()
	}
	return nil
}

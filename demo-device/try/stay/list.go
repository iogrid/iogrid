package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// listed is list, with the rights that it needs.
var listed = func(part keep.Part) (string, error) { return list(part), nil }

// compare looks whether anything that comes out of the last package is another thing than in the phone that has just ended.
func (t *trial) compare() {
	from := time.Now()
	was, is, err := t.both()
	if err != nil {
		t.verdict(false, "the package does not come out again: %v", err)
		return
	}
	t.say("unpacked in %.1f s", time.Since(from).Seconds())
	things, differ, out := 0, 0, 0
	for i := range was {
		a, err := listed(was[i])
		b, wrong := listed(is[i])
		if err := errors.Join(err, wrong); err != nil {
			t.verdict(false, "%v", err)
			return
		}
		all, there := lines(a), lines(b)
		things += len(there)
		for name, what := range all {
			switch {
			case strings.HasPrefix(what, "out"):
				if out++; out <= 20 {
					t.say("in no package: %s %s", name, what)
				}
			case there[name] != what:
				if differ++; differ <= 20 {
					t.say("%s was  %s", name, what)
					t.say("%s is   %s", name, there[name])
				}
			}
		}
		for name := range there {
			if _, is := all[name]; !is {
				differ++
				t.say("%s was not there", name)
			}
		}
	}
	t.verdict(differ == 0 && things > 10, "owner, rights, attributes, time and content are as they were: %d things, %d of them differ, %d in no package", things, differ, out)
}

func lines(s string) map[string]string {
	all := map[string]string{}
	for line := range strings.Lines(s) {
		name, what, _ := strings.Cut(strings.TrimSpace(line), "\t")
		all[name] = what
	}
	return all
}

// ofThisMac are attributes that macOS writes about this Mac. No package has them.
var ofThisMac = []string{"com.apple.provenance", "com.apple.quarantine", "com.apple.macl", "com.apple.rootless", "com.apple.ResourceFork", "com.apple.decmpfs"}

// list says all about each thing in a part, but for what is in no package.
func list(part keep.Part) string {
	var all strings.Builder
	out := bufio.NewWriter(&all)
	first := map[uint64]string{}
	_ = filepath.WalkDir(part.Folder, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			fmt.Fprintf(out, "%q\t%v\n", path, err)
			return nil
		}
		name, _ := filepath.Rel(part.Folder, path)
		if part.Leaves != nil && part.Leaves(name) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		s := info.Sys().(*syscall.Stat_t)
		what := fmt.Sprintf("%v %d:%d", info.Mode(), s.Uid, s.Gid)
		switch info.Mode().Type() {
		case 0:
			if one := first[s.Ino]; one != "" {
				fmt.Fprintf(out, "%q\tthe same file as %q\n", name, one)
				return nil
			}
			first[s.Ino] = name
			sum := sha256.New()
			if f, err := os.Open(path); err == nil {
				_, _ = io.Copy(sum, f)
				_ = f.Close()
			}
			what += fmt.Sprintf(" %d bytes %.8x", info.Size(), sum.Sum(nil))
		case fs.ModeSymlink:
			to, _ := os.Readlink(path)
			what = fmt.Sprintf("link %d:%d to %s", s.Uid, s.Gid, to)
			if !part.LeadsIn(name, to) {
				what = "out: " + what
			}
			fmt.Fprintf(out, "%q\t%s\n", name, what)
			return nil
		case fs.ModeDir:
		default:
			fmt.Fprintf(out, "%q\tout: %s\n", name, what)
			return nil
		}
		what += " " + info.ModTime().UTC().Format(time.RFC3339Nano)
		names := make([]byte, 64<<10)
		n, _ := unix.Llistxattr(path, names)
		var each []string
		for one := range bytes.SplitSeq(names[:max(n, 0)], []byte{0}) {
			if len(one) > 0 && !slices.Contains(ofThisMac, string(one)) {
				value := make([]byte, 64<<10)
				n, _ := unix.Lgetxattr(path, string(one), value)
				each = append(each, fmt.Sprintf("%s=%x", one, value[:max(n, 0)]))
			}
		}
		slices.Sort(each)
		fmt.Fprintf(out, "%q\t%s %s\n", name, what, strings.Join(each, " "))
		return nil
	})
	_ = out.Flush()
	return all.String()
}

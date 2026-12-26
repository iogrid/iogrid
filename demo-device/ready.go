package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What only Apple's compiler makes (sources) can lie in the kit ready-made, so that nobody waits for it. An order of our own makes it in a
// machine of its own (programs.sh), never one that has run the app of a stranger, and programs.lock says by its checksum which one it is.

// readyFolder lies beside the sources in the kit, and madeOf in it.
const (
	readyFolder = "programs"
	madeOf      = "made.json"
)

// made says from what these programs were made, and where.
type made struct {
	Sum   string `json:"sum"`   // sumOf the sources
	MacOS string `json:"macos"` // they run on this one and on a later one
	Xcode string `json:"xcode"`
}

// sumOf the sources in this folder and of the way they are compiled.
func sumOf(folder string) (string, error) {
	sum := sha256.New()
	for _, s := range sources {
		raw, err := os.ReadFile(filepath.Join(folder, s.file))
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(sum, "%q %q %d\n%s\n", s.program, s.how, len(raw), raw)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// takeReady puts the programs of the kit where compile would put them: all of them, or none. The error says why not, and is fs.ErrNotExist
// when the kit has none.
func takeReady(ctx context.Context, from, to string) error {
	raw, err := os.ReadFile(filepath.Join(from, readyFolder, madeOf))
	if err != nil {
		return err
	}
	var m made
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("%s: %w", madeOf, err)
	}
	if is, err := sumOf(from); err != nil {
		return err
	} else if is != m.Sum {
		return errors.New("they are from other sources")
	}
	is, err := run(ctx, 10*time.Second, "", "sw_vers", "-productVersion")
	if err != nil {
		return err
	}
	if is = strings.TrimSpace(is); !notBefore(is, m.MacOS) {
		return fmt.Errorf("they were made on macOS %q, and this is %q", m.MacOS, is)
	}
	folder, err := filepath.Abs(filepath.Join(from, readyFolder))
	if err != nil {
		return err
	}
	for _, s := range sources {
		if _, err := os.Stat(filepath.Join(folder, s.program)); err != nil {
			return fmt.Errorf("one is missing: %v", err) // not %w: it is not the kit that has none
		}
	}
	for _, s := range sources { // no copies: what was written just now does not start while another child of ours may have it open
		if err := os.Symlink(filepath.Join(folder, s.program), filepath.Join(to, s.program)); err != nil {
			return err
		}
	}
	return nil
}

// notBefore compares versions like 26.6.2. What is none is before everything.
func notBefore(is, needed string) bool {
	numbers := func(version string) (all []int) {
		for one := range strings.SplitSeq(version, ".") {
			n, err := strconv.Atoi(one)
			if err != nil {
				return nil
			}
			all = append(all, n)
		}
		return all
	}
	a, b := numbers(is), numbers(needed)
	return len(a) > 0 && len(b) > 0 && slices.Compare(a, b) >= 0
}

// makeReady is this program as `demo-device --programs <folder>`, in that machine of its own.
func makeReady(ctx context.Context, from, to string) error {
	sum, err := sumOf(from)
	if err != nil {
		return err
	}
	macOS, err := run(ctx, 10*time.Second, "", "sw_vers", "-productVersion")
	xcode, err2 := run(ctx, time.Minute, "", "xcodebuild", "-version")
	if err := errors.Join(err, err2, os.MkdirAll(to, 0o755)); err != nil {
		return err
	}
	for _, s := range sources {
		if err := s.compile(ctx, from, to, "build"); err != nil {
			return err
		}
	}
	about, err := json.MarshalIndent(made{Sum: sum, MacOS: strings.TrimSpace(macOS), Xcode: strings.Join(strings.Fields(xcode), " ")}, "", "  ")
	return errors.Join(err, os.WriteFile(filepath.Join(to, madeOf), append(about, '\n'), 0o644))
}

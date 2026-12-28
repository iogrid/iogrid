package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// What the visitor's window shows is about 400 points wide; two thirds of an iPhone's own size are
// sharp on it, and cost a third of the time of the whole one.
const (
	longestSide = 1744
	perSecond   = 30
)

// screen is the program screen/screen.swift: pictures come out of it, touches and keys go in.
type screen struct {
	cmd *exec.Cmd
	mu  sync.Mutex
	in  io.WriteCloser
}

// source is one of our programs that are compiled on the machine. The trial takes the same list (mac_test.go).
type source struct {
	file    string
	program string
	report  string // what the compiler said
	how     []string
}

var sources = []source{
	{"screen.swift", "screen", "compile.txt", []string{"--sdk", "macosx", "swiftc", "-O"}},
	{"sign.m", "sign", "compile-sign.txt", []string{"--sdk", "iphonesimulator", "clang", "-O2", "-fobjc-arc", "-target", "arm64-apple-ios17.0-simulator",
		"-framework", "Foundation", "-framework", "UIKit", "-framework", "CoreGraphics"}},
	{lettersSource, "letters", "compile-letters.txt", []string{"--sdk", "iphonesimulator", "swiftc", "-O", "-target", "arm64-apple-ios17.0-simulator"}},
}

const lettersSource = "letters.swift"

// compile makes a program with the Xcode of this machine. So no program that somebody else has built lies in the
// repository, and it always fits the simulator beside it. All that the compiler says goes into a report; the error has its
// first one.
func (s source) compile(ctx context.Context, from, to, reports string) error {
	out, wrong, err := runAll(ctx, 10*time.Minute, "", "xcrun", append(slices.Clone(s.how), filepath.Join(from, s.file), "-o", filepath.Join(to, s.program))...)
	whole := wrong + out
	if kept := errors.Join(os.MkdirAll(reports, 0o755), os.WriteFile(filepath.Join(reports, s.report), []byte(whole), 0o644)); kept != nil {
		log.Printf("what the compiler said could not be kept: %v", kept)
	}
	if err != nil {
		return fmt.Errorf("%s does not compile: %w: %s", s.file, err, firstError(whole))
	}
	return nil
}

var (
	missingSymbol = regexp.MustCompile(`(?m)^ +"(.+)", referenced from:`)
	compilerError = regexp.MustCompile(`(?m)^\S.*: (?:fatal )?error: .*$`)
)

// firstError finds the first line that names a mistake. After the linker the compiler says only that it has failed.
func firstError(said string) string {
	if missing := missingSymbol.FindAllStringSubmatch(said, -1); len(missing) > 0 {
		return fmt.Sprintf("the linker does not find %s (missing: %d)", missing[0][1], len(missing))
	}
	for line := range strings.Lines(said) {
		if strings.HasPrefix(line, "ld: ") && !strings.HasPrefix(line, "ld: warning") {
			return strings.TrimSpace(line)
		}
	}
	all := compilerError.FindAllString(said, -1)
	if len(all) == 0 {
		return tail(said, 400)
	}
	return fmt.Sprintf("%s (errors: %d)", all[0], len(all))
}

// heard is what the screen says beside its pictures: ready, that nothing is on the glass but the clock or that something is
// again, or a new form.
type heard struct {
	Ready bool  `json:"ready"`
	Dark  *bool `json:"dark"`
	wire.Form
}

// screenTime is how long it may need until it is ready.
var screenTime = 5 * time.Minute // another one in tests

// startScreen starts it and returns when it knows the screen of the phone; iOS may still be starting then.
// on gets each picture, and said what else it says, one after the other.
func startScreen(ctx context.Context, program, udid string, longest, kbps int, said func(heard), on func(kind byte, key bool, data []byte)) (*screen, <-chan error, error) {
	cmd := exec.CommandContext(ctx, program, udid, strconv.Itoa(longest), strconv.Itoa(perSecond), strconv.Itoa(kbps))
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 2 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	s := &screen{cmd: cmd, in: in}
	ready := make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		err := listen(out, func(h heard) {
			if h.Ready {
				close(ready)
			} else {
				said(h)
			}
		}, on)
		_ = in.Close()
		if code := cmd.Wait(); code != nil {
			err = code
		}
		ended <- fmt.Errorf("the screen program has ended: %w", err)
	}()
	select {
	case <-ready:
		return s, ended, nil
	case err := <-ended:
		return nil, nil, err
	case <-time.After(screenTime):
		_ = cmd.Process.Kill()
		return nil, nil, fmt.Errorf("the screen program is not ready after %v: %w", screenTime, <-ended)
	}
}

// listen reads its output: [length, 4 bytes][kind][flags][data].
func listen(out io.Reader, said func(heard), on func(kind byte, key bool, data []byte)) error {
	const most = 16 << 20
	head := make([]byte, 6)
	for {
		if _, err := io.ReadFull(out, head); err != nil {
			return err
		}
		size := binary.BigEndian.Uint32(head)
		if size < 2 || size > most {
			return fmt.Errorf("a picture of %d bytes", size)
		}
		data := make([]byte, size-2)
		if _, err := io.ReadFull(out, data); err != nil {
			return err
		}
		switch kind := head[4]; kind {
		case wire.H264, wire.JPEG:
			on(kind, head[5]&1 != 0, data)
		case 3:
			var h heard
			if err := json.Unmarshal(data, &h); err != nil {
				return err
			}
			said(h)
		}
	}
}

// tell gives an order, one line. An error is not reported here: then the program has ended, and
// that is heard at its output.
func (s *screen) tell(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = fmt.Fprintf(s.in, format+"\n", args...)
}

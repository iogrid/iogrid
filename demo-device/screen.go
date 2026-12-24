package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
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

// compile makes the program with the Xcode of this machine. So no program that somebody else has
// built lies in the repository, and it always fits the simulator beside it.
func compile(ctx context.Context, source, to string) error {
	_, err := run(ctx, 10*time.Minute, "", "xcrun", "--sdk", "macosx", "swiftc", "-O", source, "-o", to)
	return err
}

// heard is what the screen says beside its pictures: ready, or a new form.
type heard struct {
	Ready bool `json:"ready"`
	wire.Form
}

// startScreen starts it and returns when it can take touches. on gets each picture, and said each
// new form, one after the other.
func startScreen(ctx context.Context, program, udid string, kbps int, said func(wire.Form), on func(kind byte, key bool, data []byte)) (*screen, <-chan error, error) {
	cmd := exec.CommandContext(ctx, program, udid, strconv.Itoa(longestSide), strconv.Itoa(perSecond), strconv.Itoa(kbps))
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
				said(h.Form)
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
	case <-time.After(time.Minute):
		_ = cmd.Process.Kill()
		return nil, nil, fmt.Errorf("the screen program is not ready after a minute: %w", <-ended)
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

package android

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

// Glass is what is on the glass now: RGBA, with Stride bytes from one row to the next. The pixels are good only during the call that
// brings them.
type Glass struct {
	Width, Height, Stride int
	Pixels                []byte
}

// Seen gets what our program in the phone sees (android/src/.../Eye.java), one after the other.
type Seen struct {
	Glass func(Glass)
	Front func(component string) // the activity that is in front now
	Alive func(bool)             // the app of Eye.App runs, or not
}

// Eye is that program, and with it our hand on the glass.
type Eye struct {
	Ended <-chan error // one, when it has ended; also when ctx did it

	mu sync.Mutex
	in io.WriteCloser

	asked  int // for the texts (texts.go): the number of the last question
	answer chan<- string
}

var eyeTime = 30 * time.Second // until it sees; another one in tests

// Look starts it and returns when it sees.
func (p *Phone) Look(ctx context.Context, seen Seen) (*Eye, error) {
	file, err := os.Open(p.glassFile())
	if err != nil {
		return nil, err
	}
	pixels, err := syscall.Mmap(int(file.Fd()), 0, int(p.most()), syscall.PROT_READ, syscall.MAP_SHARED)
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("the pictures of the phone: %w", err)
	}
	cmd := exec.CommandContext(ctx, "adb", "-s", Serial, "shell", "-T", "export CLASSPATH="+share+"/"+ourAPK+"; "+
		"exec app_process / "+ours+".Eye "+share+"/glass")
	cmd.WaitDelay = 2 * time.Second
	var wrong bytes.Buffer
	cmd.Stderr = &wrong
	in, inErr := cmd.StdinPipe()
	out, outErr := cmd.StdoutPipe()
	if err := errors.Join(inErr, outErr); err != nil {
		return nil, errors.Join(err, syscall.Munmap(pixels))
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(err, syscall.Munmap(pixels))
	}
	ended := make(chan error, 1)
	e := &Eye{Ended: ended, in: in}
	ready := make(chan struct{})
	go func() {
		err := e.listen(out, pixels, seen, sync.OnceFunc(func() { close(ready) }), p.Log)
		_ = in.Close()
		if code := cmd.Wait(); code != nil {
			err = code
		}
		_ = syscall.Munmap(pixels)
		ended <- fmt.Errorf("our program in the phone has ended: %w: %s", err, command.Tail(wrong.String(), 400))
	}()
	select {
	case <-ready:
		return e, nil
	case err := <-ended:
		return nil, err
	case <-time.After(eyeTime):
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("our program in the phone sees nothing after %v: %w", eyeTime, <-ended)
	}
}

// listen reads its lines until there are no more.
func (e *Eye) listen(out io.Reader, pixels []byte, seen Seen, ready func(), log func(string, ...any)) error {
	faults := 0
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 8<<20) // the texts of a long page are one line
	for lines.Scan() {
		what, rest, _ := strings.Cut(lines.Text(), " ")
		switch what {
		case "ready":
			ready()
		case "picture":
			g, err := glass(rest, pixels)
			if err != nil {
				return err
			}
			seen.Glass(g)
			e.tell("next")
		case "front":
			seen.Front(rest)
		case "alive":
			seen.Alive(rest == "1")
		case "texts":
			e.answers(rest)
		case "fault":
			if faults++; faults <= 20 {
				log("our program in the phone: %s", command.Tail(rest, 300))
			}
		}
	}
	if err := lines.Err(); err != nil {
		return err
	}
	return io.EOF
}

func glass(said string, pixels []byte) (Glass, error) {
	var n [3]int
	words := strings.Fields(said)
	for i := range n {
		if len(words) == len(n) {
			n[i], _ = strconv.Atoi(words[i])
		}
	}
	g := Glass{Width: n[0], Height: n[1], Stride: n[2]}
	size := g.Stride*(g.Height-1) + 4*g.Width // Android leaves the room behind the last row out
	if g.Width <= 0 || g.Height <= 0 || g.Stride < 4*g.Width || size > len(pixels) {
		return Glass{}, fmt.Errorf("a picture that is none: %q", command.Tail(said, 60))
	}
	g.Pixels = pixels[:size]
	return g, nil
}

// tell gives an order. When it has ended that is heard at Ended.
func (e *Eye) tell(format string, args ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, _ = fmt.Fprintf(e.in, format+"\n", args...)
}

// App says which app Alive is about.
func (e *Eye) App(name string) { e.tell("app %s", name) }

// Touch moves a finger, 0 or 1. phase: down, move, up. x and y are parts of the picture.
func (e *Eye) Touch(phase string, finger int, x, y float64) {
	e.tell("touch %s %d %.5f %.5f", phase, finger, x, y)
}

// Key presses a key of Android.
func (e *Eye) Key(code int) { e.tell("key %d", code) }

// Clear empties the field that has the cursor, as somebody does it with a keyboard: all of it is selected, and goes. Where no field has the
// cursor an app may take these two keys for something else.
func (e *Eye) Clear() {
	e.tell("key %d %d", 29, 0x1000) // the letter A with Ctrl held
	e.Key(Delete)
}

// Text types a text without ends of lines.
func (e *Eye) Text(text string) { e.tell("text %x", text) }

// The keys that a visitor has (KeyEvent.java).
const (
	Home  = 3
	Back  = 4
	Up    = 19
	Down  = 20
	Left  = 21
	Right = 22
	Tab   = 61
	Enter = 66
	// Delete takes the letter before the cursor away.
	Delete = 67
	Escape = 111
)

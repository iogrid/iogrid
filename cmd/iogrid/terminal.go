package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

func isTerminal(f *os.File) bool {
	about, err := f.Stat()
	return err == nil && about.Mode()&os.ModeCharDevice != 0
}

// askHidden asks a person at the terminal for the value of a setting. Nobody sees what is
// typed: where the terminal cannot do that, nothing is asked.
func askHidden(ctx context.Context, name string) (string, error) {
	missing := usagef("--set %s: there is no environment variable %s", name, name)
	if !isTerminal(os.Stdin) || !isTerminal(os.Stderr) {
		return "", missing
	}
	stty := func(how string) error {
		cmd := exec.Command("stty", how)
		cmd.Stdin = os.Stdin
		return cmd.Run()
	}
	if stty("-echo") != nil {
		return "", missing
	}
	defer func() {
		_ = stty("echo")
		fmt.Fprintln(os.Stderr)
	}()
	fmt.Fprintf(os.Stderr, "iogrid: the value of %s (nobody sees what you type): ", name)
	type answer struct {
		text string
		err  error
	}
	typed := make(chan answer, 1)
	go func() {
		text, err := bufio.NewReader(os.Stdin).ReadString('\n')
		typed <- answer{strings.TrimRight(text, "\r\n"), err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case a := <-typed:
		return a.text, a.err
	}
}

// The way of a program until it is ready.
var programSteps = []struct{ state, text string }{
	{"waiting", "waits for a computer"},
	{"fetching", "the computer fetches the image"},
	{"starting", "it starts"},
	{"ready", "ready"},
}

// stepLine shows at which step a program is: on a terminal one line that moves, elsewhere a
// line for each step.
type stepLine struct {
	to    io.Writer
	moves bool
	since time.Time
	last  string
	drawn bool
}

func newStepLine(to *os.File) *stepLine {
	return &stepLine{to: to, moves: isTerminal(to), since: time.Now()}
}

func (s *stepLine) show(p *programView) {
	step, text := 0, p.State
	for i, one := range programSteps {
		if one.state == p.State {
			step, text = i+1, one.text
		}
	}
	if step == 0 {
		return
	}
	if p.State == "waiting" && p.Reason != "" {
		text += ": " + strings.TrimRight(p.Reason, ".")
	}
	if p.State+text != s.last {
		s.last = p.State + text
		if !s.moves {
			fmt.Fprintf(s.to, "iogrid: %d of %d: %s\n", step, len(programSteps), text)
		}
	}
	if s.moves {
		const width = 20
		full := width * step / len(programSteps)
		passed := time.Since(s.since).Round(time.Second)
		fmt.Fprintf(s.to, "\r\x1b[K[%s%s] %d of %d: %s, %d:%02d", strings.Repeat("#", full), strings.Repeat("-", width-full),
			step, len(programSteps), text, int(passed.Minutes()), int(passed.Seconds())%60)
		s.drawn = true
	}
}

// end takes the line away.
func (s *stepLine) end() {
	if s.drawn {
		fmt.Fprint(s.to, "\r\x1b[K")
		s.drawn = false
	}
}

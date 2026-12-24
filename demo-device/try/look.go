package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// look writes down what the app, the keyboard (kbd, InputUI) and the home screen of the phone do at this
// moment, function by function, and what app and keyboard have said in the last half minute. It is
// called when an answer is missing, and takes some seconds.
func (v *visitor) look(missing string) {
	if v.looks == 6 {
		return // they say the same, and each takes time
	}
	v.looks++
	folder := filepath.Join(v.folder, "look")
	_ = os.MkdirAll(folder, 0o755)
	name := func(what string) string {
		return filepath.Join(folder, fmt.Sprintf("%d-%s-%s.txt", v.looks, missing, what))
	}
	fmt.Fprintf(os.Stderr, "try: +%.0f s: no %q for 5 s: %s\n", time.Since(v.from).Seconds(), missing, name("..."))
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var all sync.WaitGroup
	keep := func(what string, command ...string) {
		all.Go(func() {
			cmd := exec.CommandContext(ctx, command[0], command[1:]...)
			cmd.WaitDelay = time.Second
			said, err := cmd.CombinedOutput()
			if most := 1 << 20; len(said) > most {
				said = said[len(said)-most:]
			}
			if err != nil {
				said = fmt.Appendf(said, "\n%v\n", err)
			}
			_ = os.WriteFile(name(what), said, 0o644)
		})
	}
	for _, program := range []string{"Probe", "kbd", "InputUI", "SpringBoard"} {
		pid, err := exec.CommandContext(ctx, "pgrep", "-n", "-x", program).Output()
		if err != nil {
			_ = os.WriteFile(name(program), []byte("it does not run\n"), 0o644)
			continue
		}
		keep(program, "sudo", "-n", "sample", strings.TrimSpace(string(pid)), "2", "-mayDie", "-file", "/dev/stdout")
	}
	keep("log", "xcrun", "simctl", "spawn", "booted", "log", "show", "--last", "30s", "--style", "compact",
		"--predicate", `process == "Probe" OR process == "kbd" OR process == "InputUI"`)
	all.Wait()
}

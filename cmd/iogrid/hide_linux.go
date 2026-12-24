package main

import "syscall"

// hide keeps other programs of the same user from reading what this one has in memory and
// what it was started with, /proc/<pid>/environ: os.Unsetenv changes only our copy. It
// also means that a crash leaves no core file. What we start is not affected.
func hide() {
	_, _, _ = syscall.Syscall(syscall.SYS_PRCTL, syscall.PR_SET_DUMPABLE, 0, 0)
}

//go:build linux

// inside is our program in the phone's container (internal/android/close.go):
//
//	inside begin <program> <argument>...   closes the way past every network, and becomes that program
//	inside kernel                          says whether that way is closed for whoever starts this
//	inside network <address:port>...       says which of these places can be reached from here, and whether root can be had
//	inside word <file> (<name> <was> <value>)...  changes words in the settings of an app, before Android has begun
//
// kernel and network say one line for each thing: "open <what>" or "shut <what>". Before them "works", when this program has reached something
// that is open for sure: one that reaches nothing at all would prove nothing.
//
// It is a program of its own because it has to run inside Android, which has none of the libraries of the machine, and also before Android's own
// programs can: those need a loader that Android brings while it starts.
package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const most = 2 * time.Second

func main() {
	args := os.Args[1:]
	switch {
	case len(args) > 1 && args[0] == "begin":
		fmt.Fprintln(os.Stderr, "inside:", begin(args[1:]))
		os.Exit(1)
	case len(args) == 1 && args[0] == "kernel":
		kernel()
	case len(args) > 1 && args[0] == "network":
		network(args[1:])
	case len(args) > 2 && len(args)%3 == 2 && args[0] == "word":
		if err := word(args[1], args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "inside:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: inside begin <program> <argument>... | kernel | network <address:port>... | word <file> (<name> <was> <value>)...")
		os.Exit(2)
	}
}

// begin takes sockets of one family from this process and from all that come from it, for good: those from machine to machine. adb listens
// on such a one as well as on its port (Android 14, daemon/main.cpp), and so does whoever steers this machine from outside. No rule of a
// firewall sees them. The second way to a socket is closed with it: Android gives io_uring to no app anyway.
//
// Docker does the same for a container from a file, but not for a privileged one (moby, daemon/seccomp_linux.go), and Android needs that.
func begin(program []string) error {
	arch := uint32(unix.AUDIT_ARCH_AARCH64)
	if runtime.GOARCH == "amd64" {
		arch = unix.AUDIT_ARCH_X86_64
	}
	const (
		load  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		equal = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		done  = unix.BPF_RET | unix.BPF_K
		no    = unix.SECCOMP_RET_ERRNO

		number, platform, firstArgument = 0, 4, 16 // in struct seccomp_data
	)
	rule := []unix.SockFilter{
		{Code: load, K: platform},
		{Code: equal, K: arch, Jf: 7}, // no program for another processor
		{Code: load, K: number},
		{Code: equal, K: unix.SYS_IO_URING_SETUP, Jt: 5},
		{Code: equal, K: unix.SYS_SOCKET, Jf: 3},
		{Code: load, K: firstArgument},
		{Code: equal, K: unix.AF_VSOCK, Jf: 1},
		{Code: done, K: no | uint32(unix.EAFNOSUPPORT)},
		{Code: done, K: unix.SECCOMP_RET_ALLOW},
		{Code: done, K: no | uint32(unix.ENOSYS)},
	}
	// It counts for this one thread, and that is the one that becomes the program.
	runtime.LockOSThread()
	of := unix.SockFprog{Len: uint16(len(rule)), Filter: &rule[0]}
	if err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&of)), 0, 0); err != nil {
		return fmt.Errorf("the kernel does not take the rule: %w", err)
	}
	return fmt.Errorf("%s does not begin: %w", program[0], syscall.Exec(program[0], program, os.Environ()))
}

// word changes strings that are there already: each name that has the one word gets the other. The file stays the same one, with its owner and its
// rights: the app has to read it.
func word(file string, changes []string) error {
	// Somebody has ended the app while it wrote this file. Android then goes on with the one from before, and throws this one away.
	if _, err := os.Stat(file + ".bak"); err == nil {
		file += ".bak"
	}
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) { // a phone that is new
		return nil
	}
	if err != nil {
		return err
	}
	text := string(raw)
	for one := range slices.Chunk(changes, 3) {
		begins := `<string name="` + one[0] + `">`
		before, rest, is := strings.Cut(text, begins)
		now, after, ends := strings.Cut(rest, "</string>")
		if !is || !ends {
			return fmt.Errorf("%s does not have %s", file, one[0])
		}
		if now == one[1] {
			text = before + begins + one[2] + "</string>" + after
		}
	}
	if text == string(raw) {
		return nil
	}
	return os.WriteFile(file, []byte(text), 0o600)
}

func kernel() {
	if fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0); err == nil {
		_ = unix.Close(fd)
		fmt.Println("works")
	}
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM, 0)
	if err == nil {
		_ = unix.Close(fd)
	}
	say(!errors.Is(err, unix.EAFNOSUPPORT), "the way from machine to machine")
}

func network(places []string) {
	if own, err := net.Listen("tcp", "127.0.0.1:0"); err == nil && connects(own.Addr().String()) {
		fmt.Println("works")
	}
	open := make([]bool, len(places))
	var all sync.WaitGroup
	for i, place := range places {
		all.Go(func() { open[i] = connects(place) })
	}
	all.Wait()
	for i, place := range places {
		say(open[i], place)
	}
	say(root(), "root")
}

func connects(place string) bool {
	conn, err := net.DialTimeout("tcp", place, most)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// root says whether this user can become the one who may do everything.
func root() bool {
	for _, su := range []string{"/system/xbin/su", "/system/bin/su", "/sbin/su"} {
		for _, args := range [][]string{{"0", "/system/bin/id", "-u"}, {"-c", "/system/bin/id -u"}} {
			if said, err := exec.Command(su, args...).Output(); err == nil && strings.TrimSpace(string(said)) == "0" {
				return true
			}
		}
	}
	return false
}

func say(open bool, what string) {
	word := "shut"
	if open {
		word = "open"
	}
	fmt.Println(word, what)
}

//go:build linux

package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// This test program is `inside` as well. A user who is not root may lay such a rule once he can gain no rights any more; in the
// phone it is root that lays it.
func TestMain(m *testing.M) {
	if os.Getenv("AS_INSIDE") == "" {
		os.Exit(m.Run())
	}
	runtime.LockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		panic(err)
	}
	if os.Args[1] == "ring" {
		var parameters [120]byte
		_, _, err := unix.Syscall(unix.SYS_IO_URING_SETUP, 1, uintptr(unsafe.Pointer(&parameters)), 0)
		fmt.Println(err)
		os.Exit(0)
	}
	main()
	os.Exit(0)
}

func inside(t *testing.T, args ...string) (string, error) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i, arg := range args {
		if arg == "SELF" {
			args[i] = self
		}
	}
	cmd := exec.Command(self, args...)
	cmd.Env = append(os.Environ(), "AS_INSIDE=yes")
	said, err := cmd.CombinedOutput()
	return string(said), err
}

func TestWord(t *testing.T) {
	file := t.TempDir() + "/its.xml"
	const was = "<map>\n    <int name=\"n\" value=\"2\" />\n    <string name=\"grid\">6_by_5</string>\n    <string name=\"other\">6_by_5</string>\n</map>\n"
	if err := os.WriteFile(file, []byte(was), 0o640); err != nil {
		t.Fatal(err)
	}
	if said, err := inside(t, "word", file, "grid", "6_by_5", "4_by_4", "other", "5_by_5", "4_by_4"); err != nil || said != "" {
		t.Errorf("%v, %q", err, said)
	}
	is, _ := os.ReadFile(file)
	if about, err := os.Stat(file); err != nil || about.Mode() != 0o640 || string(is) != strings.Replace(was, "6_by_5", "4_by_4", 1) {
		t.Errorf("%v, %v:\n%s", err, about.Mode(), is)
	}
	for _, args := range [][]string{{"word", file, "none", "6_by_5", "4_by_4"}, {"word", file, "other", "6_by_5", "4_by_4", "none", "6_by_5", "4_by_4"}, {"word", file, "other", "6_by_5"}} {
		if said, err := inside(t, args...); err == nil || said == "" {
			t.Errorf("%v: it says %q", args, said)
		}
	}
	if now, _ := os.ReadFile(file); string(now) != string(is) {
		t.Errorf("it is changed all the same:\n%s", now)
	}
	// An app that was ended while it wrote has two files, and Android goes on with the older one.
	if err := os.WriteFile(file+".bak", []byte(was), 0o640); err != nil {
		t.Fatal(err)
	}
	if said, err := inside(t, "word", file, "grid", "6_by_5", "5_by_5"); err != nil || said != "" {
		t.Errorf("%v, %q", err, said)
	}
	if now, _ := os.ReadFile(file + ".bak"); string(now) != strings.Replace(was, "6_by_5", "5_by_5", 1) {
		t.Errorf("Android would not hear of it:\n%s", now)
	}
}

func TestBegin(t *testing.T) {
	said, err := inside(t, "begin", "SELF", "kernel")
	if err != nil || said != "works\nshut the way from machine to machine\n" {
		t.Errorf("after begin: %v, %q", err, said)
	}
	// The rule goes on to whatever that program starts: it is laid twice here, and still there.
	if said, err = inside(t, "begin", "SELF", "begin", "SELF", "ring"); err != nil || strings.TrimSpace(said) != unix.ENOSYS.Error() {
		t.Errorf("the other way to a socket: %v, %q", err, said)
	}
	if said, err = inside(t, "begin", "/no/such/program"); err == nil || !strings.Contains(said, "does not begin") {
		t.Errorf("a program that is not there: %v, %q", err, said)
	}
	if _, err = inside(t, "begin"); err == nil {
		t.Error("a call without a program is taken")
	}
}

func TestNetwork(t *testing.T) {
	open, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = open.Close() }()
	shut, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = shut.Close()
	said, err := inside(t, "network", open.Addr().String(), shut.Addr().String())
	if want := "works\nopen " + open.Addr().String() + "\nshut " + shut.Addr().String() + "\nshut root\n"; err != nil || said != want {
		t.Errorf("%v, %q", err, said)
	}
}

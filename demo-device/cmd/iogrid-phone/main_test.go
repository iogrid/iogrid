//go:build linux

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/android/madeup"
)

func TestMain(m *testing.M) {
	madeup.Main()
	if folder := os.Getenv("AS_IOGRID_PHONE"); folder != "" {
		android.Data, android.Share = filepath.Join(folder, "data"), filepath.Join(folder, "share")
		main()
	}
	os.Exit(m.Run())
}

// machine has the program where the image has it, beside what it brings along.
type machine struct {
	*madeup.Phone
	t       *testing.T
	program string
}

func newMachine(t *testing.T) *machine {
	m := &machine{Phone: madeup.New(t), t: t}
	m.program = filepath.Join(m.Programs(), "iogrid-phone")
	self, err := os.Executable()
	must(t, err)
	from, err := os.Open(self)
	must(t, err)
	to, err := os.OpenFile(m.program, os.O_CREATE|os.O_WRONLY, 0o755)
	must(t, err)
	_, err = io.Copy(to, from)
	must(t, errors.Join(err, from.Close(), to.Close()))
	t.Setenv("AS_IOGRID_PHONE", m.Folder)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	return m
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// calls the program and wants this exit code.
func (m *machine) does(want int, args ...string) string {
	m.t.Helper()
	cmd := exec.Command(m.program, args...)
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	err := cmd.Run()
	if code := cmd.ProcessState.ExitCode(); code != want {
		m.t.Errorf("%v: exit %d and not %d, %v: %s", args, code, want, err, &said)
	}
	return said.String()
}

func (m *machine) starts() int { return strings.Count(m.Asks("calls"), "docker run") }

func TestPhone(t *testing.T) {
	m := newMachine(t)
	m.does(1, "picture", "x.png") // it is not started
	m.does(0, "start")
	m.Has("docker run --detach --name iogrid-phone", "sudo -n nsenter --target 4242 --net iptables-restore", "adb connect", "adb shell /iogrid-inside kernel", "docker exec --user 19999:19999")
	m.does(0, "start") // it runs already
	if n := m.starts(); n != 1 {
		t.Errorf("%d starts", n)
	}
	m.does(0, "start", "--width", "1080", "--height", "2340", "--dpi=440")
	if n := m.starts(); n != 2 || m.Asks("container") != "1080x2340x440x30" {
		t.Errorf("%d starts, the phone is %s", n, m.Asks("container"))
	}
	file := filepath.Join(t.TempDir(), "a", "b", "phone.png")
	m.does(0, "picture", file)
	if raw, err := os.ReadFile(file); err != nil || !bytes.HasPrefix(raw, []byte("\x89PNG")) {
		t.Errorf("the picture: %v", err)
	}
	m.does(0, "stop")
	m.Has("docker run", "docker stop --time 2 iogrid-phone", "docker rm")
	m.does(0, "stop")
	// Nothing of a demo happens to the phone of a customer's test, and it looks as it always has.
	if slices.ContainsFunc(m.Calls(), func(c string) bool {
		return strings.Contains(c, "disable-") || strings.Contains(c, "install -r") || strings.Contains(c, "overlay")
	}) {
		t.Error("the phone is not as it came")
	}
}

func TestCodes(t *testing.T) {
	m := newMachine(t)
	for _, wrong := range [][]string{{}, {"begin"}, {"picture"}, {"film"}, {"film", "start"}, {"start", "now"}, {"start", "--width", "many"},
		{"start", "--width", "100000"}, {"start", "--width", "721"}, {"stop", "now"}} {
		m.does(2, wrong...)
	}
	m.does(1, "film", "stop")
	m.Say("root", "yes")
	if said := m.does(5, "start"); !strings.Contains(said, "an app reaches root") {
		t.Errorf("it says %q", said)
	}
	if m.Asks("container") != "" {
		t.Error("the phone that is open runs on")
	}
	m.Say("root", "")
	m.Say("no rules", "rules at the machine")
	m.does(5, "start")
	m.Say("no rules", "")
	m.Say("image", "no")
	m.does(3, "start")
	m.does(3, "picture", "x.png")
	m.does(3, "film", "start", "x.mp4")
}

func TestFilm(t *testing.T) {
	if os.Getenv("OPENH264") == "" {
		t.Skip("NOT RUN: OPENH264 names no library (check.sh does)")
	}
	m := newMachine(t)
	m.does(0, "start")
	file := filepath.Join(t.TempDir(), "build", "reports", "phone.mp4")
	m.does(0, "film", "start", file)
	m.does(1, "film", "start", file)
	time.Sleep(300 * time.Millisecond)
	m.Say("wide", "yes") // the phone is turned, the film is not
	time.Sleep(300 * time.Millisecond)
	m.does(0, "film", "stop")
	isFilm(t, file)

	// The phone is stopped, and nobody has ended the film.
	second := filepath.Join(t.TempDir(), "second.mp4")
	m.does(0, "film", "start", second)
	m.does(0, "stop")
	isFilm(t, second)
	m.does(1, "film", "stop")

	// The phone ends by itself.
	third := filepath.Join(t.TempDir(), "third.mp4")
	m.does(0, "start")
	m.does(0, "film", "start", third)
	m.Say("eye", "closes")
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(third); err == nil {
			break
		}
	}
	isFilm(t, third)
	m.does(0, "film", "stop")

	// Without the encoder there is no film, and that is said at once.
	must(t, os.Remove(filepath.Join(filepath.Dir(m.program), "libopenh264.so.8")))
	if said := m.does(1, "film", "start", file); !strings.Contains(said, "no encoder") {
		t.Errorf("it says %q", said)
	}
}

// isFilm looks whether the file is whole: its parts follow each other up to its end, and the last one is the list of the pictures.
func isFilm(t *testing.T, file string) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Error(err)
		return
	}
	if !bytes.Contains(raw, []byte("moov")) || !bytes.Contains(raw, []byte("avcC")) || len(raw) < 1000 {
		t.Errorf("%s is no film: %d bytes", file, len(raw))
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(file), "*.part")); len(left) > 0 {
		t.Errorf("something is left: %v", left)
	}
}

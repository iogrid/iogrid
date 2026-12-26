//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/command"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// Another folder and another program when the trial itself is tried, with a phone that is none.
func init() {
	if folder := os.Getenv("STAY_DATA"); folder != "" {
		android.Data = folder
	}
}

func root(args ...string) (string, error) {
	return command.Run(context.Background(), 10*time.Minute, "", "sudo", append([]string{"-n"}, args...)...)
}

// appSays is the log of the app since Android has started.
func appSays() string {
	said, _ := command.Run(context.Background(), time.Minute, "", "adb", "-s", android.Serial, "logcat", "-d", "-v", "raw", "-s", "KEEPER:I")
	return said
}

// The image of a machine has data of a phone that was started once. A copy of it is laid back for each new machine.
func prepared() string { return android.Data + ".prepared" }

// keepPrepared makes that copy before anything has run.
func (t *trial) keepPrepared() error {
	if _, err := os.Stat(prepared()); err == nil { // a second trial on this machine
		t.gone()
		return nil
	}
	if _, err := os.Stat(android.Data); err != nil {
		t.say("this machine has no prepared data of a phone")
		return nil
	}
	_, err := root("cp", "-a", android.Data, prepared())
	return err
}

// gone takes away all that a phone has left on this machine, so that it is as a new one.
func (t *trial) gone() {
	_, _ = command.Run(context.Background(), time.Minute, "", "docker", "rm", "--force", "iogrid-phone")
	_, err := root("rm", "-rf", "--one-file-system", android.Data, android.Data+".copy", android.Data+".next", android.Data+".before")
	if _, no := os.Stat(prepared()); err == nil && no == nil {
		_, err = root("cp", "-a", prepared(), android.Data)
	}
	if err != nil {
		t.verdict(false, "the machine is not as new: %v", err)
	}
}

const system = keep.Android14

func (t *trial) run() error {
	app, next, unsigned := filepath.Join(t.apps, "keeper.apk"), filepath.Join(t.apps, "keeper-2.apk"), filepath.Join(t.apps, "keeper-unsigned.apk")
	if err := t.keepPrepared(); err != nil {
		return err
	}
	defer t.gone()
	same := func(more ...string) map[string]string {
		want := map[string]string{"sign-in": "SAME", "database": "ok", "shared": "SAME"}
		for i := 0; i < len(more); i += 2 {
			want[more[i]] = more[i+1]
		}
		return want
	}

	if t.brought(filepath.Join(t.apps, "phone.data"), keep.RecipeAndroid, system) {
		fmt.Println("--- the phone of another machine goes on in this one")
		t.gone()
		v, err := t.open(app)
		if err != nil {
			return err
		}
		if err := v.ready(); err != nil {
			t.verdict(false, "the phone of another machine: %v", err)
		} else {
			v.finds("on another machine the app finds all again", same())
		}
		t.verdict(v.close() == nil, "it is saved here, too")
		t.gone()
		t.fresh()
	}

	fmt.Println("--- 1. a new phone, saved while it is used and at its end")
	v, err := t.open(app)
	if err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	first := v.finds("a new phone is empty", map[string]string{"sign-in": "NEW", "touches": "0", "database": "ok", "shared": "NEW", "version": "1"})
	time.Sleep(5 * time.Second)
	before := v.gap(time.Now().Add(-4 * time.Second))
	v.tap(3)
	from := time.Now()
	t.verdict(v.saves(time.Minute), "it is saved while it is used, %.0f s after the last touch", time.Since(from).Seconds())
	time.Sleep(2 * time.Second)
	during := v.gap(from)
	t.verdict(during < 2*time.Second, "the picture goes on during a save: at most %.2f s without a new one, before that %.2f s", during.Seconds(), before.Seconds())
	v.tap(2)
	t.verdict(v.close() == nil && t.service.Done() == `{"last_save":2}`, "it is saved at the end: %s", t.service.Done())
	if err := t.newest("phone.data"); err != nil {
		return err
	}
	t.compare()

	fmt.Println("--- 2. in a machine that is new")
	t.gone()
	if v, err = t.open(app); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	v.finds("the app finds all again, also what it wrote when it left the glass", same("touches", "5", "note", "5", "left", "5", "phone", first["phone"]))
	v.tap(2)
	t.verdict(v.saves(time.Minute), "it is saved while it is used")
	v.tap(1)
	fmt.Println("--- 3. the Mac vanishes, one touch after that save")
	v.vanish()
	t.gone()
	if v, err = t.open(app); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	v.finds("the state is that of the last save, and whole", same("touches", "7", "note", "7", "phone", first["phone"]))

	fmt.Println("--- 4. somebody ends the program")
	v.tap(1)
	from = time.Now()
	n := len(t.service.Versions())
	_ = v.term()
	t.verdict(len(t.service.Versions()) == n+1 && t.service.Done() == `{"last_save":1}`, "it saves first: %.1f s, %s", time.Since(from).Seconds(), t.service.Done())

	fmt.Println("--- 5. the next version of the app")
	t.gone()
	if v, err = t.open(next); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	v.finds("it finds what the one before has left", same("touches", "8", "version", "2", "phone", first["phone"]))
	t.verdict(v.close() == nil, "it is saved")
	fmt.Println("--- 6. and back to the version before it")
	t.gone()
	if v, err = t.open(app); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		t.verdict(false, "%v", err)
	} else {
		v.finds("Android takes an older version on this phone, with the data", same("touches", "8", "version", "1"))
	}
	_ = v.close()

	fmt.Println("--- 7. data that is no good")
	t.gone()
	versions := t.service.Versions()
	broken := versions[len(versions)-1]
	broken.Package = append([]byte(nil), broken.Package...)
	broken.Package[len(broken.Package)/2] ^= 1
	t.service.Keep(broken)
	if v, err = t.open(app); err != nil {
		return err
	}
	err = v.over(v.from)
	left, _ := command.Run(context.Background(), time.Minute, "", "docker", "ps", "--all", "--quiet", "--filter", "name=iogrid-phone")
	t.verdict(err != nil && t.service.Done() == `{"last_save":0,"why":"unreadable"}` && strings.TrimSpace(left) == "", "no phone starts with it: %s", t.service.Done())
	address, key := t.service.OpenWith(len(versions))
	if v, err = t.openAt(app, address, key); err != nil {
		return err
	}
	if err := v.ready(); err != nil {
		return err
	}
	v.finds("the owner opens it with the version before", same("touches", "8"))
	_ = v.close()

	fmt.Println("--- 8. an app that nobody has signed")
	t.fresh()
	for i, want := range []map[string]string{{"sign-in": "NEW"}, same()} {
		t.gone()
		if v, err = t.open(unsigned); err != nil {
			return err
		}
		if err := v.ready(); err != nil {
			t.verdict(false, "opening %d of an app without a signature: %v", i+1, err)
			break
		}
		v.finds(fmt.Sprintf("opening %d of an app without a signature", i+1), want)
		_ = v.close()
	}
	return nil
}

// compare unpacks the last package beside the data of the phone that has just ended, and looks whether anything is another one.
func (t *trial) compare() {
	at, beside := filepath.Join(t.results, "phone.data"), android.Data+".beside"
	_, _ = root("rm", "-rf", "--one-file-system", beside)
	defer func() { _, _ = root("rm", "-rf", "--one-file-system", beside) }()
	program := filepath.Join(t.apps, "demo", "demo-device")
	if one := os.Getenv("STAY_PROGRAM"); one != "" {
		program = one
	}
	at, _ = filepath.Abs(at)
	from := time.Now()
	put := exec.Command("sudo", "-n", program, keep.Word, "put", at, beside)
	put.Stderr = os.Stdout
	open, err := put.StdinPipe() // it goes on as long as this is open
	if err == nil {
		err = put.Run()
		_ = open.Close()
	}
	if err != nil {
		t.verdict(false, "the package does not come out again: %v", err)
		return
	}
	t.say("unpacked in %.1f s", time.Since(from).Seconds())
	self, _ := os.Executable()
	was, err := root(self, "list", android.Data)
	is, wrong := root(self, "list", beside)
	if err := errors.Join(err, wrong); err != nil {
		t.verdict(false, "%v", err)
		return
	}
	lines := func(s string) map[string]string {
		all := map[string]string{}
		for line := range strings.Lines(s) {
			name, what, _ := strings.Cut(strings.TrimSpace(line), "\t")
			all[name] = what
		}
		return all
	}
	a, b := lines(was), lines(is)
	differ, out := 0, 0
	for name, what := range a {
		switch {
		case strings.HasPrefix(what, "out"):
			if out++; out <= 20 {
				t.say("in no package: %s %s", name, what)
			}
		case b[name] != what:
			if differ++; differ <= 20 {
				t.say("%s was  %s", name, what)
				t.say("%s is   %s", name, b[name])
			}
		}
	}
	for name := range b {
		if _, there := a[name]; !there {
			differ++
		}
	}
	t.verdict(differ == 0 && len(b) > 10, "owner, rights, attributes, time and content are as they were: %d things, %d of them differ, %d in no package", len(b), differ, out)
}

// list says all about each thing in the data of a phone, but for what is in no package.
func list(folder string) {
	out := bufio.NewWriter(os.Stdout)
	defer func() { _ = out.Flush() }()
	part := keep.Android(folder)
	first := map[uint64]string{}
	_ = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			fmt.Fprintf(out, "%q\t%v\n", path, err)
			return nil
		}
		name, _ := filepath.Rel(folder, path)
		if part.Leaves(name) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		s := info.Sys().(*syscall.Stat_t)
		what := fmt.Sprintf("%v %d:%d", info.Mode(), s.Uid, s.Gid)
		switch info.Mode().Type() {
		case 0:
			if one := first[s.Ino]; one != "" {
				fmt.Fprintf(out, "%q\tthe same file as %q\n", name, one)
				return nil
			}
			first[s.Ino] = name
			sum := sha256.New()
			if f, err := os.Open(path); err == nil {
				_, _ = io.Copy(sum, f)
				_ = f.Close()
			}
			what += fmt.Sprintf(" %d bytes %.8x", info.Size(), sum.Sum(nil))
		case fs.ModeSymlink:
			to, _ := os.Readlink(path)
			what = fmt.Sprintf("link %d:%d to %s", s.Uid, s.Gid, to)
			if !part.LeadsIn(name, to) {
				what = "out: " + what
			}
			fmt.Fprintf(out, "%q\t%s\n", name, what)
			return nil
		case fs.ModeDir:
		default:
			fmt.Fprintf(out, "%q\tout: %s\n", name, what)
			return nil
		}
		what += " " + info.ModTime().UTC().Format(time.RFC3339Nano)
		names := make([]byte, 64<<10)
		n, _ := unix.Llistxattr(path, names)
		var each []string
		for one := range bytes.SplitSeq(names[:max(n, 0)], []byte{0}) {
			if len(one) > 0 {
				value := make([]byte, 64<<10)
				n, _ := unix.Lgetxattr(path, string(one), value)
				each = append(each, fmt.Sprintf("%s=%x", one, value[:max(n, 0)]))
			}
		}
		slices.Sort(each)
		fmt.Fprintf(out, "%q\t%s %s\n", name, what, strings.Join(each, " "))
		return nil
	})
}

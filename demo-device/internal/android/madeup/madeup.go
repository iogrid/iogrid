// Package madeup is a phone with Android that is none: stand-ins for docker, adb, sudo and the programs that sign an app, for the
// tests of all that uses internal/android. They keep what they were told in a folder, and answer from it. So a program that is closed by
// nobody can be opened, and adb is reached when no rule was laid before it. What Android keeps in /data is in the folder for that, so it
// goes along when the data goes into another phone, and an app that is opened finds there whether it has run before.
//
// A test program calls Main first in its TestMain: under the name of a stand-in it is that stand-in.
package madeup

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/h264"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

const folderName = "MADE_UP_PHONE"

var programs = map[string]func(args []string) error{
	"docker": docker, "adb": adb, "sudo": sudo, "keytool": keytool, "apksigner": apksigner,
}

// Main is one of the stand-ins, when this program was started as one.
func Main() {
	act := programs[filepath.Base(os.Args[0])]
	if act == nil || os.Getenv(folderName) == "" {
		return
	}
	if err := act(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// Phone is for the test.
type Phone struct {
	t      testing.TB
	Folder string
}

// folder is in the memory of the host where there is such a place: before a phone is saved, everything of its disk that is
// still in memory is written, and on a busy host that is also what others have written. A test waited 20 seconds for it.
func folder(t testing.TB) string {
	t.Helper()
	made, err := os.MkdirTemp("/dev/shm", "madeup-")
	if err != nil {
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(made) })
	return made
}

// New puts the stand-ins into the way of this test.
func New(t testing.TB) *Phone {
	t.Helper()
	p := &Phone{t, folder(t)}
	bin, self := filepath.Join(p.Folder, "bin"), executable(t)
	must(t, os.Mkdir(bin, 0o700))
	for name := range programs {
		must(t, os.Symlink(self, filepath.Join(bin, name)))
	}
	set := func(name, to string) {
		before, is := os.LookupEnv(name)
		must(t, os.Setenv(name, to))
		t.Cleanup(func() {
			if is {
				_ = os.Setenv(name, before)
			} else {
				_ = os.Unsetenv(name)
			}
		})
	}
	set("PATH", bin+":"+os.Getenv("PATH"))
	set(folderName, p.Folder)
	set("GORACE", "atexit_sleep_ms=0") // else each stand-in takes a second to end
	data, share := android.Data, android.Share
	android.Data, android.Share = filepath.Join(p.Folder, "data"), filepath.Join(p.Folder, "share")
	t.Cleanup(func() { android.Data, android.Share = data, share })
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("asked of the made-up phone:\n%s", strings.Join(p.Calls(), "\n"))
		}
	})
	return p
}

func executable(t testing.TB) string {
	self, err := os.Executable()
	must(t, err)
	return self
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Say makes something about the phone different. The names are at the places that ask for them.
func (p *Phone) Say(name, value string) { p.t.Helper(); must(p.t, write(p.Folder, name, value)) }

// Asks gives what stands there now.
func (p *Phone) Asks(name string) string { return read(p.Folder, name) }

// Calls is all that the stand-ins were asked, in its order.
func (p *Phone) Calls() []string { return strings.Split(strings.TrimSpace(p.Asks("calls")), "\n") }

// Has waits until calls that begin so were made, in this order.
func (p *Phone) Has(want ...string) {
	p.t.Helper()
	left := want
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		left = want
		for _, call := range p.Calls() {
			if len(left) > 0 && strings.HasPrefix(call, left[0]) {
				left = left[1:]
			}
		}
		if len(left) == 0 {
			return
		}
	}
	p.t.Fatalf("not done, or not in this order, from %q on", left[0])
}

// Crash ends the app.
func (p *Phone) Crash() {
	p.Say("runs", "")
	p.Say("front", android.HomeInFront)
}

// APK is what an app file of a test says about itself.
type APK struct {
	Package string `json:"package"`
	Start   string `json:"start"` // what its icons open; empty: it has none
	Version int    `json:"version"`
	Signed  bool   `json:"signed"`
	Refused string `json:"refused"` // Android's name for what is wrong with it
	Keys    string `json:"keys"`    // as Android prints them, when it is not the maker's own alone
}

// File writes one.
func (p *Phone) File(a APK) string {
	raw, err := json.Marshal(a)
	must(p.t, err)
	file := filepath.Join(p.t.TempDir(), "app.apk")
	must(p.t, os.WriteFile(file, raw, 0o600))
	return file
}

// OurKeys are those of our own app, when it is not the usual build of ours.
var OurKeys string

// Looks are the files with the look of the phone. A made-up phone only hears of them.
var Looks = []string{"bar-0a1b2c3d4e5f.apk", "frame-1a1b2c3d4e5f.apk", "home-2a1b2c3d4e5f.apk"}

// Programs is a folder with what we bring along, as far as a made-up phone needs it.
func (p *Phone) Programs() string {
	raw, err := json.Marshal(APK{Package: "org.iogrid.phone", Signed: true, Keys: OurKeys})
	must(p.t, err)
	folder := filepath.Join(p.Folder, "programs")
	must(p.t, errors.Join(os.MkdirAll(folder, 0o755), os.WriteFile(filepath.Join(folder, "phone.apk"), raw, 0o600)))
	for _, one := range Looks {
		must(p.t, errors.Join(os.MkdirAll(filepath.Join(folder, "look"), 0o755), os.WriteFile(filepath.Join(folder, "look", one), nil, 0o600)))
	}
	if library := os.Getenv("OPENH264"); library != "" { // check.sh fetches it
		must(p.t, os.Symlink(library, filepath.Join(folder, h264.Library)))
	}
	return folder
}

// From here on it is one of the stand-ins.

func write(folder, name, value string) error {
	file := at(folder, name)
	next := fmt.Sprintf("%s.%d", file, os.Getpid())
	return errors.Join(os.MkdirAll(filepath.Dir(file), 0o755), os.WriteFile(next, []byte(value), 0o600), os.Rename(next, file))
}

func read(folder, name string) string {
	raw, _ := os.ReadFile(at(folder, name))
	return string(raw)
}

// at is where something stands. What the phone still knows after it was off is in its data: the apps, and which programs are off.
func at(folder, name string) string {
	kind, _, _ := strings.Cut(name, " of ")
	if slices.Contains([]string{"apps", "off", "home", "icon", "icon list", "own icons", "grid", "last list", "adb is off", "lock", "no erasing", "keys", "path", "setting", "sum", "version", "broken",
		"modes", "used", "battery", "rights", "shut", "browser"}, kind) {
		return filepath.Join(folder, "data", "system", name)
	}
	if kind == "files" {
		return filepath.Join(folder, "data", "data", strings.TrimPrefix(name, "files of "))
	}
	return filepath.Join(folder, name)
}

func say(name, value string) error { return write(os.Getenv(folderName), name, value) }
func asks(name string) string      { return read(os.Getenv(folderName), name) }

func add(name, line string) error {
	all := strings.Fields(asks(name))
	if !slices.Contains(all, line) {
		all = append(all, line)
	}
	return say(name, strings.Join(all, " "))
}

func note(format string, args ...any) error {
	f, err := os.OpenFile(filepath.Join(os.Getenv(folderName), "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	line := fmt.Sprintf(format, args...)
	if os.Getenv("DEMO_DEVICE_KEY") != "" || os.Getenv("PHONE_KEY") != "" {
		line = "THE KEY IS IN THE ENVIRONMENT " + line
	}
	_, err = f.WriteString(strings.ReplaceAll(line, "\n", "; ") + "\n")
	return err
}

const address = "172.17.0.2"

func docker(args []string) error {
	if err := note("docker %s", strings.Join(args, " ")); err != nil {
		return err
	}
	switch args[0] {
	case "image":
		if asks("image") == "no" {
			return errors.New("Error response from daemon: No such image: " + args[len(args)-1])
		}
		if strings.Contains(args[3], "Entrypoint") {
			fmt.Println(`["/init","androidboot.hardware=redroid"]`)
		}
	case "inspect":
		if asks("container") == "" {
			return errors.New("Error: No such object: " + args[len(args)-1])
		}
		fmt.Printf("true 4242 %s %s\n", asks("container"), address)
	case "rm", "stop":
		if args[0] == "stop" {
			leaves()
		}
		folder := os.Getenv(folderName)
		return errors.Join(passes(folder), forgets(folder), say("container", ""), say("cable", ""), say("runs", ""), say("stands still", ""), say("keeper", ""))
	case "pause", "unpause":
		still := map[string]string{"pause": "yes"}[args[0]]
		if asks("container") == "" || asks("stands still") == still {
			return fmt.Errorf("Error response from daemon: cannot %s", args[0])
		}
		if asks("stands") == "never" {
			return errors.New("Error response from daemon: cannot freeze")
		}
		if err := passes(os.Getenv(folderName)); err != nil {
			return err
		}
		return say("stands still", still)
	case "run":
		if why := asks("dies"); why != "" {
			return nil
		}
		for i, arg := range args {
			if form, ok := strings.CutPrefix(arg, "iogrid.form="); ok {
				if err := say("container", form); err != nil {
					return err
				}
			}
			if arg == "/init" {
				if err := say("first process", args[i-1]); err != nil {
					return err
				}
			}
		}
		front := "com.android.launcher3/com.android.launcher3.Launcher"
		if asks("lock") != "" {
			front = "com.android.settings/.FallbackHome"
		}
		return errors.Join(say("rules in the phone", ""), say("rules in the phone, iptables", ""), say("front", front),
			say("begun", time.Now().Format(time.RFC3339Nano)), say("bar", "0"), say("numbers", ""), say("lock is open", ""), say("page of the lock", ""), say("page of a choice", ""))
	case "logs":
		fmt.Println(asks("dies"))
	case "exec":
		return inside(args[1:])
	}
	return nil
}

// inside is a program in the container.
func inside(args []string) error {
	switch {
	case args[0] == "--user":
		return reach(args[5:])
	case args[1] == "/system/bin/getprop":
		begun, err := time.Parse(time.RFC3339Nano, asks("begun"))
		long, _ := time.ParseDuration(asks("boot"))
		if err == nil && time.Since(begun) >= long && asks("broken") == "" {
			fmt.Println("1")
		}
		return nil
	case args[1] == "/system/bin/sh":
		return shell(args[3], true)
	case len(args) > 4 && args[1] == "/iogrid-inside" && args[2] == "word":
		for one := range slices.Chunk(args[4:], 3) {
			what := map[string]string{"idp_grid_name": "grid", "migration_src_db_file": "last list"}[one[0]]
			if what == "" {
				return fmt.Errorf("the launcher has no word %q", one[0])
			}
			if asks(what) != one[1] {
				continue
			}
			if err := say(what, one[2]); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("docker exec %v", args)
}

// reach says what our program for the proof would find, from the rules that were laid.
func reach(places []string) error {
	if asks("proof") != "broken" {
		fmt.Println("works")
	}
	for _, place := range places {
		if strings.HasSuffix(place, ":5555") {
			// Android empties the chain INPUT when it starts.
			openOrShut(!strings.Contains(asks("rules in the phone"), "-o lo -p tcp -m tcp --dport 5555 -j REJECT") || asks("rules in the phone, iptables") != "OUTPUT", place)
		} else {
			openOrShut(!strings.Contains(asks("rules at the machine"), "-s "+address+" -j REJECT"), place)
		}
	}
	openOrShut(asks("root") == "yes", "root")
	return nil
}

func openOrShut(open bool, what string) {
	word := "shut"
	if open {
		word = "open"
	}
	fmt.Println(word, what)
}

func sudo(args []string) error {
	if err := note("sudo %s", strings.Join(args, " ")); err != nil {
		return err
	}
	args = args[1:]                            // -n
	if len(args) > 1 && args[1] == keep.Word { // the program itself, which here is a test and nobody's root
		os.Exit(keep.Helper(args[2:]))
	}
	stdin, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	where := "rules at the machine"
	if args[0] == "nsenter" {
		where, args = "rules in the phone", args[4:]
	}
	switch args[0] {
	case "modprobe":
		if asks("binder") == "no" {
			return errors.New("modprobe: FATAL: Module binder_linux not found")
		}
	case "chmod":
	case "rm":
		if args[1] != "-rf" || args[2] != "--one-file-system" {
			return fmt.Errorf("sudo %v", args)
		}
		for _, file := range args[3:] {
			if !strings.HasPrefix(file, filepath.Join(os.Getenv(folderName), "data")) {
				return fmt.Errorf("sudo %v", args)
			}
			if err := os.RemoveAll(file); err != nil {
				return err
			}
		}
	case "cp": // the trial, for try/stay
		if len(args) != 4 || args[1] != "-a" {
			return fmt.Errorf("sudo %v", args)
		}
		return os.CopyFS(args[3], os.DirFS(args[2]))
	case "install":
		file := args[len(args)-1]
		if args[1] == "-d" {
			return os.MkdirAll(file, 0o755)
		}
		raw, err := os.ReadFile(args[len(args)-2])
		return errors.Join(err, os.WriteFile(file, raw, 0o600))
	case "iptables-restore":
		if asks("no rules") == where {
			return errors.New("iptables-restore: no such table")
		}
		return say(where, string(stdin))
	case "ip6tables-restore":
	case "iptables", "ip6tables":
		jumps := where + ", " + args[0]
		switch args[3] {
		case "--check":
			if asks(jumps) == "" {
				return errors.New("no such rule")
			}
		case "--insert":
			return say(jumps, args[4])
		}
	default:
		if len(args) == 3 && args[1] == "list" { // the trial, for try/stay
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			return cmd.Run()
		}
		return fmt.Errorf("sudo %v", args)
	}
	return nil
}

func keytool(args []string) error {
	return errors.Join(note("keytool %s", strings.Join(args, " ")), os.WriteFile(args[slices.Index(args, "-keystore")+1], []byte(rand.Text()), 0o600))
}

func apksigner(args []string) error {
	if err := note("apksigner %s", strings.Join(args, " ")); err != nil {
		return err
	}
	a, err := apk(args[len(args)-1])
	if err != nil {
		return err
	}
	key, err := os.ReadFile(args[slices.Index(args, "--ks")+1])
	if err != nil {
		return err
	}
	a.Signed, a.Keys = true, fmt.Sprintf("signatures:[%.8x], past signatures:[]", sha256.Sum256(key))
	raw, err := json.Marshal(a)
	return errors.Join(err, os.WriteFile(args[slices.Index(args, "--out")+1], raw, 0o600))
}

func apk(file string) (a APK, err error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return a, err
	}
	return a, json.Unmarshal(raw, &a)
}

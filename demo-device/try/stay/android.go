//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/command"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

func init() {
	// Another folder when the trial itself is tried, with a phone that is none.
	if folder := os.Getenv("STAY_DATA"); folder != "" {
		android.Data = folder
	}
	phones["linux"] = func(t *trial) phone { return &green{t} }
}

// green is the Android phone in its container.
type green struct{ t *trial }

func root(args ...string) (string, error) {
	return command.Run(context.Background(), 10*time.Minute, "", "sudo", append([]string{"-n"}, args...)...)
}

func (g *green) app(name string) string { return filepath.Join(g.t.apps, name+".apk") }

// says is the log of the app since Android has started.
func (g *green) says() string {
	said, _ := command.Run(context.Background(), time.Minute, "", "adb", "-s", android.Serial, "logcat", "-d", "-v", "raw", "-s", "KEEPER:I")
	return said
}

func (g *green) wants(string) map[string]string { return nil }

func (g *green) settles(int) {} // Android keeps nothing of this app in the memory of another program

// The phone of its owner.

func (g *green) names() (keeper, second string) { return "org.iogrid.keeper", "org.iogrid.probe" }
func (g *green) buttons() []string              { return []string{"back", "home"} }

func adb(args ...string) (string, error) {
	said, err := command.Run(context.Background(), time.Minute, "", "adb", append([]string{"-s", android.Serial}, args...)...)
	return strings.TrimSpace(said), err
}

var (
	resumed = regexp.MustCompile(`ActivityRecord\{\S+ \S+ (\S+)/\S+ [^}]*\}\s+state=RESUMED`)
	itsIcon = regexp.MustCompile(`text="Keeper"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"`)
)

// atHome: Android's own home screen has the glass.
func (g *green) atHome() bool {
	said, _ := adb("shell", "dumpsys activity activities | grep -E ' Hist |^ *state='")
	all := resumed.FindAllStringSubmatch(said, -1)
	return len(all) == 1 && strings.Contains(all[0][1], "launcher")
}

// icon opens the list of all apps, as a finger that goes up does, and looks where the app is in it.
func (g *green) icon(v *visit) (x, y float64, err error) {
	v.swipes(0.5, 0.75, 0.2)
	time.Sleep(2 * time.Second)
	said, err := adb("shell", "uiautomator dump /data/local/tmp/glass.xml > /dev/null; cat /data/local/tmp/glass.xml")
	if err != nil {
		return 0, 0, err
	}
	m := itsIcon.FindStringSubmatch(said)
	if m == nil {
		return 0, 0, fmt.Errorf("it is not on the glass: %.1500s", said)
	}
	var at [4]float64
	for i := range at {
		at[i], _ = strconv.ParseFloat(m[i+1], 64)
	}
	form := android.Usual
	return (at[0] + at[2]) / 2 / float64(form.Width), (at[1] + at[3]) / 2 / float64(form.Height), nil
}

// The size of the letters stands for all settings: Android keeps them in one place.
var ofLetters = map[string]string{"changed": "1.15"}

func (g *green) lays(what string) error {
	_, err := adb("shell", "settings put system font_scale "+ofLetters[what])
	return err
}

func (g *green) lies() string {
	is, _ := adb("shell", "settings get system font_scale")
	for what, scale := range ofLetters {
		if is == scale {
			return what
		}
	}
	return is
}

func (g *green) removes(app string) error { _, err := adb("uninstall", app); return err }

func (g *green) has() (all []string) {
	said, _ := adb("shell", "cmd package list packages -3")
	for line := range strings.Lines(said) {
		all = append(all, strings.TrimPrefix(strings.TrimSpace(line), "package:"))
	}
	slices.Sort(all)
	return all
}

// The image of a machine has data of a phone that was started once. A copy of it is laid back for each new machine.
func prepared() string { return android.Data + ".prepared" }

func (g *green) prepare() error {
	if _, err := os.Stat(prepared()); err == nil { // a second trial on this machine
		return g.gone()
	}
	if _, err := os.Stat(android.Data); err != nil {
		g.t.say("this machine has no prepared data of a phone")
		return nil
	}
	_, err := root("cp", "-a", android.Data, prepared())
	return err
}

func (g *green) gone() error {
	_, _ = command.Run(context.Background(), time.Minute, "", "docker", "rm", "--force", "iogrid-phone")
	_, err := root("rm", "-rf", "--one-file-system", android.Data, android.Data+".copy", android.Data+".next", android.Data+".before", beside())
	if _, no := os.Stat(prepared()); err == nil && no == nil {
		_, err = root("cp", "-a", prepared(), android.Data)
	}
	return err
}

func (g *green) off() bool {
	left, err := command.Run(context.Background(), time.Minute, "", "docker", "ps", "--all", "--quiet", "--filter", "name=iogrid-phone")
	return err == nil && strings.TrimSpace(left) == ""
}

func beside() string { return android.Data + ".beside" }

func (g *green) both() (was, is []keep.Part, err error) {
	at, err := filepath.Abs(filepath.Join(g.t.results, "phone.data"))
	if err != nil {
		return nil, nil, err
	}
	program := filepath.Join(g.t.apps, "demo", "demo-device")
	if one := os.Getenv("STAY_PROGRAM"); one != "" {
		program = one
	}
	put := exec.Command("sudo", "-n", program, keep.Word, "put", at, beside())
	put.Stderr = os.Stdout
	open, err := put.StdinPipe() // it goes on as long as this is open
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = open.Close() }()
	return []keep.Part{keep.Android(android.Data)}, []keep.Part{keep.Android(beside())}, put.Run()
}

// asRoot has this program list a part, whose files belong to many users of Android.
func init() {
	listed = func(part keep.Part) (string, error) {
		if part.Name != "data" {
			return list(part), nil
		}
		self, err := os.Executable()
		if err != nil {
			return "", err
		}
		return root(self, "list", part.Folder)
	}
}

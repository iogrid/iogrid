package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

const (
	keeperID    = "io.iogrid.keeper"
	keeperGroup = "group.io.iogrid.keeper"
)

// iPhone is the simulated one that a demo takes. The machine has one that was started once. All that is in it is copied before anything
// else, and laid back for each new machine. What was in it is gone then: only for a machine that is thrown away.
type iPhone struct {
	t                *trial
	image            string // that copy
	ran              string // when a phone ran here, as it was when all was as new
	now, name, data  string
	home, shared, at string // the folders of the app, and what has come out of a package
	shots            int
	model, next      string       // which one it is, and which one the next opening has (iphone_sizes.go). Empty: the usual one
	kind, system     string       // what simctl makes another one of
	widgets          bool         // its home screen has some, as that of a new iPad
	put              map[bool]int // where the owner has put the icon of the first app, on a tablet and on a phone: iOS leaves a gap before it
	front            []string     // what inFront has found, with its process and since when
}

func newIPhone(t *trial) phone { return &iPhone{t: t} }

func simctl(args ...string) (string, error) {
	said, err := command.Run(context.Background(), 5*time.Minute, "", "xcrun", append([]string{"simctl"}, args...)...)
	return strings.TrimSpace(said), err
}

func (p *iPhone) app(name string) string { return filepath.Join(p.t.apps, name+".zip") }

type listedPhone struct{ UDID, Name, State, DataPath, LastBootedAt, DeviceTypeIdentifier, system string }

var (
	ofIOS = regexp.MustCompile(`\.iOS-(\d+)-(\d+)`)
	plain = regexp.MustCompile(`^iPhone (\d+)$`)
)

// chosen is the phone that a demo takes: the newest iOS, there the one with this name, or a plain iPhone with the highest number.
func chosen(name string) (best listedPhone, err error) {
	said, err := simctl("list", "devices", "available", "--json")
	if err != nil {
		return best, err
	}
	var all struct{ Devices map[string][]listedPhone }
	if err := json.Unmarshal([]byte(said), &all); err != nil {
		return best, err
	}
	most := []int{-1}
	for system, phones := range all.Devices {
		for _, one := range phones {
			var rank []int
			number := plain.FindStringSubmatch(one.Name)
			if name != "" {
				number = nil
				if one.Name == name {
					number = []string{"0"}
				}
			}
			for _, m := range slices.Concat(ofIOS.FindStringSubmatch(system), number) {
				if n, err := strconv.Atoi(m); err == nil {
					rank = append(rank, n)
				}
			}
			if len(rank) == 3 && slices.Compare(rank, most) > 0 {
				best, most = one, rank
				best.system = system
			}
		}
	}
	if best.UDID == "" {
		return best, fmt.Errorf("this machine has no iPhone %s", name)
	}
	return best, nil
}

func (p *iPhone) takes() error {
	one, err := chosen(p.model)
	p.now, p.name, p.data = one.UDID, one.Name, one.DataPath
	p.kind, p.system = one.DeviceTypeIdentifier, one.system
	p.home, p.shared = "", ""
	return err
}

func (p *iPhone) prepare() error {
	if err := p.takes(); err != nil {
		return err
	}
	p.goesOff()
	folder, err := os.MkdirTemp("", "the-image-")
	if err != nil {
		return err
	}
	p.image = filepath.Join(folder, "data")
	from := time.Now()
	if err := p.copies(p.data, p.image); err != nil {
		return err
	}
	p.ran = p.last()
	p.t.say("the %s of this machine ran at: %s; what is in it is copied: %.1f s", p.name, cmp.Or(p.ran, "never"), time.Since(from).Seconds())
	return nil
}

// copies copies a folder with all that belongs to it. On a Mac that takes no room and little time: both share it until one changes. A thing
// that cp does not take, as a socket, is said: whether the phone lacks it shows in its start.
func (p *iPhone) copies(from, to string) error {
	how := "-Rp"
	if runtime.GOOS == "darwin" {
		how = "-Rpc"
	}
	_, err := command.Run(context.Background(), 5*time.Minute, "", "cp", how, from, to)
	if err != nil {
		p.t.say("not all is copied: %v", err)
	}
	_, there := os.Stat(to)
	return there
}

// goesOff ends the phone, also one that somebody has left at a standstill.
func (p *iPhone) goesOff() {
	said, _ := command.Run(context.Background(), time.Minute, "", "ps", "-axww", "-o", "pid=", "-o", "ppid=", "-o", "command=")
	first := 0
	for range 2 { // its launchd, then its children
		for line := range strings.Lines(said) {
			words := strings.Fields(line)
			if len(words) < 3 {
				continue
			}
			pid, _ := strconv.Atoi(words[0])
			parent, _ := strconv.Atoi(words[1])
			if first == 0 && strings.Contains(line, "launchd_sim ") && strings.Contains(line, p.now) {
				first = pid
			}
			if first > 0 && (pid == first || parent == first) {
				_ = syscall.Kill(pid, syscall.SIGCONT)
			}
		}
	}
	if first > 0 {
		if _, err := simctl("shutdown", p.now); err != nil {
			p.t.say("the phone does not go off: %v", err)
		}
		return
	}
	_, _ = simctl("shutdown", p.now) // its launchd is gone, and the Mac may not know that. Mostly it is off and says so
}

func (p *iPhone) gone() error {
	if p.model != "" {
		return p.goneOther()
	}
	from := time.Now()
	p.goesOff()
	if p.at != "" {
		if err := os.RemoveAll(p.at); err != nil {
			return err
		}
		p.at = ""
	}
	if !p.off() {
		return errors.New("the phone does not go off")
	}
	if p.last() == p.ran {
		p.t.say("the %s has not run here yet", p.name)
		return nil
	}
	old := p.data + ".old"
	if err := os.Rename(p.data, old); err != nil {
		return err
	}
	if err := p.copies(p.image, p.data); err != nil {
		return err
	}
	if err := os.RemoveAll(old); err != nil {
		p.t.say("not all of the phone before is gone: %v", err) // its place is free
	}
	p.home, p.shared, p.ran = "", "", p.last()
	p.t.say("the %s is as in a new machine: %.1f s", p.name, time.Since(from).Seconds())
	return nil
}

func (p *iPhone) last() string {
	one, _ := chosen(p.model)
	return one.LastBootedAt
}

func (p *iPhone) off() bool {
	one, err := chosen(p.model)
	return err == nil && one.State == "Shutdown"
}

// says is a file of the app in a folder that no package has.
func (p *iPhone) says() string {
	if p.home == "" {
		home, err := simctl("get_app_container", p.now, keeperID, "data")
		if err != nil {
			return ""
		}
		all, err := simctl("get_app_container", p.now, keeperID, "groups")
		p.t.say("the folders that the app shares: %q, %v", strings.ReplaceAll(all, p.data, "..."), err)
		for line := range strings.Lines(all) {
			if name, folder, _ := strings.Cut(strings.TrimSpace(line), "\t"); name == keeperGroup {
				p.shared = folder
			}
		}
		p.home = home
	}
	said, _ := os.ReadFile(filepath.Join(p.home, "Library/Caches/said.txt"))
	return string(said)
}

// settles looks for it beside the trial. Nothing is ended for it, so this is what iOS does by itself, or at the end of the phone.
func (p *iPhone) settles(touch int) {
	from, file := time.Now(), filepath.Join(p.home, "Library/Preferences", keeperID+".plist")
	go func() {
		for ; time.Since(from) < 90*time.Second; time.Sleep(300 * time.Millisecond) {
			said, err := command.Run(context.Background(), 10*time.Second, "", "plutil", "-extract", "touches", "raw", "-o", "-", file)
			if _, gone := os.Stat(filepath.Dir(file)); gone != nil {
				return // the phone before
			}
			if n, _ := strconv.Atoi(strings.TrimSpace(said)); err == nil && n >= touch {
				p.t.say("the setting of touch %d is on the disk, %.1f s after it", touch, time.Since(from).Seconds())
				return
			}
		}
		p.t.say("the setting of touch %d is not on the disk after 90 s", touch)
	}()
}

func (p *iPhone) wants(touches string) map[string]string {
	want := map[string]string{"file": "SAME", "moment": "ok"}
	if touches != "" {
		want["mapped"], want["setting"] = touches, touches
	}
	return want
}

func (p *iPhone) both() (was, is []keep.Part, err error) {
	if p.home == "" || p.shared == "" {
		return nil, nil, errors.New("the folders of the app are not known")
	}
	if p.at, err = os.MkdirTemp("", "unpacked-"); err != nil {
		return nil, nil, err
	}
	pack, err := keep.Open(filepath.Join(p.t.results, "phone.data"))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = pack.Close() }()
	// Another name when the trial itself is tried, where every app has the same one.
	if pack.App != cmp.Or(os.Getenv("STAY_APP"), keeperID) || fmt.Sprint(pack.Groups) != "["+keeperGroup+"]" {
		return nil, nil, fmt.Errorf("the package has the folder of %q and the shared folders %q", pack.App, pack.Groups)
	}
	is = keep.IPhone(filepath.Join(p.at, "keychain"), filepath.Join(p.at, "home"), []string{filepath.Join(p.at, "group")})
	return keep.IPhone(filepath.Join(p.data, "Library/Keychains"), p.home, []string{p.shared}), is, pack.Unpack(context.Background(), is)
}

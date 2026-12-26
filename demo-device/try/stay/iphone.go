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

// iPhone is the simulated one that a demo takes. The machine has one that was started once; that is copied before anything else, and each
// new machine is a new phone made of the copy. The phone of the machine is deleted for it: only for a machine that is thrown away.
type iPhone struct {
	t                *trial
	copied           string // that copy
	now, name, data  string
	home, shared, at string // the folders of the app, and what has come out of a package
}

func newIPhone(t *trial) phone { return &iPhone{t: t} }

func simctl(args ...string) (string, error) {
	said, err := command.Run(context.Background(), 5*time.Minute, "", "xcrun", append([]string{"simctl"}, args...)...)
	return strings.TrimSpace(said), err
}

func (p *iPhone) app(name string) string { return filepath.Join(p.t.apps, name+".zip") }

type listedPhone struct{ UDID, Name, State, DataPath, LastBootedAt string }

var (
	ofIOS = regexp.MustCompile(`\.iOS-(\d+)-(\d+)`)
	plain = regexp.MustCompile(`^iPhone (\d+)$`)
)

// chosen is the phone that a demo takes: the newest iOS, a plain iPhone with the highest number.
func chosen() (best listedPhone, err error) {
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
			for _, m := range slices.Concat(ofIOS.FindStringSubmatch(system), plain.FindStringSubmatch(one.Name)) {
				if n, err := strconv.Atoi(m); err == nil {
					rank = append(rank, n)
				}
			}
			if len(rank) == 3 && slices.Compare(rank, most) > 0 {
				best, most = one, rank
			}
		}
	}
	if best.UDID == "" {
		return best, errors.New("this machine has no iPhone")
	}
	return best, nil
}

func (p *iPhone) takes() error {
	one, err := chosen()
	p.now, p.name, p.data = one.UDID, one.Name, one.DataPath
	p.home, p.shared = "", ""
	return err
}

func (p *iPhone) prepare() error {
	if err := p.takes(); err != nil {
		return err
	}
	p.goesOff()
	var err error
	if p.copied, err = simctl("clone", p.now, "kept for the trial"); err != nil {
		return err
	}
	return p.gone()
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
			if first == 0 && strings.Contains(line, "launchd_sim ") && strings.Contains(line, "/"+p.now+"/") {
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
	}
}

func (p *iPhone) gone() error {
	from := time.Now()
	p.goesOff()
	if p.at != "" {
		if err := os.RemoveAll(p.at); err != nil {
			return err
		}
		p.at = ""
	}
	if _, err := simctl("delete", p.now); err != nil {
		return err
	}
	if _, err := simctl("clone", p.copied, p.name); err != nil {
		return err
	}
	was := p.now
	if err := p.takes(); err != nil {
		return err
	}
	p.t.say("another %s, %.1f s: %s in the place of %s; it ran at: %s", p.name, time.Since(from).Seconds(), p.now, was, cmp.Or(p.last(), "never"))
	return nil
}

func (p *iPhone) last() string {
	one, _ := chosen()
	return one.LastBootedAt
}

func (p *iPhone) off() bool {
	one, err := chosen()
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

func (p *iPhone) wants(touches string, ended bool) map[string]string {
	want := map[string]string{"file": "SAME", "moment": "ok"}
	if touches != "" {
		want["mapped"] = touches
		if ended { // iOS writes them down later. What is lost otherwise stands in the output
			want["setting"] = touches
		}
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
	if fmt.Sprint(pack.Groups) != "["+keeperGroup+"]" {
		return nil, nil, fmt.Errorf("the package has the shared folders %q", pack.Groups)
	}
	is = keep.IPhone(filepath.Join(p.at, "keychain"), filepath.Join(p.at, "home"), []string{filepath.Join(p.at, "group")})
	return keep.IPhone(filepath.Join(p.data, "Library/Keychains"), p.home, []string{p.shared}), is, pack.Unpack(context.Background(), is)
}

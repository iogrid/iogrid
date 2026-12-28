package main

import (
	"context"
	"encoding/json"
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
)

// The iPhone of its owner.

const secondID = "io.iogrid.second"

func (p *iPhone) names() (keeper, second string) { return keeperID, secondID }
func (p *iPhone) buttons() []string              { return []string{"home"} }

// The iPhone has the net of this machine. The place of the line is measured on a picture of an iPhone 17 with iOS 26.5.
func (p *iPhone) reaches(int) error           { return nil }
func (p *iPhone) addressLine() (x, y float64) { return 0.5, 0.933 }

// places is where an icon is on the glass. Measured on a picture of an iPhone 17 with iOS 26.5: four in a row.
func (p *iPhone) places(place int) (x, y float64) {
	at, there := others[p.model]
	if p.widgets && there && p.model == names["tablet"] {
		at = newTablet
	}
	if there {
		return at.x + at.wide*float64(place%at.row), at.y + at.high*float64(place/at.row)
	}
	return 0.155 + 0.2298*float64(place%4), 0.14 + 0.1143*float64(place/4)
}
func (p *iPhone) hasBrowser() (string, bool) {
	front, err := p.inFront()
	return fmt.Sprintf("%q %v", front, err), slices.Contains(front, "com.apple.mobilesafari")
}

// shot is a picture of the whole glass, for somebody to look at.
func (p *iPhone) shot(name string) {
	folder := filepath.Join(p.t.results, "pictures")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		p.t.say("no picture: %v", err)
		return
	}
	p.shots++
	if _, err := simctl("io", p.now, "screenshot", "--type=jpeg", filepath.Join(folder, fmt.Sprintf("%02d-%s.jpg", p.shots, name))); err != nil {
		p.t.say("no picture: %v", err)
	}
}

var itsState = regexp.MustCompile(`^Application process state changed for ([^:]+): .*\bpid: (\d+); taskState: (\w+); visibility: (\w+)\b`)

// inFront are the apps that are on the glass now, by what iOS has written into its log. The device reads the same words, but as they come.
func (p *iPhone) inFront() ([]string, error) {
	said, err := command.Run(context.Background(), time.Minute, "", "xcrun", "simctl", "spawn", p.now, "log", "show", "--last", "15m", "--style", "ndjson",
		"--predicate", `process == "SpringBoard" AND eventMessage BEGINSWITH "Application process state changed for "`)
	if err != nil {
		return nil, err
	}
	front, since := map[int]string{}, map[int]string{}
	for line := range strings.Lines(said) {
		var one struct {
			Message string `json:"eventMessage"`
			Time    string `json:"timestamp"`
		}
		_ = json.Unmarshal([]byte(line), &one) // some lines are no JSON
		if m := itsState.FindStringSubmatch(one.Message); m != nil {
			pid, _ := strconv.Atoi(m[2])
			delete(front, pid)
			if m[4] == "Foreground" && m[1] != "com.apple.springboard" {
				front[pid], since[pid] = m[1], one.Time
			}
		}
	}
	var all []string
	p.front = nil
	for pid, name := range front {
		if syscall.Kill(pid, 0) == nil && !(strings.HasPrefix(name, "com.apple.") && neverShown(pid)) {
			all = append(all, name)
			p.front = append(p.front, fmt.Sprintf("%s, process %d, since %s", name, pid, since[pid]))
		}
	}
	slices.Sort(all)
	return all, nil
}

// neverShown: iOS says of the one that draws the widgets too that it is in the foreground. What it never shows to a person has a word for that
// beside the program.
func neverShown(pid int) bool {
	at, err := command.Run(context.Background(), 10*time.Second, "", "ps", "-ww", "-o", "comm=", "-p", strconv.Itoa(pid))
	if err != nil {
		return false
	}
	info := filepath.Join(filepath.Dir(strings.TrimSpace(at)), "Info.plist")
	tags, err := command.Run(context.Background(), 10*time.Second, "", "plutil", "-extract", "SBAppTags", "json", "-o", "-", info)
	return err == nil && strings.Contains(tags, `"hidden"`)
}

// looks says what is on the glass when a case is bad, and takes a picture of it.
func (p *iPhone) looks(name string) {
	p.shot(name) // first: iOS's log takes a second or more
	_, err := p.inFront()
	p.t.say("it is %s; in front, by iOS's log: %q %v", time.Now().Format("15:04:05"), p.front, err)
}

func (p *iPhone) atHome() bool {
	front, err := p.inFront()
	if err != nil {
		p.t.say("what is on the glass is not known: %v", err)
	}
	return err == nil && len(front) == 0
}

// pages are iOS's list of its icons. What is no app has only a word here, that of a widget says whose it is.
func (p *iPhone) pages() ([][]any, string, error) {
	said, err := command.Run(context.Background(), 10*time.Second, "", "plutil", "-convert", "json", "-o", "-", filepath.Join(p.data, "Library/SpringBoard/IconState.plist"))
	if err != nil {
		return nil, said, err
	}
	var state struct {
		Pages [][]any `json:"iconLists"`
	}
	err = json.Unmarshal([]byte(said), &state)
	p.widgets = false
	for _, page := range state.Pages {
		for i, one := range page {
			if is, more := one.(map[string]any); more {
				page[i] = fmt.Sprintf("a widget or folder of %v", is["containerBundleIdentifier"])
				p.widgets = true
			}
		}
	}
	return state.Pages, said, err
}

func (p *iPhone) inView() (all []string) {
	pages, _, err := p.pages()
	if err != nil || len(pages) == 0 {
		return nil
	}
	first, second := p.names()
	for _, app := range []string{first, second} {
		if slices.Contains(pages[0], any(app)) {
			all = append(all, app)
		}
	}
	return all
}

// icon looks where iOS has put the app: how many pages to the side, and where on that page. The home screen is in front.
func (p *iPhone) icon(v *visit) (x, y float64, err error) {
	v.send(`{"t":"button","name":"home"}`) // on the home screen it leads to the first page
	time.Sleep(1500 * time.Millisecond)
	page, place := -1, 0
	var said string
	soon(15*time.Second, func() bool {
		var pages [][]any
		if pages, said, err = p.pages(); err != nil {
			return false
		}
		for i, one := range pages {
			if at := slices.Index(one, any(keeperID)); at >= 0 {
				page, place = i, at
				if put, there := p.put[p.model == names["tablet"]]; there {
					place = put
				}
			}
		}
		return page >= 0
	})
	if page < 0 {
		p.shot("no-icon")
		return 0, 0, fmt.Errorf("iOS does not say where it is: %v, %.1500s", err, said)
	}
	for range page {
		v.pulls(0.9, 0.1, 0.55)
		time.Sleep(1200 * time.Millisecond)
	}
	p.shot("the-page-with-its-icon")
	x, y = p.places(place)
	return x, y, nil
}

func (p *iPhone) launches() error { _, err := simctl("launch", p.now, keeperID); return err }

// The look stands for all settings of the phone.
func (p *iPhone) lays(what string) error {
	_, err := simctl("ui", p.now, "appearance", map[string]string{"changed": "dark"}[what])
	return err
}

func (p *iPhone) lies() string {
	is, err := simctl("ui", p.now, "appearance")
	if err != nil {
		return err.Error()
	}
	p.shot("the-home-screen")
	if is == "dark" {
		return "changed"
	}
	return is
}

func (p *iPhone) removes(app string) error { _, err := simctl("uninstall", p.now, app); return err }

func (p *iPhone) has() (all []string) {
	apps, _ := filepath.Glob(filepath.Join(p.data, "Containers/Bundle/Application/*/*.app"))
	for _, one := range apps {
		id, err := command.Run(context.Background(), 10*time.Second, "", "plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-", filepath.Join(one, "Info.plist"))
		if err != nil {
			p.t.say("an app without a name: %v", err)
			continue
		}
		all = append(all, strings.TrimSpace(id))
	}
	slices.Sort(all)
	return all
}

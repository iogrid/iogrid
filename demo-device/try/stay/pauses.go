package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/iogrid/iogrid/demo-device/internal/command"
	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// WHOLE=1 SHORT=pauses: a phone with one app is used and paused, three times in a row, and each next opening has to have all of it. Then an
// iPhone goes off by itself, in three ways. It counts how often a save was made once more because something still wrote, and says what
// that was. Only in the third one it is saved in use as well, twice: else what is there comes from the save at the end.

// secondTry is what the program says each time (stay.go).
const secondTry = "once more, for something of the phone still writes"

// noSave is what it says of one in use that did not come to anything.
const noSave = "this save does not count"

var saved = regexp.MustCompile(`saved: ([\d.]+) MB, packed in ([\d.]+) s and sent in ([\d.]+) s`)

// alone is what a phone has that can go off by itself.
type alone interface {
	parts() []keep.Part // what a save of it has. Only while it runs
	first() int         // its first program: when that has gone the phone is off
	falls() []fall
}

// fall is a way to go off that this program has not ordered.
type fall struct {
	what   string
	does   func() error
	writes bool // somebody goes on writing for a moment
}

// sum is what the last line says of one kind of ends.
type sum struct {
	saved, all, again, late int
	packed                  []string
}

func (s *sum) String() string {
	return fmt.Sprintf("%d of %d saved, %d second tries, %d things changed after the end of the system, packed: %s", s.saved, s.all, s.again, s.late, strings.Join(s.packed, ", "))
}

func (t *trial) pauses(o ofOwner, with *owned) error {
	t.fresh()
	t.service.Every = 0
	touches, there, looks, fell := 0, 0, 0, false
	opens := func(name string) (*visit, error) {
		fmt.Println("---", name)
		v, err := with.opens(with.first)
		if err != nil {
			return nil, err
		}
		if fell {
			t.say("what the phone before has left behind: %s", cmp.Or(v.line("of a phone before"), "nothing runs any more"))
		}
		if touches == 0 {
			with.finds(v, "a new phone is empty", "sign-in", "NEW", "touches", "0", "shared", "NEW")
		} else {
			bad := t.bad
			with.finds(v, "the app finds all again", "touches", strconv.Itoa(touches))
			if looks++; t.bad == bad {
				there++
			}
		}
		time.Sleep(3 * time.Second)
		v.tap(2)
		touches += 2
		return v, nil
	}
	var inOrder, byItself sum
	inUse, lost := 0, 0
	for i := range 3 {
		if i == 2 {
			t.service.Every = 10
		}
		v, err := opens(fmt.Sprintf("pause %d of 3", i+1))
		if err != nil {
			return err
		}
		if i == 2 {
			for range 2 {
				was, not := v.count("saved: "), v.count(noSave)
				// It rests up to a minute before it, needs some seconds, and is sent with 4 Mbit/s while somebody looks.
				for end := time.Now().Add(4 * time.Minute); v.count("saved: ") == was && v.count(noSave) == not && time.Now().Before(end); {
					time.Sleep(100 * time.Millisecond)
				}
				t.verdict(v.count("saved: ") > was, "it is saved while it is in use")
				v.tap(2)
				touches += 2
			}
			inUse, lost = v.count("saved: "), v.count(noSave)
			t.service.Every = 0
		}
		t.ends(v, o, &inOrder, v.close)
	}
	if off, ok := o.(alone); ok {
		for _, one := range off.falls() {
			v, err := opens(one.what)
			if err != nil {
				return err
			}
			file := filepath.Join(off.parts()[1].Folder, "Documents/left-behind")
			time.Sleep(20 * time.Second) // by itself iOS writes a setting down up to 14 s later, and nobody asks it for that here
			t.ends(v, o, &byItself, func() error {
				from := time.Now()
				if err := one.does(); err != nil {
					t.verdict(false, "%s: %v", one.what, err)
				}
				if one.writes {
					go writes(file, func() bool { return strings.Contains(strings.Join(v.heard(), "\n"), secondTry) })
				}
				return v.over(from)
			})
			fell = true
		}
		v, err := opens("the last opening")
		if err != nil {
			return err
		}
		t.ends(v, o, &inOrder, v.close)
	}
	if err := t.newest("phone.data"); err != nil {
		return err
	}
	fmt.Printf("ALL  paused in order: %s | in use: %d saved, %d did not count | off by itself: %s | all was there again in %d of %d openings\n",
		&inOrder, inUse, lost, &byItself, there, looks)
	return nil
}

// line is the last one with this in it.
func (v *visit) line(with string) (is string) {
	for _, one := range v.heard() {
		if strings.Contains(one, with) {
			is = one
		}
	}
	return is
}

// count is how often the program has said this.
func (v *visit) count(what string) int { return strings.Count(strings.Join(v.heard(), "\n"), what) }

// writes is a program that outlives its phone, until a second try is said.
func writes(file string, enough func() bool) {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	for n, end := 0, time.Now().Add(2*time.Minute); err == nil && time.Now().Before(end) && (n%1000 != 0 || !enough()); n++ {
		_, err = f.WriteString("x")
		time.Sleep(100 * time.Microsecond)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		fmt.Println("what still writes:", err)
	}
}

// ends has a visit end, and says what has become of its save.
func (t *trial) ends(v *visit, o ofOwner, all *sum, does func() error) {
	before, said := len(t.service.Versions()), len(v.heard())
	inUse := v.count("saved: ")
	var parts []keep.Part
	gone := make(chan time.Time, 1)
	if off, ok := o.(alone); ok {
		pid := off.first()
		parts = off.parts()
		go func() {
			for end := time.Now().Add(5 * time.Minute); syscall.Kill(pid, 0) == nil && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			gone <- time.Now()
		}()
	}
	err := does()
	time.Sleep(500 * time.Millisecond) // for the last lines
	lines := strings.Join(v.heard()[said:], "\n")
	again := strings.Count(lines, secondTry)
	pack := "nothing is saved"
	if m := saved.FindStringSubmatch(lines); m != nil {
		pack = m[0]
		all.packed = append(all.packed, fmt.Sprintf("%s MB in %s s", m[1], m[2]))
	}
	var done struct {
		Save int    `json:"last_save"`
		Why  string `json:"why"`
	}
	_ = json.Unmarshal([]byte(t.service.Done()), &done)
	good := len(t.service.Versions()) > before && done.Save > inUse && done.Why == "" // it counts the saves of one opening
	all.all++
	all.again += again
	if good {
		all.saved++
	}
	t.verdict(good, "it is saved, after %d second tries: %s; %s; the program ends with: %v", again, pack, t.service.Done(), err)
	if parts == nil {
		return
	}
	select {
	case at := <-gone:
		time.Sleep(3 * time.Second)
		late := later(parts, at)
		all.late += len(late)
		t.say("%d things of the save have changed after the end of the system", len(late))
		for i, one := range late {
			if i == 25 {
				fmt.Println("       ...")
				break
			}
			fmt.Println("      ", one)
		}
	default:
		t.say("the first program of the phone still lives")
	}
}

// later are the things of these parts that have changed since then: which time says so, and how much later.
func later(parts []keep.Part, since time.Time) (all []string) {
	for _, part := range parts {
		_ = filepath.WalkDir(part.Folder, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			name, _ := filepath.Rel(part.Folder, path)
			if name != "." && part.Leaves != nil && part.Leaves(name) {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			var is unix.Stat_t
			if unix.Lstat(path, &is) != nil {
				return nil
			}
			if at := time.Unix(is.Ctim.Unix()); at.After(since) {
				which := "only the time of the change (ctime)"
				if time.Unix(is.Mtim.Unix()).After(since) {
					which = "the time of the content too (mtime)"
				}
				all = append(all, fmt.Sprintf("%s/%s: %.3f s after it, %s", part.Name, name, at.Sub(since).Seconds(), which))
			}
			return nil
		})
	}
	return all
}

// The iPhone's side of it.

// parts has the folder of the app as the second one.
func (p *iPhone) parts() []keep.Part {
	is := func(folder string) bool { _, err := os.Stat(folder); return err == nil }
	all := keep.Folders{Keychain: filepath.Join(p.data, "Library/Keychains"), Homes: []keep.Named{{Name: keeperID, Folder: p.home}}}
	if p.shared != "" {
		all.Groups = append(all.Groups, keep.Named{Name: keeperGroup, Folder: p.shared})
	}
	for _, id := range []string{"com.apple.mobilesafari", "com.apple.DocumentsApp"} {
		if home, err := simctl("get_app_container", p.now, id, "data"); err == nil && is(home) {
			all.Homes = append(all.Homes, keep.Named{Name: id, Folder: home})
		}
	}
	parts := all.Parts(keep.RecipeWholeIPhone)
	for _, one := range keep.Own {
		if folder := filepath.Join(p.data, one.Folder); is(folder) {
			parts = append(parts, keep.Part{Name: one.Name, Folder: folder})
		}
	}
	return parts
}

func (p *iPhone) first() int {
	said, _ := command.Run(context.Background(), time.Minute, "", "ps", "-axww", "-o", "pid=", "-o", "command=")
	for line := range strings.Lines(said) {
		if strings.Contains(line, "launchd_sim ") && strings.Contains(line, p.now) {
			pid, _ := strconv.Atoi(strings.Fields(line)[0])
			return pid
		}
	}
	return 0
}

func (p *iPhone) falls() []fall {
	kills := func() error {
		if pid := p.first(); pid > 0 {
			return syscall.Kill(pid, syscall.SIGKILL)
		}
		return errors.New("its first program is not there")
	}
	return []fall{
		{"its first program is killed", kills, false},
		{"its first program is killed again", kills, false},
		{"its first program is killed, and something still writes", kills, true},
	}
}

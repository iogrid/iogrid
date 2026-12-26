package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/command"
)

// WHOLE=1 SHORT=settings: a phone with two apps, of which its owner opens only one. The settings of the other one and of the folder that both share
// have to stay as they are, byte for byte, also when iOS has read or got others before the saved data came.

// early stands in the place of xcrun, for the device alone. As soon as the second app is in, it gives iOS settings as those of a new phone, for this
// app and for the shared folder. So iOS has them in its memory each time, and not only when a program of its own was quick enough.
const early = `#!/bin/bash
real=%[1]q
[ "$1 $2" = "simctl install" ] || exec "$real" "$@"
"$real" "$@"
code=$?
if home="$("$real" simctl get_app_container "$3" %[2]s data 2> /dev/null)"; then
  IFS=$'\t' read -r name shared < <("$real" simctl get_app_container "$3" %[2]s groups)
  for file in "$home/Library/Preferences/%[2]s" "$shared/Library/Preferences/$name"; do
    "$real" simctl spawn "$3" defaults write "$file" new -int 1
    "$real" simctl spawn "$3" defaults export "$file" -
  done >> %[3]q 2>&1
fi
exit $code
`

// theirs are the files of these settings, without the ending.
func (p *iPhone) theirs() (all [2]string, err error) {
	home, err := simctl("get_app_container", p.now, secondID, "data")
	if err != nil {
		return all, err
	}
	said, err := simctl("get_app_container", p.now, secondID, "groups")
	if err != nil {
		return all, err
	}
	line, _, _ := strings.Cut(said, "\n")
	name, shared, ok := strings.Cut(line, "\t")
	if !ok {
		return all, fmt.Errorf("the second app shares no folder: %q", said)
	}
	return [2]string{filepath.Join(home, "Library/Preferences", secondID), filepath.Join(strings.TrimSpace(shared), "Library/Preferences", name)}, nil
}

func (p *iPhone) settings(o *owned) error {
	xcrun, err := exec.LookPath("xcrun")
	if err != nil {
		return err
	}
	folder, err := os.MkdirTemp("", "early-")
	if err != nil {
		return err
	}
	asked := filepath.Join(folder, "asked.txt")
	if err := os.WriteFile(filepath.Join(folder, "xcrun"), fmt.Appendf(nil, early, xcrun, secondID, asked), 0o755); err != nil {
		return err
	}
	of := [2]string{"the app that is not opened", "the shared folder"}
	read := func(files [2]string) (all [2]string) {
		for i, one := range files {
			raw, _ := os.ReadFile(one + ".plist")
			all[i] = string(raw)
		}
		return all
	}

	fmt.Println("--- 1. a new phone with two apps, both with settings")
	v, err := o.opens(o.first, o.second)
	if err != nil {
		return err
	}
	o.finds(v, "a new phone is empty", "sign-in", "NEW", "touches", "0", "shared", "NEW")
	files, err := p.theirs()
	if err != nil {
		return err
	}
	for _, one := range files {
		if _, err := simctl("spawn", p.now, "defaults", "write", one, "touches", "-int", "7"); err != nil {
			return err
		}
	}
	v.tap(3)
	time.Sleep(3 * time.Second)
	p.t.verdict(v.close() == nil, "it is closed and saved")
	was := read(files)
	for i, one := range was {
		p.t.verdict(one != "", "%s has settings: %d bytes", of[i], len(one))
	}

	for i := range 2 {
		fmt.Printf("--- %d. only the first app is opened, and iOS has other settings in its memory when the data comes\n", 2+i)
		p.t.env = []string{"PATH=" + folder + ":" + os.Getenv("PATH")}
		v, err = o.opens(o.first, o.second)
		p.t.env = nil
		if err != nil {
			return err
		}
		said, _ := os.ReadFile(asked)
		if n := strings.Count(string(said), "<key>new</key>"); n < 2 || strings.Contains(string(said), "<key>touches</key>") {
			p.t.verdict(false, "this tries nothing: iOS has to have both before the data comes: %.1500s", said)
		}
		if err := os.Remove(asked); err != nil {
			return err
		}
		if files, err = p.theirs(); err != nil {
			return err
		}
		touches := strconv.Itoa(3 + i)
		o.finds(v, "the app finds all again", "touches", touches, "left", touches)
		v.tap(1)
		time.Sleep(3 * time.Second)
		p.t.verdict(v.close() == nil, "it is closed and saved")
		for i, one := range read(files) {
			p.t.verdict(one == was[i], "the settings of %s are as they were, byte for byte", of[i])
			if one != was[i] {
				is, err := command.Run(context.Background(), 10*time.Second, "", "plutil", "-convert", "xml1", "-o", "-", files[i]+".plist")
				p.t.say("they are now: %s %v", strings.Join(strings.Fields(is), " "), err)
			}
		}
		others := slices.DeleteFunc(v.putIn(), func(name string) bool { return name == keeperID })
		p.t.verdict(len(others) == 0, "nothing is put into the settings of others: %q", others)
	}

	fmt.Println("--- 4. he opens the other one")
	if v, err = o.opens(o.first, o.second); err != nil {
		return err
	}
	home, err := simctl("get_app_container", p.now, secondID, "data")
	if err != nil {
		return err
	}
	if _, err := simctl("launch", p.now, secondID); err != nil {
		return err
	}
	has := ""
	soon(30*time.Second, func() bool {
		raw, _ := os.ReadFile(filepath.Join(home, "Library/Caches/said.txt"))
		has = found(string(raw))["setting"]
		return has != ""
	})
	p.t.verdict(has == "7", "it has its own setting: %q", has)
	p.t.verdict(v.close() == nil, "it is closed and saved")
	return errors.Join(p.t.newest("phone.data"), os.RemoveAll(folder))
}

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// pass is what a later call needs to come back to an open phone. Its key opens this one opening, and nothing after it. It lies in a file that
// only this user reads, and no output has it.
type pass struct {
	Phone    string    `json:"phone"`
	Name     string    `json:"name"`
	Platform string    `json:"platform"`
	Service  string    `json:"service"`
	Demo     string    `json:"opening"`
	Key      string    `json:"key"`
	Idle     int       `json:"idle_seconds"`
	Look     *lastLook `json:"look,omitempty"`
}

// lastLook is what --n and the points of a picture are about: what was really shown, and nothing that the tool only asked for itself.
type lastLook struct {
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// Shown is the last list, by the numbers that stood in it.
	Shown map[int]spot `json:"shown,omitempty"`
}

// spot is as much of a thing as it takes to find it again. What it says is not in it, so no text of a screen stays behind on the disk.
type spot struct {
	Mark  string  `json:"mark"`
	Twins int     `json:"twins,omitempty"` // how many others on that screen had the same mark
	Near  string  `json:"near,omitempty"`  // the marks of what stands before and behind it, for one with twins
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
}

// seen is the size of the last picture.
func (is *pass) seen() (w, h int) {
	if is.Look == nil {
		return 0, 0
	}
	return is.Look.Width, is.Look.Height
}

// phoneStateDir is the folder of this user for what a program keeps from one call to the next.
func phoneStateDir() (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(dir) {
		var err error
		if runtime.GOOS == "linux" {
			dir, err = os.UserHomeDir()
			dir = filepath.Join(dir, ".local", "state")
		} else {
			dir, err = os.UserConfigDir()
		}
		if err != nil {
			return "", errors.New("there is no folder for the state of the tool: set XDG_STATE_HOME to one of your own")
		}
	}
	return filepath.Join(dir, configDirName, "phones"), nil
}

var isPhoneID = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]{0,63}$`).MatchString

func (p *phoneTool) keeps(is *pass) error {
	if !isPhoneID(is.Phone) {
		return errors.New("the service gives the phone an id that is none")
	}
	raw, err := json.Marshal(is)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.state, 0o700); err != nil {
		return err
	}
	return writeWhole(filepath.Join(p.state, is.Phone+".json"), raw)
}

func (p *phoneTool) forgets(id string) {
	if isPhoneID(id) {
		_ = os.Remove(filepath.Join(p.state, id+".json"))
	}
}

// writeWhole writes a file that only this user can read. Another call sees the old one or the new one, never a part.
func writeWhole(file string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".iogrid-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), file); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return nil
}

// passOf finds the pass of a phone that was opened with this tool. Only when there is none the service is asked, for the right word.
func (p *phoneTool) passOf(ctx context.Context, who string) (*pass, error) {
	var found []*pass
	files, err := os.ReadDir(p.state)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, file := range files {
		id, is := strings.CutSuffix(file.Name(), ".json")
		if !is || !isPhoneID(id) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(p.state, file.Name()))
		var one pass
		if err != nil || json.Unmarshal(raw, &one) != nil || one.Phone != id || one.Service != p.c.base {
			continue
		}
		if id == who {
			return &one, nil
		}
		if strings.EqualFold(one.Name, who) {
			found = append(found, &one)
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	if len(found) > 1 {
		return nil, refuse(exitNoPhone, "%d open phones are called %s: take the id that \"iogrid phone list\" shows", len(found), quote(who))
	}
	if p.c.apiKey == "" {
		return nil, notOpen(who, "")
	}
	phone, err := p.phone(ctx, who)
	if err != nil {
		return nil, err
	}
	switch phone.State {
	case "deleted":
		return nil, isDeleted(phone)
	case "running":
		return nil, notOpen(phone.ID, "the phone is open, but was not opened with this tool on this computer")
	case "saving":
		return nil, notOpen(phone.ID, "the phone is paused, and its files are still being saved")
	}
	return nil, notOpen(phone.ID, "the phone is paused")
}

func notOpen(id, why string) error {
	return refuse(exitNotOpen, "%s: \"iogrid phone open %s\" opens it", cmp.Or(why, "the phone is not open here"), printable(id))
}

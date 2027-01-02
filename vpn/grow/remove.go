//go:build unix

package grow

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/iogrid/iogrid/vpn/earn"
)

// What the package of the whole ioGrid lays down (installer/macos/scripts/postinstall), and where the rest of it lives.
const (
	programs = "/usr/local/iogrid"
	laidDown = programs + "/package/iogridd"
	tools    = "/usr/local/libexec/iogrid"
	command  = "/usr/local/bin/iogridd"
	receipt  = "org.iogrid.daemon"
	state    = "/private/var/iogrid"
	public   = "/Library/Application Support/iogrid"
	// note is in both folders: what was kept, for root and for everybody to read (daemon/crates/core/src/kept.rs).
	note = "/kept.json"

	app = "/Applications/iogridd.app"
	vpn = "/Library/PrivilegedHelperTools/io.iogrid.vpn"
)

// canStay is what the person is asked about when nobody says what there is.
var canStay = []earn.Kept{
	{ID: "iphone", Name: "Downloads for iPhone apps"}, {ID: "android", Name: "Downloads for Android apps"},
	{ID: "models", Name: "AI models"}, {ID: "settings", Name: "Settings"},
}

// CanStay says whether something with this word can be kept.
func CanStay(id string) bool {
	return slices.ContainsFunc(canStay, func(k earn.Kept) bool { return k.ID == id })
}

// Sizes is what the person is asked before ioGrid is taken away.
type Sizes struct {
	Kept []Stay `json:"kept_can"`
	// Always is what goes each time.
	Always int64 `json:"always_bytes"`
}

// Stay is one thing that can stay.
type Stay struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

// Sizes looks, and changes nothing.
func (m *Mac) Sizes(ctx context.Context) Sizes {
	if m.isInstalled() {
		// For some seconds after a change it does not answer.
		short, stop := context.WithTimeout(ctx, min(m.Starts, 10*time.Second))
		_, _ = m.settled(short)
		stop()
	}
	found, err := m.Daemon.Sizes(ctx)
	if err != nil {
		found, _ = m.noted(public)
		// What is here only iogridd could say. So everything is asked about, without a size.
		if m.isInstalled() || found == nil && m.isThere(program) {
			found = canStay
		}
	}
	s := Sizes{Kept: []Stay{}}
	for _, k := range found {
		s.Kept = append(s.Kept, Stay{k.ID, k.Name, k.Bytes})
	}
	for _, place := range []string{app, vpn, programs, tools} {
		_ = filepath.WalkDir(m.at(place), func(_ string, one fs.DirEntry, err error) error {
			if err != nil || !one.Type().IsRegular() {
				return nil //nolint:nilerr // what nobody may read does not count
			}
			if is, err := one.Info(); err == nil {
				s.Always += is.Size()
			}
			return nil
		})
	}
	return s
}

// Remove takes the whole ioGrid and the VPN off this Mac, but for what keep names: that stays where it lies, and the next
// installation finds it. It is a row of steps of which each can be done again. Whatever stops one of them, the same once more
// goes on from there. The VPN and the app go last, so that there is somebody to ask again.
func (m *Mac) Remove(ctx context.Context, keep []string, forget bool) (err error) {
	open, err := m.alone()
	if err != nil {
		return err
	}
	defer open()
	defer func() {
		if err != nil {
			m.log.Print("it ends: ", err)
		}
	}()
	ctx = context.WithoutCancel(ctx)
	if err := m.removeWhole(ctx, keep); err != nil {
		return err
	}
	if err := m.forgetKept(keep); err != nil {
		return err
	}
	script := []string{"/bin/sh", "-c", m.Removes, "uninstall", "--app-ends-itself"}
	if forget {
		script = append(script, "--forget")
	}
	return m.order(ctx, script...)
}

// removeWhole lets iogridd take itself away, because it knows what of its folder is what.
func (m *Mac) removeWhole(ctx context.Context, keep []string) error {
	its := program
	if !m.isThere(its) {
		its = laidDown // its installation has failed
	}
	if !m.isThere(its) {
		if m.isThere(label) {
			return No{earn.Broken, "The program of ioGrid is missing on this Mac. Install ioGrid again, then remove it here."}
		}
		return m.removePrograms()
	}
	words := []string{m.at(its), "remove-service"}
	if len(keep) > 0 {
		words = append(words, "--keep", strings.Join(keep, ","))
	}
	// One that does not know --keep ends here. Without that word it would delete what the person has ticked.
	if err := m.order(ctx, words...); err != nil {
		return err
	}
	if err := m.Run(ctx, func(line string) { m.log.Print(line) }, "/usr/sbin/pkgutil", "--forget", receipt); err != nil {
		m.log.Print("macOS knows no such package: ", err)
	}
	return m.removePrograms()
}

func (m *Mac) removePrograms() error {
	if to, err := os.Readlink(m.at(command)); err == nil && strings.HasPrefix(to, programs+"/") {
		if err := os.Remove(m.at(command)); err != nil {
			return err
		}
	}
	return os.RemoveAll(m.at(programs))
}

// forgetKept takes away what was kept at a time before and is not any more. Where iogridd has just done it, nothing is left
// to do.
func (m *Mac) forgetKept(keep []string) error {
	if !m.isThere(state+note) && !m.isThere(public+note) {
		return nil
	}
	if len(keep) == 0 {
		return errors.Join(os.RemoveAll(m.at(state)), os.RemoveAll(m.at(public)))
	}
	// The one that nobody but root can have written.
	kept, err := m.noted(state)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // somebody has cleared that folder himself, and the rest has to go all the same
	}
	if err != nil {
		return err
	}
	var stays, goes []earn.Kept
	var safe []string
	for _, k := range kept {
		if slices.Contains(keep, k.ID) {
			stays, safe = append(stays, k), append(safe, k.Places...)
		} else {
			goes = append(goes, k)
		}
	}
	if len(goes) == 0 {
		return nil
	}
	// No name and no link leads out of it.
	folder, err := os.OpenRoot(m.at(state))
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	for _, k := range goes {
		for _, place := range k.Places {
			if slices.ContainsFunc(safe, func(its string) bool { return isIn(its, place) || isIn(place, its) }) {
				continue // both need it
			}
			if err := folder.RemoveAll(place); err != nil {
				return err
			}
		}
	}
	// After that, so that a stop before it leaves nothing that nobody knows of.
	text, err := json.Marshal(map[string]any{"kept": append([]earn.Kept{}, stays...)})
	if err != nil {
		return err
	}
	return errors.Join(m.put(state+note, text, 0o600), m.put(public+note, text, 0o644))
}

func isIn(one, folder string) bool { return one == folder || strings.HasPrefix(one, folder+"/") }

// noted is what was kept when ioGrid was taken away the last time.
func (m *Mac) noted(folder string) ([]earn.Kept, error) {
	text, err := os.ReadFile(m.at(folder + note))
	if err != nil {
		return nil, err
	}
	var is struct {
		Kept []earn.Kept `json:"kept"`
	}
	err = json.Unmarshal(text, &is)
	return is.Kept, err
}

// order does one command and writes down what it says. When it fails, the person hears its reason.
func (m *Mac) order(ctx context.Context, command ...string) error {
	reason := ""
	err := m.Run(ctx, func(line string) {
		m.log.Print(line)
		for _, start := range []string{"Error: ", "iogrid-vpn: "} {
			if said, isIt := strings.CutPrefix(line, start); isIt && reason == "" {
				reason = said
			}
		}
		if strings.Contains(line, "unexpected argument '--keep'") {
			reason = "the ioGrid on this Mac is older than this app and cannot keep anything yet. Nothing was removed. It gets its next version by itself within a day"
		}
	}, command...)
	if err == nil {
		return nil
	}
	return errors.Join(No{earn.Broken, sentence(reason)}, err)
}

func sentence(text string) string {
	for i, first := range text {
		if text = string(unicode.ToUpper(first)) + text[i+len(string(first)):]; !strings.HasSuffix(text, ".") {
			text += "."
		}
		break
	}
	return text
}

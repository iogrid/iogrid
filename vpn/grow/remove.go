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
	"syscall"
	"time"
	"unicode"

	"github.com/iogrid/iogrid/vpn/computer"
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

// canStay is all that there can be when nobody says what there is: by the folders, and the two kinds of images have theirs
// together (daemon/crates/core/src/kept.rs).
var canStay = []earn.Kept{
	{ID: "iphone", Name: "Downloads for iPhone apps", Places: []string{"tart", "tart-incoming", "ios-image"}},
	{ID: "android", Name: "Downloads for Android apps", Places: []string{"tart", "tart-incoming", "ios-image"}},
	{ID: "models", Name: "AI models", Places: []string{"ai", "ai-marks"}},
	{ID: "settings", Name: "Settings", Places: []string{
		"cert.pem", "key.pem", "config.toml", "bearer.txt", "wg.key", "signing.key", "provider_id", "paused",
	}},
}

// ours is what iogridd has in its folder (STATE_NAMES in installer/install.sh). Anything else there is somebody else's.
const ours = "config.toml connect.json cert.pem key.pem bearer.txt wg.key signing.key provider_id adopted-from paused run " +
	"ios-builds iogridd.log vm.sock program.sock update-wanted ios-image tart tart-incoming ai ai-marks " +
	"share-internet-yes share-internet-limits.json share-internet-asks-again share-my-internet " +
	"share-my-internet-limits.json share-my-internet-month.json kept.json sign-in-help.json own-devices " +
	"own-devices.json own-devices.new Library .CFUserTextEncoding"

func isOurs(name string) bool {
	name, _, _ = strings.Cut(name, ".tmp.")
	return slices.Contains(strings.Fields(ours), strings.TrimSuffix(name, ".back"))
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
		found, err = m.noted(public)
		// What is here only iogridd could say, or what it has written down. So everything is asked about, without a size:
		// whoever hears of nothing keeps nothing.
		if m.isInstalled() || err != nil && (m.isThere(program) || m.mayHold()) {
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

// mayHold says whether something of iogridd's can lie in its folder. Only root may look into one with downloads.
func (m *Mac) mayHold() bool {
	all, err := os.ReadDir(m.at(state))
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return slices.ContainsFunc(all, func(one fs.DirEntry) bool { return isOurs(one.Name()) })
}

// Gone is how a removal has ended.
type Gone struct {
	Kept []string `json:"kept"`
	// Words is what only the person can still take away, with the line to type.
	Words string `json:"words,omitempty"`
}

// Remove takes the whole ioGrid and the VPN off this Mac, but for what keep names: that stays where it lies, and the next
// installation finds it. Without a word all stays that took a day to come, and with nothing of that kind the number of the VPN
// goes too. It is a row of steps of which each can be done again. Whatever stops one of them, the same once more goes on from
// there. The VPN and the app go last, so that there is somebody to ask again.
func (m *Mac) Remove(ctx context.Context, keep []string, forget bool) (is Gone, err error) {
	open, err := m.alone()
	if err != nil {
		return Gone{}, err
	}
	defer open()
	defer func() {
		if err != nil {
			m.log.Print("it ends: ", err)
		}
	}()
	ctx = context.WithoutCancel(ctx)
	nobodySaid := len(keep) == 0 && !forget
	if nobodySaid {
		for _, k := range canStay {
			keep = append(keep, k.ID)
		}
	}
	if is.Words, err = m.removeWhole(ctx, keep); err != nil {
		return Gone{}, err
	}
	if is.Kept, err = m.leave(keep); err != nil {
		return Gone{}, err
	}
	script := []string{"/bin/sh", "-c", m.Removes, "uninstall", "--app-ends-itself"}
	if forget || nobodySaid && len(is.Kept) == 0 {
		script = append(script, "--forget")
	}
	if err := m.order(ctx, script...); err != nil {
		if m.isThere(vpn) {
			return Gone{}, err
		}
		// Nobody is left to ask again, so this is the end, and the person hears what is still there.
		said := Refusal(err).Words
		if said == "" {
			said = "Something of the VPN or of this app could not be removed."
		}
		is.Words = strings.TrimSpace(said + "\n" + is.Words)
	}
	return is, nil
}

// removeWhole lets iogridd take itself away, because it knows what of its folder is what. words is what it had to leave to the
// person.
func (m *Mac) removeWhole(ctx context.Context, keep []string) (words string, err error) {
	its := program
	if !m.isThere(its) {
		its = laidDown // its installation has failed
	}
	foreign := ""
	if m.isThere(its) {
		foreign = m.foreign(its)
	}
	switch isSetUp := m.isThere(label); {
	case !m.isThere(its) && isSetUp:
		return "", No{earn.Broken, "The program of ioGrid is missing on this Mac. Install ioGrid again, then remove it here."}
	case foreign != "" && isSetUp:
		return "", No{earn.Broken, "Nothing was removed, because " + foreign}
	case !m.isThere(its) || foreign != "":
		// No service was ever set up with it, or it is gone. Nothing in there is started.
		return "", m.removePrograms()
	}
	if old := m.version(ctx, its); len(keep) > 0 && old != "" && computer.IsNewer(m.Own, old) {
		// One from before 0.1.25 cannot keep anything. That of this version can, and knows what the older one has laid where.
		err := m.install(ctx)
		if e := os.Remove(m.at(works)); e != nil && !errors.Is(e, fs.ErrNotExist) {
			m.log.Print("the page of the parts still shows it: ", e)
		}
		if err != nil {
			return "", err
		}
		its = program
	}
	command := []string{m.at(its), "remove-service"}
	if len(keep) > 0 {
		command = append(command, "--keep", strings.Join(keep, ","))
	}
	// One that does not know --keep ends here. Without that word it would delete what the person has ticked.
	if err := m.order(ctx, command...); err != nil {
		if !isTheAccount(err) {
			return "", err
		}
		words = Refusal(err).Words
	}
	if err := m.Run(ctx, func(line string) { m.log.Print(line) }, "/usr/sbin/pkgutil", "--forget", receipt); err != nil {
		m.log.Print("macOS knows no such package: ", err)
	}
	return words, m.removePrograms()
}

// isTheAccount: all of iogridd is gone but its account, which macOS lets nobody delete without asking at the screen. That holds
// up nothing else. It ends with a number of its own then (ONLY_THE_ACCOUNT in daemon/crates/platform-mac/src/service.rs), and
// until 0.1.24 it only said so.
func isTheAccount(err error) bool {
	var ended interface{ ExitCode() int }
	return errors.As(err, &ended) && ended.ExitCode() == 4 ||
		strings.HasPrefix(Refusal(err).Words, "This could not be removed: the account _iogrid")
}

// foreign says why this file is not safe to start as root, and what helps: somebody else can have put another one there. Empty:
// nobody can. The installer asks the same before it puts one there (check_folder in installer/install.sh).
func (m *Mac) foreign(file string) string {
	const again = ". Install ioGrid again, then remove it here."
	var folders []string
	root := filepath.Clean(m.Root)
	for at := m.at(file); ; at = filepath.Dir(at) {
		shown := filepath.Join("/", strings.TrimPrefix(at, root))
		is, err := os.Lstat(at)
		if err != nil {
			return "macOS does not say whose " + shown + " is" + again
		}
		if is.Mode()&fs.ModeSymlink != 0 {
			return shown + " is a link" + again
		}
		its, isKnown := is.Sys().(*syscall.Stat_t)
		if !isKnown || int(its.Uid) != os.Geteuid() || is.Mode().Perm()&0o022 != 0 {
			if !is.IsDir() {
				return "others than root can change " + shown + again
			}
			folders = append(folders, "'"+shown+"'")
		}
		if at == root {
			break
		}
	}
	if len(folders) == 0 {
		return ""
	}
	all := strings.Join(folders, " ")
	return "others than root can change where its program lies. Repair that in the Terminal, then try again: sudo chown root " + all + "; sudo chmod go-w " + all
}

func (m *Mac) removePrograms() error {
	if to, err := os.Readlink(m.at(command)); err == nil && strings.HasPrefix(to, programs+"/") {
		if err := os.Remove(m.at(command)); err != nil {
			return err
		}
	}
	return os.RemoveAll(m.at(programs))
}

// leave makes the folder of iogridd what keep says, and returns what stays there. Where iogridd has just done that itself there is
// nothing left to do. Root goes by the note that only root can have written, and without one by the folders.
func (m *Mac) leave(keep []string) (ids []string, err error) {
	ids = []string{}
	// No name and no link leads out of it.
	folder, err := os.OpenRoot(m.at(state))
	if errors.Is(err, fs.ErrNotExist) {
		return ids, os.RemoveAll(m.at(public))
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = folder.Close() }()
	kept, unread := m.noted(state)
	if unread != nil || len(kept) == 0 {
		kept = canStay
	}
	// What cannot be looked at counts as here.
	isHere := func(place string) bool { _, err := folder.Lstat(place); return !errors.Is(err, fs.ErrNotExist) }
	var stays, goes []earn.Kept
	var safe []string
	for _, k := range kept {
		switch {
		case !slices.Contains(keep, k.ID):
			goes = append(goes, k)
		case slices.ContainsFunc(k.Places, isHere):
			ids, stays, safe = append(ids, k.ID), append(stays, k), append(safe, k.Places...)
		}
	}
	if len(stays) == 0 {
		return ids, m.clear(folder)
	}
	for _, k := range goes {
		for _, place := range k.Places {
			if slices.ContainsFunc(safe, func(its string) bool { return isIn(its, place) || isIn(place, its) }) {
				continue // both need it
			}
			if err := folder.RemoveAll(place); err != nil {
				return nil, err
			}
		}
	}
	if _, err := m.noted(public); err == nil && unread == nil && len(goes) == 0 {
		return ids, nil
	}
	// After that, so that a stop before it leaves nothing that nobody knows of.
	text, err := json.Marshal(map[string]any{"kept": stays})
	if err != nil {
		return nil, err
	}
	return ids, errors.Join(m.put(state+note, text, 0o600), os.MkdirAll(m.at(public), 0o755), m.put(public+note, text, 0o644))
}

// clear takes away all that is iogridd's in its folder, and the folder too when nobody else has something in it.
func (m *Mac) clear(folder *os.Root) error {
	all, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		return err
	}
	for _, one := range all {
		if isOurs(one.Name()) {
			if err := folder.RemoveAll(one.Name()); err != nil {
				return err
			}
		}
	}
	if os.Remove(m.at(state)) != nil {
		// It was closed while downloads were in it. What is left is not ours to hide.
		err = os.Chmod(m.at(state), 0o755) //nolint:gosec // for everybody to look into
	}
	return errors.Join(err, os.RemoveAll(m.at(public)))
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
	itself := func(place string) bool { return filepath.Clean(place) == "." }
	if slices.ContainsFunc(is.Kept, func(k earn.Kept) bool { return slices.ContainsFunc(k.Places, itself) }) {
		return nil, errors.New("a note that names the whole folder")
	}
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
		text = string(unicode.ToUpper(first)) + text[i+len(string(first)):]
		// Somebody copies the line that he has to type.
		if !strings.HasSuffix(text, ".") && !strings.Contains(text, ": sudo ") {
			text += "."
		}
		break
	}
	return text
}

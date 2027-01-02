//go:build unix

// Package grow is what the app of a Mac asks of this program besides the VPN: what the Mac can do for others, what of it is
// on, and the whole ioGrid that does it, which comes on a click (docs/adr/0036, docs/contracts/earn-computer-v1.md). Only a
// Mac uses it. It is built for every unix so that its tests run there.
package grow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/vpn/earn"
)

// Where the whole ioGrid stands on a Mac (installer/install.sh), and what this package writes.
const (
	label   = "/Library/LaunchDaemons/org.iogrid.daemon.plist"
	program = "/usr/local/iogrid/iogridd"
	// Folder is for the system alone, and the uninstall of the VPN takes it along.
	Folder = "/Library/Application Support/iogrid-vpn/earn"
	lock   = Folder + "/lock"
	notes  = Folder + "/log" // of the last run as root, for whoever repairs it
	// Apple's installer says only that it failed. postinstall writes here why.
	why = Folder + "/why"
	// Everybody reads here how far it is. postinstall sees by it that the app has asked, and who writes it.
	works = "/var/run/iogrid-vpn-earn.json"

	// PackageBytes is about what comes over the network: 0.1.24 has 15 MB.
	PackageBytes = 15_000_000
)

// Fetcher gets the package of the whole ioGrid, and proves it.
type Fetcher interface {
	Fetch(ctx context.Context, tell func(share float64)) (file string, err error)
	Forget() error
}

// Mac is this computer. A test has one of its own.
type Mac struct {
	Root   string // "/"
	Own    string // the version of this program
	Daemon earn.Daemon
	Whole  Fetcher
	Looks  func() Looks
	// Open are the parts that somebody can use today.
	Open func(ctx context.Context) []string
	// Run does one command of macOS, and hands on each line that it says.
	Run func(ctx context.Context, heard func(line string), command ...string) error
	// Removes is the script that takes the VPN and the app away.
	Removes string
	// Between two looks, and how long iogridd may take to come up.
	Pause, Starts time.Duration

	log *log.Logger
}

// Looks is what decides whether this Mac can have a part.
type Looks struct {
	IsApple  bool // its chip
	MemoryGB uint64
	MacOS    int
}

// Answer is all that the app shows.
type Answer struct {
	Parts []Part `json:"parts"`
	// Account is the one that this Mac works for, for the person who may switch.
	Account string `json:"account"`
	Whole   Whole  `json:"whole"`
	Work    Work   `json:"work"`
}

// Part is one thing that this Mac can do for others.
type Part struct {
	ID    string   `json:"id"`
	There bool     `json:"there"`
	On    bool     `json:"on"`
	Open  bool     `json:"open"`
	State string   `json:"state"`
	Means []string `json:"means"`
	// Cannot says why it cannot be switched on here.
	Cannot        string `json:"cannot"`
	Words         string `json:"words"`
	DownloadBytes int64  `json:"download_bytes"`
	DiskBytes     int64  `json:"disk_bytes"`
}

// Whole is the program behind the parts.
type Whole struct {
	There bool `json:"there"`
	// Awaited: it is there and does not answer, as for some seconds after each change.
	Awaited       bool   `json:"awaited"`
	Version       string `json:"version"`
	Mine          bool   `json:"mine"`
	Connected     bool   `json:"connected"`
	DownloadBytes int64  `json:"download_bytes"`
}

// No is a refusal. Words say more than its code, or nothing.
type No struct {
	Code  earn.Problem `json:"error"`
	Words string       `json:"words,omitempty"`
}

func (n No) Error() string {
	if n.Words != "" {
		return n.Words
	}
	return n.Code.Error()
}

// Unwrap gives its code.
func (n No) Unwrap() error { return n.Code }

// Refusal is an error as the app gets it.
func Refusal(err error) No {
	no := No{Code: earn.Of(err)}
	_ = errors.As(err, &no)
	return no
}

// kind is a part as it is before the whole ioGrid is here to say more: what it needs, and at most how much of the network
// and of the disk it takes. Parts of the daemon (services/parts.rs, workload-ios) say the exact numbers later.
type kind struct {
	id             string
	memory         uint64 // GB. 0: any Mac has it
	macOS          int
	download, disk int64 // GB
}

var kinds = []kind{
	{id: "internet"},
	{id: "models", memory: 8, macOS: 15, download: 5, disk: 5},
	{id: "programs", memory: 8, macOS: 26},
	{id: "iphone", memory: 16, macOS: 15, download: 69, disk: 85},
	{id: "android", memory: 8, macOS: 15, download: 5, disk: 5},
}

func (k kind) cannot(l Looks) string {
	if k.memory == 0 || l.IsApple && l.MemoryGB >= k.memory && l.MacOS >= k.macOS {
		return ""
	}
	return fmt.Sprintf("It needs an Apple chip, %d GB of memory and macOS %d.", k.memory, k.macOS)
}

const gb = 1_000_000_000

func (m *Mac) at(file string) string { return filepath.Join(m.Root, file) }

func (m *Mac) isThere(file string) bool {
	_, err := os.Stat(m.at(file))
	return err == nil
}

func (m *Mac) isInstalled() bool { return m.isThere(label) && m.isThere(program) }

// Parts is how everything is now.
func (m *Mac) Parts(ctx context.Context) Answer {
	opens := make(chan []string, 1)
	go func() { opens <- m.Open(ctx) }()
	now, err := m.Daemon.Modules(ctx)
	return m.answer(now, err, <-opens)
}

func (m *Mac) answer(now earn.Modules, err error, open []string) Answer {
	// One that does not know the question is as good as none: the next one comes over it.
	isInstalled := m.isInstalled() && !errors.Is(err, earn.ErrTooOld)
	a := Answer{Account: now.Account, Work: m.work(), Whole: Whole{
		There: isInstalled, Awaited: isInstalled && err != nil, Version: now.Version, Mine: now.Mine, Connected: now.Connected, DownloadBytes: PackageBytes,
	}}
	looks := m.Looks()
	var kept []earn.Kept
	if !isInstalled {
		kept, _ = m.noted(public)
	}
	for _, k := range kinds {
		p := Part{ID: k.id, There: isInstalled, State: earn.StateOff, Means: []string{}, DownloadBytes: k.download * gb, DiskBytes: k.disk * gb}
		switch {
		case err == nil:
			i := slices.IndexFunc(now.Parts, func(one earn.Part) bool { return one.ID == k.id })
			if i < 0 {
				continue
			}
			is := now.Parts[i]
			p.State, p.Words, p.Cannot = is.State, is.Words, is.Cannot
			p.Means = append(p.Means, is.Means...)
			// The app joins this Mac first, without asking.
			if k.id == "internet" && !now.Connected {
				p.Cannot = ""
			}
			if is.Here != nil {
				p.There = p.There && *is.Here
			}
			if is.Here != nil && *is.Here {
				p.DownloadBytes = 0
			}
		case isInstalled:
			p.State = earn.StateStarting
		default:
			p.Cannot = k.cannot(looks)
			// It was kept when ioGrid was taken away, and the next one finds it.
			if slices.ContainsFunc(kept, func(one earn.Kept) bool { return one.ID == k.id && one.Whole }) {
				p.There, p.DownloadBytes = true, 0
			}
		}
		p.On = p.State != earn.StateOff && !a.Whole.Awaited
		p.Open = p.On || slices.Contains(open, k.id)
		a.Parts = append(a.Parts, p)
	}
	return a
}

// Switch switches a part, for the person who has set ioGrid up here. agreed: he has read what the part means.
func (m *Mac) Switch(ctx context.Context, id string, on, agreed bool) (Answer, error) {
	if !slices.ContainsFunc(kinds, func(k kind) bool { return k.id == id }) {
		return Answer{}, earn.NotHere
	}
	now, err := m.settled(ctx)
	if err != nil && (on || m.isInstalled()) {
		return Answer{}, noAnswer(err)
	}
	is := now.Part(id)
	switch {
	case !on && is.State == earn.StateOff:
		return m.answer(now, err, m.Open(ctx)), nil
	case !now.Mine:
		return Answer{}, earn.NotAllowed
	case on && is.Cannot != "":
		return Answer{}, No{earn.NotHere, is.Cannot}
	case on && !agreed:
		return Answer{}, earn.ReadFirst
	case on && is.State == earn.StateOff && !slices.Contains(m.Open(ctx), id):
		return Answer{}, earn.Coming
	}
	return m.ask(ctx, id, func() error {
		if on {
			_, err = m.Daemon.Agree(ctx, id)
		} else {
			_, err = m.Daemon.Switch(ctx, id, false)
		}
		return err
	})
}

// Join puts this Mac into the account of which token is a pairing token. In another account than before it is a new Mac, and
// nothing of what the person before has chosen about people at the VPN counts. In the same one it stays what it is.
func (m *Mac) Join(ctx context.Context, token string) (Answer, error) {
	now, err := m.settled(ctx)
	if err != nil {
		return Answer{}, noAnswer(err)
	}
	if !now.Mine {
		return Answer{}, earn.NotAllowed
	}
	return m.ask(ctx, "", func() error {
		_, err := m.Daemon.Join(ctx, token)
		return err
	})
}

// ask has one thing done, and waits until iogridd is back from that. It starts again some seconds after each change, so it can
// go in the middle of the next question; whatever is asked for here may be asked for twice.
func (m *Mac) ask(ctx context.Context, part string, what func() error) (Answer, error) {
	err := what()
	if errors.Is(err, earn.ErrNotThere) {
		if _, err = m.settled(ctx); err == nil {
			err = what()
		}
	}
	if err != nil {
		return Answer{}, noAnswer(err)
	}
	now, err := m.settled(ctx, part)
	if err != nil {
		return Answer{}, noAnswer(err)
	}
	return m.answer(now, nil, m.Open(ctx)), nil
}

// noAnswer: what iogridd says in a sentence goes to the person as it is.
func noAnswer(err error) error {
	code := earn.Of(err)
	if code != earn.Broken || errors.Is(err, earn.ErrNotThere) || errors.Is(err, earn.ErrTooOld) || err == earn.Broken { //nolint:errorlint // the code alone
		return code
	}
	return No{earn.Broken, err.Error()}
}

// settled waits: iogridd starts again for a change, and for a moment nobody answers.
func (m *Mac) settled(ctx context.Context, ids ...string) (earn.Modules, error) {
	for end := time.Now().Add(m.Starts); ; {
		now, err := m.Daemon.Modules(ctx)
		isStarting := errors.Is(err, earn.ErrNotThere) && m.isInstalled() ||
			slices.ContainsFunc(ids, func(id string) bool { return now.Part(id).State == earn.StateStarting })
		if !isStarting || time.Now().After(end) {
			return now, err
		}
		if err := m.wait(ctx); err != nil {
			return now, err
		}
	}
}

func (m *Mac) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(m.Pause):
		return nil
	}
}

// Work is what is being added or taken away now.
type Work struct {
	// Part is empty: what comes is the program behind all of them.
	Part string `json:"part"`
	Step string `json:"step"`
	// In bytes while it is fetched, and in parts of a hundred later.
	Done  int64        `json:"done"`
	Of    int64        `json:"of"`
	Error earn.Problem `json:"error"`
	Words string       `json:"words,omitempty"`
	// Process does it.
	Process int `json:"process,omitempty"`
}

// So long an end is shown to whoever comes back to the app.
const shown = time.Minute

func (m *Mac) work() Work {
	file := m.at(works)
	text, err := os.ReadFile(file)
	is, old := os.Stat(file)
	var w Work
	if err != nil || old != nil || json.Unmarshal(text, &w) != nil {
		return Work{}
	}
	isOver := w.Step == earn.Done || w.Error != ""
	if isOver && time.Since(is.ModTime()) > shown {
		return Work{}
	}
	// The power or somebody has ended it. What it was doing is done anew by the next one.
	if !isOver && !isAlive(w.Process) {
		w.Error = earn.Broken
	}
	w.Process = 0
	return w
}

func isAlive(process int) bool {
	err := syscall.Kill(process, 0)
	return process > 0 && (err == nil || errors.Is(err, syscall.EPERM))
}

// tell writes down how far it is. What it cannot write stops nothing.
func (m *Mac) tell(w Work) {
	w.Process = os.Getpid()
	text, err := json.Marshal(w)
	if err == nil {
		_ = m.put(works, append(text, '\n'), 0o644)
	}
}

// put writes a file in one step, so that nobody reads half of it.
func (m *Mac) put(file string, text []byte, mode os.FileMode) error {
	file = m.at(file)
	f, err := os.CreateTemp(filepath.Dir(file), ".iogrid-*")
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err = errors.Join(err, f.Chmod(mode), f.Close()); err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

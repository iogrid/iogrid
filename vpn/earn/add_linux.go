package earn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// Socket is where iogridd answers, when it came in this way.
	Socket = "/run/iogrid/iogridd.sock"

	folder      = "/var/lib/iogrid-vpn" // of the VPN's service, for root alone
	note        = folder + "/added.json"
	lock        = folder + "/earn.lock"
	came        = "/usr/share/iogrid-vpn" // what leads this system to our repository, from the package iogrid-vpn
	units       = "/usr/lib/systemd/system/"
	wanted      = "/etc/systemd/system/multi-user.target.wants/" // what starts with the computer
	service     = "iogridd.service"
	place       = "iogrid-programs.service" // it locks the programs of customers in
	placeTools  = "/usr/local/lib/iogrid-programs/iogrid-place"
	placeSocket = "/run/iogrid-programs/place.sock"
	account     = "iogrid"
	installedBy = "/etc/iogrid/installed-by" // who may switch without an administrator: control.rs of iogridd

	needs = 500 << 20 // bytes of the disk
)

// The packages, and what they keep on the disk.
var (
	names = []string{"iogrid", "iogrid-programs"}
	keeps = []string{"/var/lib/iogrid", "/var/lib/iogrid-programs"}
)

// system is this computer. A test has one of its own.
type system struct {
	root   string
	run    func(ctx context.Context, heard func(string), line ...string) (string, error)
	daemon Daemon
	pause  time.Duration // between two looks
	patience
}

type patience struct{ others, starts time.Duration }

func this() *system {
	return &system{root: "/", run: run, daemon: Daemon{Socket}, pause: time.Second, patience: patience{5 * time.Minute, time.Minute}}
}

func (s *system) at(file string) string { return filepath.Join(s.root, file) }

func (s *system) isThere(file string) bool {
	_, err := os.Stat(s.at(file))
	return err == nil
}

// Here says why this system can have no part, or "". Everybody may ask, and nothing changes.
func Here() Problem { return this().here(os.Getuid()) }

// Parts are those that this system can have.
func Parts() []string { return []string{Programs} }

// IsReady: everything that the part needs is installed and runs, so a switch is enough.
func IsReady(part string) bool { return part == Programs && this().isReady() }

// IsRemovable: something was added here, for a person who sits at this computer.
func IsRemovable() bool {
	s := this()
	return s.isThere(units+service) && s.isThere(installedBy)
}

// IsAwaited: the service is on. When it does not answer it is just starting, as after each change.
func IsAwaited() bool { return this().isAwaited() }

func (s *system) isAwaited() bool { return s.isThere(units+service) && s.isThere(wanted+service) }

// Off switches a part off, which is enough for the person who has set it up.
func Off(ctx context.Context, part string) (Modules, error) { return this().off(ctx, part) }

// off waits for one that is just starting. It would come up with the part on.
func (s *system) off(ctx context.Context, part string) (Modules, error) {
	for end := time.Now().Add(s.starts / 3); ; {
		now, err := s.daemon.Switch(ctx, part, false)
		switch {
		case !errors.Is(err, ErrNotThere):
			return now, err
		case !s.isAwaited():
			return Modules{}, nil // nothing runs
		case time.Now().After(end):
			return Modules{}, err
		}
		if err := s.wait(ctx); err != nil {
			return Modules{}, err
		}
	}
}

func (s *system) here(person int) Problem {
	switch {
	case s.packages() == nil, !s.isThere("/run/systemd/system"), !s.isThere("/sys/fs/cgroup/cgroup.controllers"), s.isThere("/run/ostree-booted"):
		return NotHere
	case s.hasOther(person):
		return OtherIogrid
	}
	return ""
}

// hasOther: an iogridd is here that did not come with our package's service. It may have another account of ioGrid, and its
// owner knows nothing of this.
func (s *system) hasOther(person int) bool {
	if s.isThere("/etc/systemd/system/"+service) || s.isThere("/etc/init.d/iogridd") {
		return true
	}
	if u, err := user.LookupId(strconv.Itoa(person)); err == nil && s.isThere(u.HomeDir+"/.config/systemd/user/"+service) {
		return true
	}
	all, _ := filepath.Glob(s.at("/proc/[0-9]*/comm"))
	for _, file := range all {
		name, err := os.ReadFile(file)
		if err != nil || string(name) != "iogridd\n" {
			continue
		}
		group, err := os.ReadFile(filepath.Join(filepath.Dir(file), "cgroup"))
		if err == nil && !strings.Contains(string(group), "/system.slice/"+service) {
			return true
		}
	}
	return false
}

func (s *system) isInstalled() bool {
	return s.isThere(units+service) && s.isThere(units+place) && s.isThere(placeTools)
}

func (s *system) isReady() bool { return s.isInstalled() && s.isThere(placeSocket) }

// added is what this way has put here and was not here before. Nothing else is ever taken away.
type added struct {
	Packages []string `json:"packages"`
	Files    []string `json:"files"`
	Folders  []string `json:"folders"`
	Services []string `json:"services"`
	Account  bool     `json:"account"`
	// Halfway: the packages are on their way. Whoever finds it in the note knows that the power has gone since.
	Halfway bool `json:"halfway,omitempty"`
}

func (a added) isEmpty() bool {
	return len(a.Packages)+len(a.Files)+len(a.Folders)+len(a.Services) == 0 && !a.Account && !a.Halfway
}

func (s *system) readNote() (a added, err error) {
	b, err := os.ReadFile(s.at(note))
	if errors.Is(err, os.ErrNotExist) {
		return added{}, nil
	}
	if err != nil {
		return added{}, err
	}
	return a, json.Unmarshal(b, &a)
}

// put writes a file in one step, so that no half of it stays when the power goes.
func (s *system) put(file string, text []byte, mode os.FileMode) error {
	file = s.at(file)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil { //nolint:gosec // in /etc everybody may look
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".iogrid-*")
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

// alone lets one run at a time change something. The kernel opens it again however this one ends.
func (s *system) alone() (open func(), err error) {
	if err := os.MkdirAll(s.at(folder), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.at(lock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return nil, errors.Join(Busy, f.Close())
	}
	return func() { _ = f.Close() }, nil
}

// Offered is nil when the part may be switched on now. One that is off waits until our service says that it is open. One that
// is on stays on, and can be put right.
func Offered(ctx context.Context, part string) error { return this().offered(ctx, part) }

func (s *system) offered(ctx context.Context, part string) error {
	if !slices.Contains(Parts(), part) {
		return NotHere
	}
	now, err := s.settled(ctx, part)
	isOn := err == nil && now.Part(part).State != StateOff || errors.Is(err, ErrNotThere) && s.isAwaited()
	if isOn || slices.Contains(Open(ctx), part) {
		return nil
	}
	return Coming
}

// Add fetches and starts what the part needs, and switches it on for that person, who may change it from then on. What does
// not come leaves nothing here. After a fall of the power the next run puts it right.
func Add(ctx context.Context, part string, person int, tell func(Step)) (Modules, error) {
	if os.Geteuid() != 0 {
		return Modules{}, NotAllowed
	}
	return this().add(ctx, part, person, forward(tell))
}

// bar is the piece of the whole way that one step has.
type bar struct {
	tell       func(Step)
	step       string
	from, size float64
}

func (b bar) at(percent float64) { b.tell(Step{b.step, int(b.from + b.size*percent/100), ""}) }

// waits: the system installs something else, and this goes on after it.
func (b bar) waits() { b.tell(Step{Step: Waiting}) }

// forward leaves out what is no news, and never lets the bar go back.
func forward(tell func(Step)) func(Step) {
	var one sync.Mutex
	last := Step{}
	return func(s Step) {
		one.Lock()
		defer one.Unlock()
		s.Percent = max(s.Percent, last.Percent)
		if s != last {
			tell(s)
		}
		last = s
	}
}

func (s *system) add(ctx context.Context, part string, person int, tell func(Step)) (now Modules, err error) {
	if part != Programs {
		return now, NotHere
	}
	open, err := s.alone()
	if err != nil {
		return now, err
	}
	defer open()
	if why := s.here(person); why != "" {
		return now, why
	}
	tell(Step{Step: Listing})
	a, err := s.readNote()
	if err != nil {
		return now, err
	}
	if a.Halfway { // files may be empty, whatever the system says of its packages
		if err := s.take(context.WithoutCancel(ctx), a.Packages, bar{tell, Listing, 0, 0}); err != nil {
			return now, err
		}
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.forget(ctx))
		}
	}()
	_, old := s.daemon.Modules(ctx)
	if a.Halfway || !s.isInstalled() || errors.Is(old, ErrTooOld) {
		if err := s.install(ctx, tell); err != nil {
			return now, err
		}
	}
	tell(Step{Starting, 95, ""})
	if err := s.start(ctx, person); err != nil {
		return now, err
	}
	if now, err = s.daemon.Switch(ctx, part, true); err != nil {
		return now, err
	}
	return s.settled(ctx, part)
}

// Settled is how it is when a change has had its effect.
func Settled(ctx context.Context, part string) (Modules, error) { return this().settled(ctx, part) }

// settled waits: a computer that is in an account starts iogridd again for a change, and for a moment nobody answers.
func (s *system) settled(ctx context.Context, part string) (Modules, error) {
	for end := time.Now().Add(s.starts); ; {
		now, err := s.daemon.Modules(ctx)
		isStarting := now.Part(part).State == StateStarting || errors.Is(err, ErrNotThere) && s.isAwaited()
		if !isStarting || time.Now().After(end) {
			return now, err
		}
		if err := s.wait(ctx); err != nil {
			return now, err
		}
	}
}

// jot changes the note. What is going to come stands in it just before it comes, and nothing earlier: what somebody brings
// himself is his.
func (s *system) jot(change func(*added)) error {
	a, err := s.readNote()
	if err != nil {
		return err
	}
	change(&a)
	if a.isEmpty() {
		if err := os.Remove(s.at(note)); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	text, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return s.put(note, append(text, '\n'), 0o600)
}

// missing adds to a list what is not here.
func missing(all []string, isHere func(string) bool, ones ...string) []string {
	for _, one := range ones {
		if !isHere(one) && !slices.Contains(all, one) {
			all = append(all, one)
		}
	}
	return all
}

// forget takes out of the note what has not come after all. Without a package the way to our repository goes too.
func (s *system) forget(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx)
	return s.jot(func(a *added) {
		a.Packages = slices.DeleteFunc(a.Packages, func(name string) bool { return !s.packages().isLeft(ctx, s, name) })
		if len(a.Packages) == 0 {
			a.Halfway = false
			for _, one := range []string{aptEntry, dnfEntry, dnfKey} {
				if slices.Contains(a.Files, one) {
					_ = os.Remove(s.at(one)) // it stays in the note when it does not go
				}
			}
		}
		isGone := func(one string) bool { return !s.isThere(one) }
		a.Files, a.Folders = slices.DeleteFunc(a.Files, isGone), slices.DeleteFunc(a.Folders, isGone)
		a.Services = slices.DeleteFunc(a.Services, func(one string) bool { return !s.isThere(wanted + one) })
		a.Account = a.Account && s.hasAccount(ctx)
	})
}

func (s *system) hasAccount(ctx context.Context) bool {
	_, err := s.run(ctx, nil, "getent", "passwd", account)
	return err == nil
}

// install leads the system to our repository, and lets its package manager do the rest. It looks at the signatures.
func (s *system) install(ctx context.Context, tell func(Step)) error {
	var disk unix.Statfs_t
	if err := unix.Statfs(s.at("/usr"), &disk); err == nil && disk.Bavail*uint64(disk.Bsize) < needs { //nolint:gosec // never negative
		return NoRoom
	}
	p := s.packages()
	from, isOurs := p.source(s)
	if isOurs {
		if err := s.jot(func(a *added) {
			for _, f := range from.lay {
				a.Files = missing(a.Files, s.isThere, f.to)
			}
		}); err != nil {
			return err
		}
		for _, f := range from.lay {
			if s.isThere(f.to) {
				continue
			}
			if err := s.put(f.to, f.text, 0o644); err != nil {
				return err
			}
		}
	}
	if err := p.list(ctx, s, from, bar{tell, Listing, 0, 5}); err != nil {
		return err
	}
	unix.Sync() // apt does not, and would take an empty list for the newest one after a fall of the power
	if err := p.fetch(ctx, s, from, bar{tell, Fetching, 5, 65}); err != nil {
		return err
	}
	// From here on nobody breaks it off: half a package is worse than one too many.
	ctx = context.WithoutCancel(ctx)
	if err := s.jot(func(a *added) {
		a.Packages = missing(a.Packages, func(name string) bool { return p.isHalf(ctx, s, name) }, names...)
		a.Halfway = true
	}); err != nil {
		return err
	}
	unix.Sync()
	if err := p.install(ctx, s, bar{tell, Installing, 70, 25}); err != nil {
		return err
	}
	if !s.isInstalled() {
		log.Print("the packages are there, and bring no service")
		return Broken
	}
	unix.Sync() // rpm does not
	return s.jot(func(a *added) { a.Halfway = false })
}

// start makes the two services run, which the package has brought switched off.
func (s *system) start(ctx context.Context, person int) (err error) {
	hasAccount := s.hasAccount(context.WithoutCancel(ctx))
	if err := s.jot(func(a *added) {
		if person != 0 {
			a.Files = missing(a.Files, s.isThere, installedBy)
		}
		a.Folders = missing(a.Folders, s.isThere, keeps...)
		a.Services = missing(a.Services, func(one string) bool { return s.isThere(wanted + one) }, place, service)
		a.Account = a.Account || !hasAccount
	}); err != nil {
		return err
	}
	if !hasAccount {
		if _, err := s.run(ctx, nil, "useradd", "--system", "--user-group", "--no-create-home", "--home-dir", keeps[0], "--shell", "/usr/sbin/nologin", account); err != nil {
			return err
		}
	}
	if person != 0 && !s.isThere(installedBy) {
		if err := s.put(installedBy, []byte(strconv.Itoa(person)+"\n"), 0o644); err != nil {
			return err
		}
	}
	if _, err := s.run(ctx, nil, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	if _, err := s.run(ctx, nil, "systemctl", "enable", "--quiet", "--now", place, service); err != nil {
		return err
	}
	for end := time.Now().Add(s.starts); time.Now().Before(end); {
		if _, err := s.daemon.Modules(ctx); err == nil && s.isReady() {
			return nil
		}
		if err := s.wait(ctx); err != nil {
			return err
		}
	}
	why, _ := s.run(ctx, nil, "journalctl", "--no-pager", "-n", "20", "-u", place, "-u", service)
	log.Print("the services do not come up:\n", why)
	a, _ := s.readNote()
	return errors.Join(Broken, s.stop(ctx, a.Services))
}

func (s *system) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(s.pause):
		return nil
	}
}

// stop ends those services, as far as they are the ones of our package.
func (s *system) stop(ctx context.Context, started []string) error {
	var all []string
	for _, one := range []string{service, place} {
		if slices.Contains(started, one) && s.isThere(units+one) && !s.isThere("/etc/systemd/system/"+one) {
			all = append(all, one)
		}
	}
	if all == nil {
		return nil
	}
	_, err := s.run(ctx, nil, append([]string{"systemctl", "disable", "--quiet", "--now"}, all...)...)
	return err
}

// Remove switches everything off and takes away what Add has put here. What was here before stays, and everything does when
// that person has an ioGrid of his own by now.
func Remove(ctx context.Context, person int, tell func(Step)) error {
	if os.Geteuid() != 0 {
		return NotAllowed
	}
	return this().remove(ctx, person, forward(tell))
}

func (s *system) remove(ctx context.Context, person int, tell func(Step)) error {
	open, err := s.alone()
	if err != nil {
		return err
	}
	defer open()
	a, err := s.readNote()
	if err != nil {
		return err
	}
	if !s.isThere(note) {
		return nil
	}
	if s.hasOther(person) {
		return OtherIogrid
	}
	tell(Step{Removing, 10, ""})
	if now, err := s.daemon.Modules(ctx); err == nil {
		for _, p := range now.Parts {
			if p.State == StateOff {
				continue
			}
			if _, err := s.daemon.Switch(ctx, p.ID, false); err != nil {
				log.Printf("%s did not go off: %v", p.ID, err) // it ends with the service
			}
		}
	}
	if err := s.stop(ctx, a.Services); err != nil {
		return err
	}
	tell(Step{Removing, 40, ""})
	ctx = context.WithoutCancel(ctx)
	if err := s.take(ctx, a.Packages, bar{tell, Removing, 40, 40}); err != nil {
		return err
	}
	tell(Step{Removing, 80, ""})
	if a.Account && s.hasAccount(ctx) {
		if _, err := s.run(ctx, nil, "userdel", account); err != nil {
			return err
		}
	}
	for _, one := range a.Folders {
		if slices.Contains(keeps, one) {
			err = errors.Join(err, os.RemoveAll(s.at(one)))
		}
	}
	for _, one := range a.Files {
		if e := os.Remove(s.at(one)); !errors.Is(e, os.ErrNotExist) {
			err = errors.Join(err, e)
		}
	}
	if err != nil {
		return fmt.Errorf("not everything could be taken away: %w", err)
	}
	return os.Remove(s.at(note)) // last, so that a second run finds what this one has left
}

// take takes away those of our packages that the note names, and what is left of them.
func (s *system) take(ctx context.Context, noted []string, b bar) error {
	p := s.packages()
	if p == nil {
		return nil
	}
	gone := slices.DeleteFunc(slices.Clone(noted), func(name string) bool {
		return !slices.Contains(names, name) || !p.isLeft(ctx, s, name)
	})
	if len(gone) == 0 {
		return nil
	}
	return p.remove(ctx, s, gone, b)
}

// Caller is the person who has asked for the administrator: polkit and sudo say it.
func Caller() int {
	for _, name := range []string{"PKEXEC_UID", "SUDO_UID"} {
		if id, err := strconv.Atoi(os.Getenv(name)); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

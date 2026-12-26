package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
)

// An iPhone that stays (stay.go) is kept as iphone-1 of internal/keep: its keychain, the folder of the app, and those that the app shares
// with others of its maker. The iPhone under them is another one each time, and iOS gives each folder a new place.
//
// The keychain goes in while the phone is off: iOS holds it open afterwards. The folders are there when the app is installed, and what
// was in them goes in before the app is opened for the first time. So nobody waits for a second start of the phone: that is measured.

// belongings are what is kept of an iPhone. It is nil for one that is there for one visit.
type belongings struct {
	work string
	log  func(format string, args ...any)

	file   string   // the package that came. Empty: this phone was never saved
	groups []string // the names of the shared folders in it, in the order of its parts
	next   string   // where it is unpacked, until each thing has its place

	home   string // where iOS has put the app's folder
	shared []shared

	stands time.Duration // for a save while he uses it the phone may stand still so long
}

type shared struct{ name, folder string }

const keychains = "Library/Keychains"

// brings puts the keychain into a phone that is off, and lays the rest out beside it.
func (b *belongings) brings(ctx context.Context, data string) error {
	if b == nil || b.file == "" {
		return nil
	}
	if !filepath.IsAbs(data) { // a folder in it is deleted now
		return errors.New("simctl does not say where the phone has its data")
	}
	if b.next != "" { // of a phone that was erased since
		if err := os.RemoveAll(b.next); err != nil {
			return err
		}
	}
	var err error
	if b.next, err = os.MkdirTemp(b.work, "phone.next-"); err != nil {
		return err
	}
	p, err := keep.Open(b.file)
	if err != nil {
		return err
	}
	defer func() { _ = p.Close() }()
	if err := p.Unpack(ctx, b.parts(b.next)); err != nil {
		return err
	}
	at := filepath.Join(data, keychains)
	if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.RemoveAll(at)); err != nil {
		return err
	}
	return move(filepath.Join(b.next, "keychain"), at)
}

// parts is where they lie when the package is unpacked.
func (b *belongings) parts(folder string) []keep.Part {
	groups := make([]string, len(b.groups))
	for i := range groups {
		groups[i] = filepath.Join(folder, fmt.Sprintf("group-%d", i+1))
	}
	return keep.IPhone(filepath.Join(folder, "keychain"), filepath.Join(folder, "home"), groups)
}

// moveIn asks iOS for the folders of the app, which is installed, and gives it what it had in them the last time.
func (p *phone) moveIn(ctx context.Context) error {
	b := p.keeps
	if b == nil {
		return nil
	}
	said, err := simctl(ctx, time.Minute, "get_app_container", p.udid, p.bundle, "data")
	if err != nil {
		return err
	}
	b.home = strings.TrimSpace(said)
	if b.shared, err = p.sharedFolders(ctx); err != nil {
		if len(b.groups) > 0 {
			return err
		}
		b.log("iOS does not name the folders that the app shares, so they are not kept: %v", err)
	}
	for _, one := range append([]shared{{"", b.home}}, b.shared...) {
		if !strings.HasPrefix(one.folder, p.data+"/Containers/") { // all in it is deleted now
			return errors.New("iOS has put the app's folder where it does not belong")
		}
	}
	if b.file == "" {
		return nil
	}
	app, err := simctl(ctx, time.Minute, "get_app_container", p.udid, p.bundle, "app")
	if err != nil {
		return err
	}
	still, err := p.stop(ctx)
	if err != nil {
		return err
	}
	defer still.goOn()
	all, err := processes(ctx)
	if err != nil {
		return err
	}
	its := p.of(all)
	// iOS may have started a widget of the app already. That would write into folders that are gone, and iOS's own keeper of settings would
	// go on with the empty ones that it has read for it. Both begin anew when somebody asks for them.
	if n := ends(its, func(command string) bool { return strings.HasPrefix(command, strings.TrimSpace(app)+"/") }); n > 0 {
		b.log("iOS has started %d parts of the app already: they begin anew, with the data", n)
		ends(its, keepsSettings)
	}
	if err := fill(b.home, filepath.Join(b.next, "home")); err != nil {
		return err
	}
	for i, name := range b.groups {
		at := slices.IndexFunc(b.shared, func(s shared) bool { return s.name == name })
		if at < 0 {
			b.log("this version of the app has one shared folder less: what was in it is gone")
			continue
		}
		if err := fill(b.shared[at].folder, filepath.Join(b.next, fmt.Sprintf("group-%d", i+1))); err != nil {
			return err
		}
	}
	return nil
}

// sharedFolders: simctl says a name, a tab and a folder for each.
func (p *phone) sharedFolders(ctx context.Context) (all []shared, err error) {
	said, err := simctl(ctx, time.Minute, "get_app_container", p.udid, p.bundle, "groups")
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(said) {
		if name, folder, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			all = append(all, shared{name, strings.TrimSpace(folder)})
		}
	}
	return all, nil
}

// fill puts what lies in one folder into another one, in the place of all that is there, but for iOS's own note.
func fill(to, from string) error {
	there, err := os.ReadDir(to)
	if err != nil {
		return err
	}
	for _, one := range there {
		if one.Name() == keep.ContainerList {
			continue
		}
		if err := os.RemoveAll(filepath.Join(to, one.Name())); err != nil {
			return err
		}
	}
	come, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, one := range come {
		if one.Name() == keep.ContainerList {
			continue
		}
		if err := move(filepath.Join(from, one.Name()), filepath.Join(to, one.Name())); err != nil {
			return err
		}
	}
	return nil
}

// move gives a thing another place on the same disk. A folder into which nobody may write does not let that happen.
func move(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	shut := info.IsDir() && info.Mode().Perm()&0o200 == 0
	if shut {
		if err := os.Chmod(from, 0o700); err != nil {
			return err
		}
	}
	if err := os.Rename(from, to); err != nil || !shut {
		return err
	}
	return os.Chmod(to, info.Mode().Perm()|info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky))
}

// The end of a visit, and a save in it.

// toRest is for an app that leaves the glass, toListen for iOS's log to begin, and toGoOff for iOS to end. That needs 4 s. Others in tests.
var toRest, toListen, toGoOff = time.Minute, 10 * time.Second, 20 * time.Second

// What an app gives to UserDefaults is in the memory of one program of iOS first. By itself that writes it down up to 14 s later (measured), so
// before a save in use the phone rests for forSettings. When the phone ends that program is told to end, which makes it write at once: on real
// Macs within 7 s, and atTheEnd is for that. Never while an app runs: on a busy Mac the setting of 12 s before was not on the disk after it.
// Others in tests.
var forSettings, atTheEnd = 30 * time.Second, 30 * time.Second

// resting is what iOS writes into its log when it puts an app to rest.
const resting = `process == "runningboardd" AND eventMessage ENDSWITH "Suspending task."`

// leaves takes the app off the glass, as when somebody lays his phone away: many apps write only then what was done last. It returns when iOS
// has put the app to rest, for before that it may still write. On a busy Mac iOS told an app that it has left only 5 s after the other
// program was there, and one that asks iOS for more time gets up to half a minute. app is its process. One that has ended writes nothing.
func (p *phone) leaves(ctx context.Context, app int) error {
	if !alive(app) {
		return nil
	}
	var all sync.WaitGroup
	defer all.Wait()
	ctx, cancel := context.WithTimeout(ctx, toRest)
	defer cancel()
	from, listens, rests := time.Now(), make(chan struct{}), make(chan struct{})
	all.Go(func() {
		begun, over := sync.OnceFunc(func() { close(listens) }), sync.OnceFunc(func() { close(rests) })
		err := p.hears(ctx, resting, func(message string) {
			begun()
			if strings.Contains(message, fmt.Sprintf(">:%d] ", app)) {
				over()
			}
		})
		if ctx.Err() == nil {
			p.keeps.log("iOS does not say when the app is at rest: %v", err)
		}
	})
	select {
	case <-listens:
	case <-time.After(toListen):
	case <-ctx.Done():
	}
	_, err := p.open(ctx, toRest, p.udid, safari)
	for err != nil && ctx.Err() == nil && alive(app) {
		wait(ctx, time.Second)
		_, err = p.open(ctx, toRest, p.udid, safari)
	}
	for alive(app) {
		select {
		case <-rests:
			p.keeps.log("the app is at rest after %.1f s", time.Since(from).Seconds())
			return nil
		case <-ctx.Done():
			return fmt.Errorf("iOS has not put it to rest in %.0f s: %w", time.Since(from).Seconds(), cmp.Or(err, ctx.Err()))
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// off ends the phone so that its data can be taken: first the app leaves the glass, and then iOS ends in order. On a busy Mac that was off
// before it had written down what the app had set 5 s earlier. So its keeper of settings ends before, and we wait for that; and before it
// the app, which could set more. If iOS does not end, all of it stands still for good, as that of a phone whose battery has died.
func (p *phone) off(ctx context.Context, app int) error {
	if err := p.leaves(ctx, app); err != nil {
		p.keeps.log("what the app writes when it leaves the glass may not be in this save: %v", err)
	}
	p.end(ctx)
	p.writesDown(ctx, atTheEnd)
	_, err := simctl(ctx, toGoOff, "shutdown", p.udid)
	if err == nil {
		return nil
	}
	p.keeps.log("the phone does not end by itself: %v", err)
	if _, err := p.stop(ctx); !errors.Is(err, errIsOff) {
		return err
	}
	return nil
}

// take makes the package of a phone that is off, or stands still.
func (p *phone) take(ctx context.Context, file string, most int64) (keep.Head, error) {
	return p.pack(ctx, p.keepsNow(), file, most)
}

// A save while he uses the phone may have it stand still for the first of these. Mostly it is a small part of that. When it is not enough
// the save is given up, and the next one may take two times as long, up to the last of them. After that there is only the save at the end.
var shortStand, longStand = time.Second, 4 * time.Second // others in tests

var errStandsLong = errors.New("the phone would stand still for too long")

// takeInUse makes one of a phone that runs. The visitor sees the picture stand still for a moment.
func (p *phone) takeInUse(ctx context.Context, file string, most int64) (keep.Head, error) {
	stands := cmp.Or(p.keeps.stands, shortStand)
	if stands > longStand {
		return keep.Head{}, errStandsLong
	}
	head, err := p.takeRunning(ctx, file, most, stands)
	if errors.Is(err, errStandsLong) {
		p.keeps.stands = 2 * stands
	}
	return head, err
}

// takeAtOnce is for a stop signal. Nobody looks at the phone any more, and nobody says how much time there is: so it waits for nothing.
func (p *phone) takeAtOnce(ctx context.Context, file string, most int64) (keep.Head, error) {
	return p.takeRunning(ctx, file, most, time.Minute)
}

func (p *phone) takeRunning(ctx context.Context, file string, most int64, stands time.Duration) (keep.Head, error) {
	to, err := os.MkdirTemp(p.keeps.work, "phone.copy-")
	if err != nil {
		return keep.Head{}, err
	}
	defer func() {
		if err := os.RemoveAll(to); err != nil {
			p.keeps.log("the copy of the phone's data is still there: %v", err)
		}
	}()
	var stood time.Duration
	copied, _, err := keep.Copy(ctx, p.keepsNow(), to, func(do func(context.Context) error) error {
		still, err := p.stop(ctx)
		if err != nil {
			return err
		}
		defer func() { still.goOn(); stood = time.Since(still.since) }()
		ctx, cancel := context.WithDeadlineCause(ctx, still.since.Add(stands), errStandsLong)
		defer cancel()
		return do(ctx)
	})
	if err != nil {
		return keep.Head{}, err
	}
	p.keeps.log("the phone stood still for %.2f s, for a copy of its data", stood.Seconds())
	return p.pack(ctx, copied, file, most)
}

func (p *phone) keepsNow() []keep.Part {
	groups := make([]string, len(p.keeps.shared))
	for i, one := range p.keeps.shared {
		groups[i] = one.folder
	}
	return keep.IPhone(filepath.Join(p.data, keychains), p.keeps.home, groups)
}

func (p *phone) pack(ctx context.Context, parts []keep.Part, file string, most int64) (keep.Head, error) {
	head := keep.Head{Recipe: keep.RecipeIPhone, System: p.system, App: p.bundle}
	for _, one := range p.keeps.shared {
		head.Groups = append(head.Groups, one.name)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return head, err
	}
	left, err := keep.Pack(ctx, f, most, head, parts)
	if err = errors.Join(err, f.Close()); err == nil && left > 0 {
		p.keeps.log("%d things of the phone are in no package: links that lead out of its data, sockets", left)
	}
	return head, err
}

// The programs of a simulated phone are programs of this Mac, of the same user, and children of the phone's own launchd.

type process struct {
	pid, parent int
	command     string
}

func processes(ctx context.Context) (all []process, err error) {
	said, err := run(ctx, 20*time.Second, "", "ps", "-axww", "-o", "pid=", "-o", "ppid=", "-o", "command=")
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(said) {
		pid, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		parent, command, _ := strings.Cut(strings.TrimSpace(rest), " ")
		one := process{command: strings.TrimSpace(command)}
		var wrong error
		one.pid, err = strconv.Atoi(pid)
		if one.parent, wrong = strconv.Atoi(parent); err != nil || wrong != nil {
			return nil, fmt.Errorf("ps says %.80q", line)
		}
		all = append(all, one)
	}
	return all, nil
}

// of are the programs of this phone, its launchd first. There are none when it is off.
func (p *phone) of(all []process) (its []process) {
	first := slices.IndexFunc(all, func(one process) bool {
		return strings.Contains(one.command, "launchd_sim ") && strings.Contains(one.command, p.udid)
	})
	if first < 0 {
		return nil
	}
	return below(all, all[first])
}

// below is a program with its children, and theirs.
func below(all []process, first process) []process {
	its := []process{first}
	for i := 0; i < len(its); i++ {
		for _, one := range all {
			if one.parent == its[i].pid && one.pid != its[i].pid {
				its = append(its, one)
			}
		}
	}
	return its
}

// ends ends some of them for good.
func ends(all []process, which func(command string) bool) (n int) {
	for _, one := range all {
		if which(one.command) && syscall.Kill(one.pid, syscall.SIGKILL) == nil {
			n++
		}
	}
	return n
}

// keepsSettings is iOS's own keeper of settings.
func keepsSettings(command string) bool { return strings.Contains(command, "/usr/sbin/cfprefsd") }

// writesDown has it write them to the disk. It does that before it ends, and iOS starts it again as soon as an app asks for a setting.
func (p *phone) writesDown(ctx context.Context, most time.Duration) {
	from, n := time.Now(), 0
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	all, err := processes(ctx)
	if err != nil {
		p.keeps.log("the settings of the last seconds may not be in this save: %v", err)
		return
	}
	for _, one := range p.of(all) {
		if !keepsSettings(one.command) {
			continue
		}
		for err := syscall.Kill(one.pid, syscall.SIGTERM); err == nil; err = syscall.Kill(one.pid, 0) {
			if ctx.Err() != nil {
				p.keeps.log("the settings of the last seconds may not be in this save: iOS needs more than %v to write them down", most)
				return
			}
			wait(ctx, 2*time.Millisecond)
		}
		n++
	}
	p.keeps.log("%d programs of iOS have written the settings of its apps down: %.2f s", n, time.Since(from).Seconds())
}

var errIsOff = errors.New("the phone is off")

// still are the programs of a phone that stands still.
type still struct {
	pids  []int
	since time.Time // before that only its launchd did, and nobody sees that
}

// stop has all programs of the phone stand still. Its launchd is the first, so no other one begins meanwhile.
func (p *phone) stop(ctx context.Context) (s still, err error) {
	defer func() {
		if err != nil {
			s.goOn()
			s = still{}
		}
	}()
	all, err := processes(ctx)
	if err != nil {
		return s, err
	}
	its := p.of(all)
	if len(its) == 0 {
		return s, errIsOff
	}
	if err := s.stops(its[0]); err != nil {
		return s, err
	}
	if len(s.pids) == 0 {
		return s, errIsOff
	}
	if all, err = family(ctx); err != nil {
		return s, err
	}
	s.since = time.Now()
	for _, one := range below(all, its[0])[1:] {
		if err := s.stops(one); err != nil {
			return s, err
		}
	}
	// That says only that the signal is on its way. Of a program with several threads some can go on for a moment, and what they write then
	// would be in the copy by half.
	for {
		left, err := moving(s.pids)
		if err != nil {
			return s, err
		}
		if len(left) == 0 {
			return s, nil
		}
		if time.Since(s.since) > toStand {
			if p.keeps != nil {
				p.keeps.log("%d of %d programs of the phone may still run while it stands still", len(left), len(s.pids))
			}
			return s, nil
		}
		time.Sleep(time.Millisecond)
	}
}

// toStand is how long all of them may take for it. Then the copy is made as it was before anybody looked.
const toStand = 500 * time.Millisecond

func (s *still) stops(one process) error {
	err := syscall.Kill(one.pid, syscall.SIGSTOP)
	if errors.Is(err, syscall.ESRCH) {
		return nil // it has ended meanwhile
	}
	if err != nil {
		return fmt.Errorf("a program of the phone does not stand still: %w", err)
	}
	s.pids = append(s.pids, one.pid)
	return nil
}

func (s still) goOn() {
	for _, pid := range slices.Backward(s.pids) {
		_ = syscall.Kill(pid, syscall.SIGCONT)
	}
}

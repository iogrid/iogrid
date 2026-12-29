package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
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
//
// The phone of its owner (whole.go) is kept as iphone-2: the same for each of its apps and for two of iOS, and what belongs to the phone
// itself, as the order of its home screen, its settings and photos. That goes in while the phone is off, as the keychain. What is in a package and has no
// place in this opening is carried along into the next one: the data of an app that the phone does not take, and of all others while
// the phone is locked to one.

// belongings are what is kept of an iPhone. It is nil for one that is there for one visit.
type belongings struct {
	work string
	log  func(format string, args ...any)

	file string       // the package that came. Empty: this phone was never saved
	head keep.Head    // what it says
	next string       // where it is unpacked
	came keep.Folders // and what of it has no place in this phone, or not yet

	whole  *whole       // nil: locked to one app
	tablet bool         // its home screen is that of a tablet (iphone_size.go)
	in     keep.Folders // what is in the phone: where iOS has put the folders of the apps

	stands time.Duration // for a save while he uses it the phone may stand still so long
}

const keychains = "Library/Keychains"

// ofIOS are the apps of iOS that keep something for their owner in folders of their own: the browser its sign-ins, and the files on this iPhone.
var ofIOS = []string{safari, "com.apple.DocumentsApp"}

// recipe is that of the next save. What came as iphone-2 stays so, also in a phone that is locked now.
func (b *belongings) recipe() string {
	if b.whole != nil || b.head.Recipe == keep.RecipeWholeIPhone {
		return keep.RecipeWholeIPhone
	}
	return keep.RecipeIPhone
}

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
	b.head = p.Head
	if b.came, err = keep.FoldersOf(p.Head, b.next); err != nil {
		return err
	}
	if err := p.Unpack(ctx, b.came.Parts(p.Recipe)); err != nil {
		return err
	}
	if err := instead(filepath.Join(data, keychains), b.came.Keychain, b.work); err != nil {
		return err
	}
	if b.whole == nil {
		return nil
	}
	own, places := b.came.Own, b.own()
	b.came.Own = nil
	for _, one := range own {
		to := slices.IndexFunc(places, func(o keep.Named) bool { return o.Name == one.Name })
		if to < 0 {
			b.came.Own = append(b.came.Own, one)
			continue
		}
		if err := instead(filepath.Join(data, places[to].Folder), one.Folder, b.work); err != nil {
			return err
		}
	}
	return nil
}

// toBeGone is for the programs of a phone before, and toLay for a folder into which somebody writes. Others in tests.
var toBeGone, toLay = 10 * time.Second, 5 * time.Second

// alone ends what a phone that ran here before has left behind. When its launchd is killed its programs live on without it, and they know
// their folders by name: iOS's keeper of settings would write the old ones over those that come now, up to 14 s later. What has the launchd
// of another phone over it stays.
func (p *phone) alone(ctx context.Context) error {
	places := []string{p.data + "/", p.root + "/"}
	if root, err := filepath.EvalSymlinks(p.root); err == nil {
		places = append(places, root+"/")
	}
	said := false
	for end := time.Now().Add(toBeGone); ; wait(ctx, 50*time.Millisecond) {
		all, err := processes(ctx)
		if err != nil {
			return err
		}
		left, names := p.leftOver(all, places)
		if len(left) == 0 {
			return nil
		}
		if !said {
			p.keeps.log("%d programs of a phone before still run here, and are ended: %.200s", len(left), strings.Join(names, ", "))
			said = true
		}
		ends(left, func(string) bool { return true })
		if time.Now().After(end) {
			return fmt.Errorf("%d programs of a phone before do not end: %.200s", len(left), strings.Join(names, ", "))
		}
	}
}

// leftOver are the programs from these places, and the launchd of this phone, which is off.
func (p *phone) leftOver(all []process, places []string) (left []process, names []string) {
	others := map[int]bool{}
	for _, one := range all {
		if strings.Contains(one.command, "launchd_sim ") && !strings.Contains(one.command, p.udid) {
			for _, its := range below(all, one) {
				others[its.pid] = true
			}
		}
	}
	for _, one := range all {
		rest, is := "launchd_sim", strings.Contains(one.command, "launchd_sim ")
		for _, place := range places {
			if in, its := strings.CutPrefix(one.command, place); its {
				rest, is = in, true
			}
		}
		if is && !others[one.pid] {
			name, _, _ := strings.Cut(rest, " ")
			left, names = append(left, one), append(names, filepath.Base(name))
		}
	}
	slices.Sort(names)
	return left, slices.Compact(names)
}

// instead puts a folder in the place of another one, which goes into work and is gone with it. To take that one away file by file has no
// end while somebody writes there. Between the two steps he can make the place anew: then both are done once more.
func instead(of, folder, work string) error {
	if err := os.MkdirAll(filepath.Dir(of), 0o755); err != nil {
		return err
	}
	for end := time.Now().Add(toLay); ; time.Sleep(time.Millisecond) {
		before, err := os.MkdirTemp(work, "phone.before-")
		if err != nil {
			return err
		}
		was := filepath.Join(before, "was")
		if err := move(of, was); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		// Else it stays when work is deleted.
		_ = os.Chmod(was, 0o700)
		if err = move(folder, of); !errors.Is(err, fs.ErrExist) || time.Now().After(end) { // that is a folder with something in it, too
			return err
		}
	}
}

// moveIn asks iOS for the folders of these apps, which are installed, and gives them what they had in them the last time.
func (p *phone) moveIn(ctx context.Context, apps ...string) error {
	b := p.keeps
	if b == nil {
		return nil
	}
	b.in = keep.Folders{Keychain: filepath.Join(p.data, keychains)}
	var programs []string // the folders of the apps themselves
	for _, app := range apps {
		said, err := simctl(ctx, time.Minute, "get_app_container", p.udid, app, "data")
		if err != nil && slices.Contains(ofIOS, app) {
			b.log("iOS does not name the folder of its %s, so it is not kept: %v", app, err)
			continue
		}
		if err != nil {
			return err
		}
		b.in.Homes = append(b.in.Homes, keep.Named{Name: app, Folder: strings.TrimSpace(said)})
		shared, err := p.sharedFolders(ctx, app)
		if err != nil {
			if b.whole == nil && len(b.came.Groups) > 0 {
				return err
			}
			b.log("iOS does not name the folders that %s shares, so they are not kept: %v", app, err)
		}
		for _, one := range shared {
			if folderOf(b.in.Groups, one.Name) == "" { // else another app of its maker has it already
				b.in.Groups = append(b.in.Groups, one)
			}
		}
		if b.file != "" {
			if said, err = simctl(ctx, time.Minute, "get_app_container", p.udid, app, "app"); err != nil {
				return err
			}
			programs = append(programs, strings.TrimSpace(said)+"/")
		}
	}
	for _, one := range slices.Concat(b.in.Homes, b.in.Groups) {
		if !strings.HasPrefix(one.Folder, p.data+"/Containers/") { // all in it is deleted now
			return errors.New("iOS has put the app's folder where it does not belong")
		}
	}
	if b.file == "" {
		return nil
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
	// iOS may have started a widget of the app already, which would write into folders that are gone. It begins anew when somebody asks for it.
	if n := ends(its, func(command string) bool {
		return slices.ContainsFunc(programs, func(one string) bool { return strings.HasPrefix(command, one) })
	}); n > 0 {
		b.log("iOS has started %d parts of the app already: they begin anew, with the data", n)
	}
	// And so does iOS's own keeper of settings: it goes on with what it has read until now, for whoever has asked. At the end it is asked for
	// those of all apps and shared folders (asksSettings), and its answer would go over the saved ones of an app that nobody has opened.
	ends(its, keepsSettings)
	if b.head.Recipe == keep.RecipeIPhone { // there was one app, whatever it was called
		switch its := &b.came.Homes[0]; {
		case b.whole == nil:
			its.Name = apps[0]
		case its.Name == "" && len(b.whole.apps) > 0: // not apps[0]: when that one is not in the phone, or there is none, it is an app of iOS
			its.Name = b.whole.apps[0].ID
		}
	}
	return b.places()
}

// places gives each folder that came to the app that it belongs to. What has none is carried along or goes.
func (b *belongings) places() error {
	var left []keep.Named
	for _, one := range b.came.Homes {
		to := folderOf(b.in.Homes, one.Name)
		switch {
		case to != "":
			if err := fill(to, one.Folder); err != nil {
				return err
			}
		case b.whole != nil && !b.whole.has(one.Name) && !slices.Contains(ofIOS, one.Name):
			b.log("%s is not in the order any more: its data goes", one.Name)
		default:
			left = append(left, one)
		}
	}
	b.came.Homes = left
	left = nil
	for _, one := range b.came.Groups {
		to := folderOf(b.in.Groups, one.Name)
		switch {
		case to != "":
			if err := fill(to, one.Folder); err != nil {
				return err
			}
		case len(b.came.Homes) > 0: // of one of these, for all we know
			left = append(left, one)
		default:
			b.log("this version of the app has one shared folder less: what was in it is gone")
		}
	}
	b.came.Groups = left
	return nil
}

// folderOf is the folder with this name, or nothing.
func folderOf(all []keep.Named, name string) string {
	for _, one := range all {
		if one.Name == name {
			return one.Folder
		}
	}
	return ""
}

// sharedFolders: simctl says a name, a tab and a folder for each.
func (p *phone) sharedFolders(ctx context.Context, app string) (all []keep.Named, err error) {
	said, err := simctl(ctx, time.Minute, "get_app_container", p.udid, app, "groups")
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(said) {
		if name, folder, ok := strings.Cut(strings.TrimSpace(line), "\t"); ok {
			all = append(all, keep.Named{Name: name, Folder: strings.TrimSpace(folder)})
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
	return p.goesOff(ctx)
}

func (p *phone) goesOff(ctx context.Context) error {
	asked := p.asksSettings(ctx)
	defer func() { p.putsIn(ctx, asked) }() // then nothing of the phone runs that could write over it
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
	parts, head := p.keepsNow()
	return p.pack(ctx, parts, head, file, most)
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
	parts, head := p.keepsNow()
	copied, _, err := keep.Copy(ctx, parts, to, func(do func(context.Context) error) error {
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
	return p.pack(ctx, copied, head, file, most)
}

// keepsNow is what there is to save, and the head for it.
func (p *phone) keepsNow() ([]keep.Part, keep.Head) {
	b := p.keeps
	head := keep.Head{Recipe: b.recipe(), System: p.system, Grid: b.grid()}
	is := keep.Folders{Keychain: b.in.Keychain, Homes: b.in.Homes, Groups: b.in.Groups}
	if b.whole != nil {
		// He removes apps on the phone, and with them go their folders. And iOS makes some of its own only when it needs them.
		is.Homes, is.Groups = there(is.Homes), there(is.Groups)
		for _, one := range b.own() {
			is.Own = append(is.Own, keep.Named{Name: one.Name, Folder: filepath.Join(p.data, one.Folder)})
		}
		is.Own = there(is.Own)
	}
	is.Own, is.Homes, is.Groups = append(is.Own, b.came.Own...), slices.Concat(is.Homes, b.came.Homes), slices.Concat(is.Groups, b.came.Groups)
	is.Names(&head)
	return is.Parts(head.Recipe), head
}

func there(all []keep.Named) []keep.Named {
	return slices.DeleteFunc(slices.Clone(all), func(one keep.Named) bool { info, err := os.Stat(one.Folder); return err != nil || !info.IsDir() })
}

func (p *phone) pack(ctx context.Context, parts []keep.Part, head keep.Head, file string, most int64) (keep.Head, error) {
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

// lastSettings are those of one app, or of a shared folder, just before iOS's keeper of them ends.
type lastSettings struct {
	name, file string
	had        []byte // the file then
	said       string // and what iOS has, in its memory too. Empty: it gave no answer
}

// toAsk is for all of them together. One needs 0.3 to 1.5 s on a real Mac. Another one in tests.
var toAsk = 5 * time.Second

// asksSettings asks iOS for the settings of all apps, for its keeper of them does not always write when it is told to end: on real Macs it
// ended twice in about 0.1 s, and the last setting was not in the file.
func (p *phone) asksSettings(ctx context.Context) (asked []lastSettings) {
	from := time.Now()
	ctx, cancel := context.WithTimeout(ctx, toAsk)
	defer cancel()
	for _, one := range there(slices.Concat(p.keeps.in.Homes, p.keeps.in.Groups)) {
		file := filepath.Join(one.Folder, "Library/Preferences", one.Name+".plist")
		if info, err := os.Lstat(file); err != nil || info.Mode().IsRegular() { // the first ones have no file yet
			asked = append(asked, lastSettings{name: one.Name, file: file})
		}
	}
	var all sync.WaitGroup
	places := make(chan struct{}, 4)
	for i := range asked {
		all.Go(func() {
			places <- struct{}{}
			defer func() { <-places }()
			one := &asked[i]
			one.had, _ = os.ReadFile(one.file)
			one.said, _ = simctl(ctx, time.Minute, "spawn", p.udid, "defaults", "export", strings.TrimSuffix(one.file, ".plist"), "-")
		})
	}
	all.Wait()
	knew := 0
	for _, one := range asked {
		if one.said != "" {
			knew++
		}
	}
	p.keeps.log("iOS was asked for the last settings of %d folders and answered for %d: %.2f s", len(asked), knew, time.Since(from).Seconds())
	return asked
}

// putsIn puts into the files what iOS had and has not written. A file that is another one now is iOS's own and newer than its answer, and an
// answer without any setting puts nothing in the place of others.
func (p *phone) putsIn(ctx context.Context, asked []lastSettings) {
	for _, one := range asked {
		now, _ := os.ReadFile(one.file)
		if one.said == "" || !bytes.Equal(now, one.had) {
			continue
		}
		if said, err := readPlist(one.said); err == nil && len(said) == 0 {
			continue
		}
		if has, err := run(ctx, time.Minute, "", "plutil", "-convert", "xml1", "-o", "-", one.file); err == nil && sameSettings(has, one.said) {
			continue
		}
		if err := one.goesIn(ctx, filepath.Join(p.keeps.work, "settings.plist")); err != nil {
			p.keeps.log("the last settings of %s are not in this save: %v", one.name, err)
			continue
		}
		p.keeps.log("iOS had not written the last settings of %s down, they are put in", one.name)
	}
}

func sameSettings(a, b string) bool {
	one, wrong := readPlist(a)
	two, err := readPlist(b)
	return a == b || wrong == nil && err == nil && reflect.DeepEqual(one, two)
}

// goesIn makes the file beside the phone first, so there is an old one or a new one and never half of it.
func (s lastSettings) goesIn(ctx context.Context, beside string) error {
	if err := errors.Join(os.WriteFile(beside, []byte(s.said), 0o600), os.MkdirAll(filepath.Dir(s.file), 0o755)); err != nil {
		return err
	}
	if _, err := run(ctx, time.Minute, "", "plutil", "-convert", "binary1", beside); err != nil {
		return err
	}
	return os.Rename(beside, s.file)
}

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
	p.keeps.log("%d programs of iOS that keep the settings of its apps have ended: %.2f s", n, time.Since(from).Seconds())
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

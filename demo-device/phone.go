package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	commands "github.com/iogrid/iogrid/demo-device/internal/command"
	"github.com/iogrid/iogrid/demo-device/internal/rights"
)

// Apple's programs, each with a limit.
var (
	run    = commands.Run
	runAll = commands.All
	tail   = commands.Tail
)

func simctl(ctx context.Context, most time.Duration, args ...string) (string, error) {
	return run(ctx, most, "", "xcrun", append([]string{"simctl"}, args...)...)
}

// phone is the simulated iPhone with the app.
type phone struct {
	udid, name string
	runs       bool      // before we have switched it on
	isNew      bool      // it never ran
	model      model     // which one the order wants, and then which one it is
	root       string    // where the files of its iOS are
	system     string    // the version of that: 26.5
	data       string    // where its own files are
	others     []program // the programs of iOS beside the app
	app        string    // its folder
	bundle     string    // its name for iOS. In the phone of its owner: that of the home screen
	apps       []string  // there: those that are installed
	whole      bool      // it is his
	shall      []string  // then: the apps of the order
	mayTurn    bool      // it names a position on its side
	keeps      *belongings
	log        func(string, ...any)
}

// makeCache puts the libraries of iOS into one file, if that is not there yet. The image of the
// machine should have it. Without it each program of the phone reads hundreds of them from a disk
// image: a first start took 422 s. Making it takes 80 s, and then the start takes 53 s.
func makeCache(ctx context.Context) error {
	_, err := simctl(ctx, 20*time.Minute, "runtime", "dyld_shared_cache", "update", "--all")
	return err
}

type simulated struct {
	UDID  string `json:"udid"`
	Name  string `json:"name"`
	State string `json:"state"`
	Last  string `json:"lastBootedAt"` // empty: it never ran
	Data  string `json:"dataPath"`
	iOS   string // the identifier of its runtime
}

var number = regexp.MustCompile(`\d+`)

// choose takes a phone from the list of simctl: the newest iOS, there the one with this name. Without a name it is the plain iPhone with the
// highest number, else any iPhone. A Pro has no other screen for an app, and it is larger to draw.
func choose(list, name string) (simulated, error) {
	var all struct {
		Devices map[string][]simulated `json:"devices"`
	}
	if err := json.Unmarshal([]byte(list), &all); err != nil {
		return simulated{}, fmt.Errorf("the list of phones: %w", err)
	}
	version := func(runtime string) int {
		v := 0
		n := number.FindAllString(runtime[strings.LastIndex(runtime, ".")+1:], 3)
		for i := range 3 {
			v *= 1000
			if i < len(n) {
				k, _ := strconv.Atoi(n[i])
				v += k
			}
		}
		return v
	}
	var best simulated
	most := [3]int{-1}
	for runtime, phones := range all.Devices {
		if !strings.Contains(runtime, "SimRuntime.iOS-") {
			continue
		}
		for _, p := range phones {
			rest, is := strings.CutPrefix(p.Name, "iPhone ")
			if !is && name == "" || name != "" && p.Name != name {
				continue
			}
			rank := [3]int{version(runtime)}
			if n, err := strconv.Atoi(rest); err == nil {
				rank[1], rank[2] = 1, n
			}
			if slices.Compare(rank[:], most[:]) > 0 || rank == most && p.UDID < best.UDID {
				best, most = p, rank
				best.iOS = runtime
			}
		}
	}
	if best.UDID == "" {
		return best, errors.New("this Xcode has no simulated iPhone")
	}
	return best, nil
}

// find chooses the phone, and looks which programs iOS has for it.
func (p *phone) find(ctx context.Context) error {
	list, err := simctl(ctx, 5*time.Minute, "list", "devices", "available", "--json")
	if err != nil {
		return err
	}
	chosen, err := p.takes(ctx, list)
	if err != nil {
		return err
	}
	p.udid, p.name, p.runs = chosen.UDID, chosen.Name, chosen.State != "Shutdown"
	p.isNew = !p.runs && chosen.Last == ""
	p.data = chosen.Data
	p.system = strings.ReplaceAll(chosen.iOS[strings.LastIndex(chosen.iOS, ".iOS-")+len(".iOS-"):], "-", ".")
	if list, err = simctl(ctx, time.Minute, "list", "runtimes", "--json"); err != nil {
		return err
	}
	if p.root, err = rootOf(list, chosen.iOS); err != nil {
		return err
	}
	p.others, err = p.programs(ctx)
	return err
}

// zone gives this machine a time zone. Its simulated iPhones have no other one: the clock at the top and the apps follow it within seconds, also in a
// phone that runs (measured with iOS 26.5). It is one that there is.
func (p *phone) zone(ctx context.Context, name string) error {
	_, err := run(ctx, time.Minute, "", "sudo", "-n", "/bin/ln", "-sfn", filepath.Join("/var/db/timezone/zoneinfo", name), "/etc/localtime")
	return err
}

// begin switches it on. One that runs already may have a program open that was covered later, so it starts again.
func (p *phone) begin(ctx context.Context) error {
	if p.runs {
		if _, err := simctl(ctx, 2*time.Minute, "shutdown", p.udid); err != nil {
			return err
		}
	}
	p.runs = true
	if err := quieten(services(p.udid), p.whole); err != nil {
		return err
	}
	if p.keeps != nil {
		if err := p.alone(ctx); err != nil {
			return err
		}
	}
	if err := p.keeps.brings(ctx, p.data); err != nil {
		return err
	}
	if p.whole {
		if err := p.arranges(ctx); ctx.Err() != nil {
			return ctx.Err()
		} else if err != nil { // iOS puts them behind its own
			p.log("his apps are not on the first page: %v", err)
		}
	}
	_, err := simctl(ctx, 5*time.Minute, "boot", p.udid)
	return err
}

// ready waits until iOS is ready for apps.
func (p *phone) ready(ctx context.Context) error {
	if _, err := simctl(ctx, 15*time.Minute, "bootstatus", p.udid, "-b"); err != nil {
		return err
	}
	return p.place(ctx)
}

// Errors that the maker of the app can do something about. They stand in the log of the order.
var (
	errNoApp      = errors.New("the zip of the app has not exactly one .app at its top")
	errRealIPhone = errors.New("this app was built for a real iPhone. A demo needs the build for the simulator: -sdk iphonesimulator")
	errIntel      = errors.New("this app was built for Macs with Intel processors only. Build it with ARCHS=arm64")
	errBroken     = errors.New("the program of this app is missing or broken")
)

// unpack opens the zip and looks at the app in it.
func (p *phone) unpack(ctx context.Context, zip, into string) error {
	if _, err := run(ctx, 5*time.Minute, "", "ditto", "-x", "-k", zip, into); err != nil {
		return err
	}
	found, err := filepath.Glob(filepath.Join(into, "*.app"))
	if err != nil {
		return err
	}
	if len(found) != 1 {
		return errNoApp
	}
	p.app = found[0]
	info := func(key string) (string, error) {
		said, err := run(ctx, time.Minute, "", "plutil", "-extract", key, "raw", "-o", "-", filepath.Join(p.app, "Info.plist"))
		return strings.TrimSpace(said), err
	}
	if platform, err := info("CFBundleSupportedPlatforms.0"); err == nil && platform == "iPhoneOS" {
		return errRealIPhone
	}
	if p.bundle, err = info("CFBundleIdentifier"); err != nil {
		return err
	}
	program, err := info("CFBundleExecutable")
	if err != nil {
		return err
	}
	p.mayTurn = p.turnsItself(ctx)
	return p.giveRights(ctx, filepath.Join(p.app, filepath.Base(program)))
}

// turnsItself reads which positions the app says it has: false when all of them are upright. For an iPhone the list with that
// name comes first. No list, an empty one, and one with anything else in it count as all positions.
func (p *phone) turnsItself(ctx context.Context) bool {
	info, err := infoOf(ctx, p.app)
	if err != nil {
		return true
	}
	const list = "UISupportedInterfaceOrientations"
	said, there := info[list+"~iphone"]
	if !there {
		said = info[list]
	}
	names, _ := said.([]any)
	return len(names) == 0 || slices.ContainsFunc(names, func(one any) bool {
		name, _ := one.(string)
		return !strings.HasPrefix(name, "UIInterfaceOrientationPortrait")
	})
}

// theProgram reads the app's program. A stranger has made it, so it can be a link to anything, also to
// a file without an end.
func theProgram(path string) ([]byte, error) {
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<30 {
		return nil, errBroken
	}
	return os.ReadFile(path)
}

// giveRights repairs an app that was built without a signature: its keychain would refuse every call.
// No certificate and no account has to do with it. An app that has its rights stays as it is.
func (p *phone) giveRights(ctx context.Context, program string) error {
	file, err := theProgram(program)
	if err != nil {
		return err
	}
	// For more than one processor, in one of its two forms.
	if bytes.HasPrefix(file, []byte{0xca, 0xfe, 0xba, 0xbe}) || bytes.HasPrefix(file, []byte{0xca, 0xfe, 0xba, 0xbf}) {
		if _, err := run(ctx, time.Minute, "", "lipo", program, "-thin", "arm64", "-output", program); err != nil {
			return errIntel
		}
		if file, err = theProgram(program); err != nil {
			return err
		}
	}
	made, err := rights.Add(file, rights.Section{Name: rights.XML, Data: rights.For(p.bundle)})
	switch {
	case errors.Is(err, rights.ErrHasRights):
		return nil
	case errors.Is(err, rights.ErrNoRoom):
		// The app runs without them, and most apps never ask the keychain.
		log.Printf("the app was built unsigned, so its keychain will not work: %v", err)
		return nil
	case errors.Is(err, rights.ErrIntel):
		return errIntel
	case err != nil:
		return fmt.Errorf("%w: %w", errBroken, err)
	}
	if err := os.WriteFile(program, made, 0o755); err != nil {
		return err
	}
	return p.sign(ctx)
}

// sign gives the app the local signature that needs no certificate. What is inside comes first.
func (p *phone) sign(ctx context.Context) error {
	var inner []string
	err := filepath.WalkDir(p.app, func(path string, _ os.DirEntry, err error) error {
		if err == nil && path != p.app && slices.Contains([]string{".framework", ".dylib", ".appex", ".app"}, filepath.Ext(path)) {
			inner = append(inner, path)
		}
		return err
	})
	if err != nil {
		return err
	}
	slices.Reverse(inner) // the deepest first
	for _, path := range append(inner, p.app) {
		if _, err := run(ctx, 2*time.Minute, "", "codesign", "--force", "--sign", "-", "--timestamp=none", path); err != nil {
			return err
		}
	}
	return nil
}

// madeUp is where the phone is, for every app that asks: at Apple's head office, the place that Xcode itself offers. Nobody
// learns from the phone where the Mac stands.
const madeUp = "37.334606,-122.009102"

// place is asked for in each start: whether iOS keeps a place that was made up nobody has written down.
func (p *phone) place(ctx context.Context) error {
	var err error
	for range 5 {
		if _, err = simctl(ctx, time.Minute, "location", p.udid, "set", madeUp); err == nil {
			return nil
		}
		wait(ctx, time.Second)
	}
	return fmt.Errorf("the phone does not take a made-up place, so there is no demo: %w", err)
}

func (p *phone) install(ctx context.Context, most time.Duration) error {
	_, err := simctl(ctx, most, "install", p.udid, p.app)
	return err
}

// launch opens the app, a second time from its beginning.
func (p *phone) launch(ctx context.Context) (pid int, err error) {
	return p.open(ctx, 5*time.Minute, "--terminate-running-process", p.udid, p.bundle)
}

// end ends the app. When it does not run there is nothing to do.
func (p *phone) end(ctx context.Context) {
	_, _ = simctl(ctx, 30*time.Second, "terminate", p.udid, p.bundle)
}

// open brings a program to the front, as it was when it runs already. simctl answers "<bundle>: <pid>".
func (p *phone) open(ctx context.Context, most time.Duration, args ...string) (pid int, err error) {
	said, err := simctl(ctx, most, append([]string{"launch"}, args...)...)
	if err != nil {
		return 0, err
	}
	pid, err = strconv.Atoi(strings.TrimSpace(said[strings.LastIndex(said, ":")+1:]))
	if err != nil {
		return 0, fmt.Errorf("simctl launch: no process number in its answer: %w", err)
	}
	return pid, nil
}

// alive says whether a program is there. A program of the phone is one of this machine.
func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

// paste puts text into the phone's clipboard. It goes through standard input: command lines can be seen.
func (p *phone) paste(ctx context.Context, text string) error {
	_, err := run(ctx, 20*time.Second, text, "xcrun", "simctl", "pbcopy", p.udid)
	return err
}

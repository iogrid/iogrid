package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/rights"
)

// run starts one of Apple's programs with a limit: a simulator that hangs must not hold the demo.
// What it said goes into the error only, and there only the end of it.
func run(ctx context.Context, most time.Duration, stdin string, name string, args ...string) (string, error) {
	out, wrong, err := runAll(ctx, most, stdin, name, args...)
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args[:min(2, len(args))], " "), err, tail(wrong+out, 400))
	}
	return out, nil
}

// runAll is run for the one who wants to read all of it.
func runAll(ctx context.Context, most time.Duration, stdin string, name string, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = 2 * time.Second
	var out, wrong bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &wrong
	if err = cmd.Run(); err != nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	return out.String(), wrong.String(), err
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}

func simctl(ctx context.Context, most time.Duration, args ...string) (string, error) {
	return run(ctx, most, "", "xcrun", append([]string{"simctl"}, args...)...)
}

// phone is the simulated iPhone with the app.
type phone struct {
	udid, name string
	app        string // its folder
	bundle     string // its name for iOS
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
}

var number = regexp.MustCompile(`\d+`)

// choose takes a phone from the list of simctl: the newest iOS, there the plain iPhone with the
// highest number, else any iPhone. A Pro has no other screen for an app, and it is larger to draw.
func choose(list string) (simulated, error) {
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
			if !is {
				continue
			}
			rank := [3]int{version(runtime)}
			if n, err := strconv.Atoi(rest); err == nil {
				rank[1], rank[2] = 1, n
			}
			if slices.Compare(rank[:], most[:]) > 0 || rank == most && p.UDID < best.UDID {
				best, most = p, rank
			}
		}
	}
	if best.UDID == "" {
		return best, errors.New("this Xcode has no simulated iPhone")
	}
	return best, nil
}

// start chooses the phone and starts it. bootstatus ends when iOS is ready for apps.
func (p *phone) start(ctx context.Context) error {
	list, err := simctl(ctx, 5*time.Minute, "list", "devices", "available", "--json")
	if err != nil {
		return err
	}
	chosen, err := choose(list)
	if err != nil {
		return err
	}
	p.udid, p.name = chosen.UDID, chosen.Name
	if chosen.State == "Shutdown" {
		if err := quieten(services(p.udid)); err != nil {
			log.Printf("the phone keeps all of its own services: %v", err)
		}
	}
	_, err = simctl(ctx, 15*time.Minute, "bootstatus", p.udid, "-b")
	return err
}

// newKeyboard starts the keyboard service of the phone again: only then it sees that the phone has no
// keyboard at a cable any more, and shows the one of glass.
func (p *phone) newKeyboard(ctx context.Context) error {
	_, err := simctl(ctx, time.Minute, "spawn", p.udid, "launchctl", "kickstart", "-k", "system/com.apple.kbd")
	return err
}

// Errors that the maker of the app can do something about. They stand in the log of the order.
var (
	errNoApp      = errors.New("the zip of the app has not exactly one .app at its top")
	errRealIPhone = errors.New("this app was built for a real iPhone. A demo needs the build for the simulator: -sdk iphonesimulator")
	errIntel      = errors.New("this app was built for Macs with Intel processors only. Build it with ARCHS=arm64")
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
	return p.giveRights(ctx, filepath.Join(p.app, filepath.Base(program)))
}

// giveRights repairs an app that was built without a signature: its keychain would refuse every call.
// No certificate and no account has to do with it. An app that has its rights stays as it is.
func (p *phone) giveRights(ctx context.Context, program string) error {
	file, err := os.ReadFile(program)
	if err != nil {
		return err
	}
	if bytes.HasPrefix(file, []byte{0xca, 0xfe, 0xba, 0xbe}) {
		if _, err := run(ctx, time.Minute, "", "lipo", program, "-thin", "arm64", "-output", program); err != nil {
			return errIntel
		}
		if file, err = os.ReadFile(program); err != nil {
			return err
		}
	}
	made, err := rights.Add(file, rights.Section{Name: rights.XML, Data: rights.For(p.bundle)})
	if errors.Is(err, rights.ErrHasRights) {
		return nil
	}
	if err != nil {
		// The app runs without them, and most apps never ask the keychain.
		log.Printf("the app was built unsigned, so its keychain will not work: %v", err)
		return nil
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

func (p *phone) install(ctx context.Context) error {
	_, err := simctl(ctx, 5*time.Minute, "install", p.udid, p.app)
	return err
}

// launch opens the app, a second time from its beginning. simctl answers "<bundle>: <pid>".
func (p *phone) launch(ctx context.Context) (pid int, err error) {
	said, err := simctl(ctx, 5*time.Minute, "launch", "--terminate-running-process", p.udid, p.bundle)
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

// find looks for the app after it had ended: a visitor can open it from the home screen himself.
func (p *phone) find(ctx context.Context) (pid int) {
	said, err := simctl(ctx, 20*time.Second, "spawn", p.udid, "launchctl", "list")
	if err != nil {
		return 0
	}
	for lines := bufio.NewScanner(strings.NewReader(said)); lines.Scan(); {
		words := strings.Fields(lines.Text())
		if len(words) == 3 && strings.HasPrefix(words[2], "UIKitApplication:"+p.bundle+"[") {
			pid, _ = strconv.Atoi(words[0]) // "-" when it does not run
			return pid
		}
	}
	return 0
}

// paste puts text into the phone's clipboard. It goes through standard input: command lines can be seen.
func (p *phone) paste(ctx context.Context, text string) error {
	_, err := run(ctx, 20*time.Second, text, "xcrun", "simctl", "pbcopy", p.udid)
	return err
}

var idle = regexp.MustCompile(`(?m)^CPU usage:.* ([0-9]+)[.0-9]*% idle`)

// calm waits until the machine has nothing more to do. A phone that has just started is busy for one
// or two minutes, and an app is slow and shows empty pages until then. Three looks in a row with 80 %
// idle; it was 92 % when all was quiet, and 30 to 60 % before.
func calm(ctx context.Context, most time.Duration) (bool, error) {
	end := time.Now().Add(most)
	for quiet := 0; quiet < 3; {
		if time.Now().After(end) {
			return false, nil
		}
		// The first of the two looks of top is since the start of the machine.
		said, err := run(ctx, time.Minute, "", "top", "-l", "2", "-s", "2", "-n", "0")
		if err != nil {
			return false, err
		}
		looks := idle.FindAllStringSubmatch(said, -1)
		if len(looks) == 0 {
			return false, errors.New("top does not say how much is idle")
		}
		if part, _ := strconv.Atoi(looks[len(looks)-1][1]); part >= 80 {
			quiet++
		} else {
			quiet = 0
		}
	}
	return true, nil
}

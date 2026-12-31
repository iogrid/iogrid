package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/android/madeup"
	"github.com/iogrid/iogrid/demo-device/internal/paint"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// Stand-ins for Apple's programs and for the screen program, so that a whole demo runs without a Mac.
// They are this test program under another name. What they are asked goes into the file "calls".

const standInFolder = "STAND_IN_FOLDER"

var standIns = map[string]func(args []string) error{
	"xcrun": xcrun, "ditto": ditto, "plutil": plutil, "codesign": nothing, "lipo": nothing, "sudo": sudo, "screen": fakeScreen,
	"sw_vers": swVers, "xcodebuild": xcodebuild, "ps": ps, "counts": counts, "settings": settingsKeeper, "leaves": leaves, "rests": rests,
	"leftover": leftover,
}

func TestMain(m *testing.M) {
	madeup.Main()
	if folder := os.Getenv("AS_DEMO_DEVICE"); folder != "" {
		android.Data, android.Share = filepath.Join(folder, "data"), filepath.Join(folder, "share")
		besides = os.Getenv("AS_DEMO_PROGRAMS")
		android.AtRest /= 10 // see stayTrial
		main()
		os.Exit(0)
	}
	if act := standIns[filepath.Base(os.Args[0])]; act != nil {
		if err := act(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		os.Exit(0)
	}
	if folder := os.Getenv("AS_DEMO_IPHONE"); folder != "" {
		launchdFolder, besides = folder, "swift"
		toWrite, toLearn, soon, toArrive, forSettings = 0, 0, 0, 0, 2*time.Second
		main()
		os.Exit(0)
	}
	toEnd, toSettle, toOpen = 0, 50*time.Millisecond, 0
	wire.InnerToo = true // the visitor is on this machine, too
	os.Exit(m.Run())
}

func note(line string) error {
	f, err := os.OpenFile(filepath.Join(os.Getenv(standInFolder), "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if os.Getenv("DEMO_DEVICE_KEY") != "" {
		line = "THE KEY IS IN THE ENVIRONMENT " + line
	}
	_, err = f.WriteString(line + "\n")
	return err
}

func nothing(args []string) error {
	return note(filepath.Base(os.Args[0]) + " " + strings.Join(args, " "))
}

func swVers([]string) error {
	fmt.Println(cmp.Or(os.Getenv("STAND_IN_MACOS"), "26.5"))
	return nil
}

func xcodebuild([]string) error {
	fmt.Println("Xcode 26.5\nBuild version 17F42")
	return nil
}

func xcrun(args []string) error {
	if err := nothing(args); err != nil {
		return err
	}
	if slices.Contains(args, "clang") {
		return errors.Join(os.WriteFile(args[len(args)-1], []byte("our sign"), 0o700), note("compiled "+args[len(args)-3]))
	}
	if slices.Contains(args, "swiftc") {
		if said := os.Getenv("STAND_IN_COMPILER"); said != "" {
			return errors.New(said)
		}
		long, _ := time.ParseDuration(os.Getenv("STAND_IN_COMPILE"))
		time.Sleep(long)
		self, err := os.Executable()
		return errors.Join(err, os.Symlink(self, args[len(args)-1]), note("compiled "+args[len(args)-3]))
	}
	d, stays := theDevice()
	if stays {
		if err := d.asked(args); err != nil {
			return err
		}
	}
	switch args[1] {
	case "boot":
		_ = os.Remove(isOffNow())
		return learnt()
	case "shutdown":
		if os.Getenv("STAND_IN_SHUTDOWN") == "no" {
			return errors.New("it does not go off")
		}
		err := os.WriteFile(isOffNow(), nil, 0o600)
		time.Sleep(50 * time.Millisecond) // its log ends before that command does
		return err
	case "location":
		if os.Getenv("STAND_IN_PLACE") == "no" {
			return errors.New("no location today")
		}
	case "create":
		if os.Getenv("STAND_IN_CREATE") == "no" {
			return errors.New("Invalid device type: " + args[3])
		}
		fmt.Println("SMALL")
		return os.WriteFile(d.beside("made"), nil, 0o600)
	case "erase":
		return errors.Join(os.Remove(theList()), os.WriteFile(theList()+" erased", nil, 0o600))
	case "bootstatus":
		long, _ := time.ParseDuration(os.Getenv("STAND_IN_BOOT"))
		time.Sleep(long)
		return note("iOS is ready")
	case "install":
		calls, err := os.ReadFile(filepath.Join(os.Getenv(standInFolder), "calls"))
		if os.Getenv("STAND_IN_INSTALL") == "late" && !strings.Contains(string(calls), "iOS is ready") {
			return errors.Join(err, errors.New("no installer yet"))
		}
	case "list":
		if args[2] == "runtimes" {
			fmt.Printf(`{"runtimes":[{"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-18-6","runtimeRoot":"/no/such/iOS"},
				{"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-26-5","runtimeRoot":%q}]}`, runtimeRoot(os.Getenv(standInFolder)))
			return nil
		}
		// The one that is ours, by the name of its folder. Xcode has not made the small one.
		its, all := `"udid":"`+filepath.Base(filepath.Dir(d.data))+`",`, phones
		if _, err := os.Stat(d.beside("made")); err == nil {
			all = strings.Replace(all, `{"udid":"PRO",`, `{"udid":"SMALL","name":"iPhone SE (3rd generation)","state":"Shutdown"},{"udid":"PRO",`, 1)
		}
		said := strings.ReplaceAll(all, its, its+fmt.Sprintf(`"dataPath":%q,`, d.data))
		if os.Getenv("STAND_IN_PHONE") == "new" {
			if _, err := os.Stat(theList()); err != nil {
				said = strings.ReplaceAll(said, `"lastBootedAt":"2026-12-24T23:47:13Z",`, "")
			}
		}
		if at, err := os.ReadFile(d.beside("ran at")); err == nil {
			said = strings.ReplaceAll(said, "2026-12-24T23:47:13Z", string(at))
			if !strings.Contains(its, "SEVENTEEN") {
				said = strings.ReplaceAll(said, its, its+fmt.Sprintf(`"lastBootedAt":%q,`, at))
			}
		}
		fmt.Println(said)
	case "spawn":
		if filepath.Base(args[3]) == "letters" {
			return fakeLetters()
		}
		if args[3] == "log" && args[4] == "show" {
			said, err := os.ReadFile(filepath.Join(os.Getenv(standInFolder), "log of iOS at rest"))
			fmt.Printf("Filtering the log data using ...\n%s", said)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if args[3] == "defaults" && args[4] == "export" && args[6] == "-" {
			return d.saysSettings(args[5])
		}
		if args[3] == "defaults" && args[4] == "write" {
			return d.takesSetting(args[5], args[6], args[8])
		}
		if args[3] == "log" {
			return fakeLog(strings.Contains(args[len(args)-1], "Suspending"))
		}
	case "listapps":
		if said := os.Getenv("STAND_IN_LIST"); said != "" {
			fmt.Print(said)
			return nil
		}
		all := map[string]any{"com.example.shop": map[string]any{"Path": os.Getenv(standInFolder)}}
		if stays && isOwners() {
			all = map[string]any{}
			for _, id := range d.installed() {
				all[id] = map[string]any{"Path": d.programOf(id)}
			}
		}
		if os.Getenv("STAND_IN_INSTALL") == "half" {
			all["com.example.shop"] = map[string]any{}
		}
		for _, id := range strings.Fields(os.Getenv("STAND_IN_LEFT")) {
			all[id] = map[string]any{"Path": os.Getenv(standInFolder)}
		}
		list, err := os.ReadFile(theList())
		if err != nil {
			return err
		}
		for line := range strings.Lines(string(list)) {
			id, folder, _ := strings.Cut(strings.TrimSpace(line), " ")
			all[id] = map[string]any{"Path": folder}
		}
		more, _ := filepath.Glob(filepath.Join(runtimeRoot(os.Getenv(standInFolder)), "System/Library/CoreServices/*.app"))
		for _, folder := range more {
			info, err := infoIn(folder)
			if err != nil {
				return err
			}
			all[info["CFBundleIdentifier"].(string)] = map[string]any{"Path": folder}
		}
		fmt.Print(string(writePlist(all)))
	case "terminate":
		if err := os.Remove(pageOver()); err == nil {
			// iOS starts the app again by itself, and does not show it.
			return errors.Join(os.WriteFile(darkGlass(), nil, 0o600), os.WriteFile(notYet(), nil, 0o600))
		}
	case "launch":
		if board, _ := d.board(); stays && args[len(args)-1] == homeScreen {
			fmt.Printf("%s: %d\n", homeScreen, board)
			return nil
		}
		if os.Getenv("STAND_IN_SCREEN") == "rests" { // ofOwner has opened it
			_, pid := d.front()
			fmt.Printf("%s: %d\n", args[len(args)-1], cmp.Or(pid, 1))
			return nil
		}
		// The sign says that it is seen.
		if args[len(args)-1] == safari && os.Getenv("STAND_IN_SIGN") != "no" {
			info, err := infoIn(filepath.Join(runtimeRoot(os.Getenv(standInFolder)), "Applications", "MobileSafari.app"))
			if mark, ok := info[signFile].(string); err == nil && ok {
				err = os.WriteFile(mark, nil, 0o600)
			}
			if err != nil {
				return err
			}
		}
		if args[len(args)-1] != safari {
			if err := seenOrNot(); err != nil {
				return err
			}
		}
		app := exec.Command("sleep", "60")
		if err := app.Start(); err != nil {
			return err
		}
		if stays {
			its, _ := d.ofPhone()
			if err := d.lists(app.Process.Pid, its[0].pid, "/the/program/of "+args[len(args)-1]); err != nil {
				return err
			}
			if isTrial() {
				if err := saysIOS("Application process state changed for %s: <SBApplicationProcessState: 0x600000c0; pid: %d; taskState: Running; visibility: Foreground>", args[len(args)-1], app.Process.Pid); err != nil {
					return err
				}
			}
		}
		fmt.Printf("%s: %d\n", args[len(args)-1], app.Process.Pid)
	case "io": // screenshot: white, with a dark corner at the top left
		if os.Getenv("STAND_IN_PICTURE") == "fails" {
			return errors.New("no picture")
		}
		glass := image.NewRGBA(image.Rect(0, 0, 1206, 2622))
		draw.Draw(glass, glass.Rect, image.White, image.Point{}, draw.Src)
		draw.Draw(glass, image.Rect(0, 0, 300, 300), image.Black, image.Point{}, draw.Src)
		data, err := paint.JPEG(glass, 80)
		return errors.Join(err, os.WriteFile(args[len(args)-1], data, 0o600))
	case "openurl":
		if os.Getenv("STAND_IN_LINK") == "fails" {
			return errors.New("Simulator device failed to open " + args[len(args)-1])
		}
	case "pbcopy":
		if os.Getenv("STAND_IN_PASTE") == "fails" {
			return errors.New("no clipboard")
		}
		text, err := io.ReadAll(os.Stdin)
		if err != nil {
			return err
		}
		return note("clipboard " + string(text))
	}
	return nil
}

// darkGlass is there while nothing is on the glass but the clock.
func darkGlass() string { return filepath.Join(os.Getenv(standInFolder), "nothing on the glass") }

// pageOver is there while iOS has a page of another program over the app, and notYet was written when iOS began to clear up after an
// app that has ended under one: it needs a while.
func pageOver() string { return filepath.Join(os.Getenv(standInFolder), "a page over the app") }
func notYet() string   { return filepath.Join(os.Getenv(standInFolder), "iOS clears up") }

const clearsUp = 300 * time.Millisecond

// seenOrNot is for a start of the app: STAND_IN_DARK has the numbers of those after which iOS does not show it. Nor does it show one
// that ends the app under a page over it, or comes before iOS is through with that.
func seenOrNot() error {
	if err := os.Remove(pageOver()); err == nil {
		return os.WriteFile(darkGlass(), nil, 0o600)
	}
	if begun, err := os.Stat(notYet()); err == nil && time.Since(begun.ModTime()) < clearsUp {
		return os.WriteFile(darkGlass(), nil, 0o600)
	}
	calls, err := os.ReadFile(filepath.Join(os.Getenv(standInFolder), "calls"))
	if err != nil {
		return err
	}
	n := 0
	for call := range strings.Lines(string(calls)) {
		if strings.HasPrefix(call, "xcrun simctl launch ") && !strings.HasSuffix(strings.TrimSpace(call), safari) {
			n++
		}
	}
	if slices.Contains(strings.Fields(os.Getenv("STAND_IN_DARK")), strconv.Itoa(n)) {
		return os.WriteFile(darkGlass(), nil, 0o600)
	}
	if err := os.Remove(darkGlass()); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// theList is what this iOS knows of its programs.
func theList() string { return filepath.Join(os.Getenv(standInFolder), "programs of iOS") }

// learnt makes that list as the real one does: in the first start of a phone, and without a program that is covered then.
func learnt() error {
	kind := os.Getenv("STAND_IN_PHONE")
	_, err := os.Stat(theList())
	again := err == nil
	if again && kind != "forgets later" {
		return nil
	}
	if _, err := os.Stat(theList() + " erased"); err != nil && kind == "cut" || kind == "forgets" || kind == "forgets later" && (err != nil || again) {
		return os.WriteFile(theList(), []byte("com.apple.family "+runtimeRoot(os.Getenv(standInFolder))+"/Applications/Family.app\n"), 0o600)
	}
	folders, err := filepath.Glob(filepath.Join(runtimeRoot(os.Getenv(standInFolder)), "Applications", "*.app"))
	var list strings.Builder
	for _, folder := range folders {
		info, err := infoIn(folder)
		if errors.Is(err, fs.ErrNotExist) || kind != "" && info[signFile] != nil {
			continue
		}
		if err != nil {
			return err
		}
		fmt.Fprintln(&list, info["CFBundleIdentifier"], folder)
	}
	return errors.Join(err, os.WriteFile(theList(), []byte(list.String()), 0o600))
}

// ditto unpacks an app. STAND_IN_APP says what is wrong with it, STAND_IN_INFO what else its Info.plist holds.
func ditto(args []string) error {
	app := filepath.Join(args[len(args)-1], "Shop.app")
	if err := os.MkdirAll(filepath.Join(app, "Frameworks", "Inner.framework", "Frameworks", "Deep.framework"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(app, "Info.plist"), []byte("<plist><dict>"+os.Getenv("STAND_IN_INFO")+"</dict></plist>"), 0o600); err != nil {
		return err
	}
	if zip, err := os.ReadFile(args[2]); err == nil {
		if err := os.WriteFile(filepath.Join(app, "id"), zip, 0o600); err != nil {
			return err
		}
	}
	program := filepath.Join(app, "Shop")
	switch os.Getenv("STAND_IN_APP") {
	case "no program":
		return nil
	case "no end":
		return os.Symlink("/dev/zero", program)
	case "text":
		return os.WriteFile(program, []byte("no program"), 0o600)
	case "link":
		return os.Symlink(filepath.Join("..", "..", "outside"), program)
	case "two":
		return os.Mkdir(filepath.Join(filepath.Dir(app), "Other.app"), 0o700)
	case "broken":
		file := tiny(0x0100000c)
		file[155] = 0x40 // its section begins behind the file
		return os.WriteFile(program, file, 0o600)
	case "Intel":
		return os.WriteFile(program, tiny(0x01000007), 0o600)
	}
	return os.WriteFile(program, tiny(0x0100000c), 0o600)
}

// tiny is a program without rights that has room for them.
func tiny(processor uint32) []byte {
	le := binary.LittleEndian
	file := make([]byte, 4096)
	for i, word := range []uint32{0xfeedfacf, processor, 0, 2, 1, 152, 0, 0, 0x19, 152} {
		le.PutUint32(file[4*i:], word)
	}
	copy(file[40:], "__TEXT")
	le.PutUint64(file[56:], 1<<32)
	le.PutUint64(file[64:], 4096)
	le.PutUint64(file[80:], 4096)
	le.PutUint32(file[96:], 1)
	copy(file[104:], "__text")
	copy(file[120:], "__TEXT")
	le.PutUint64(file[136:], 1<<32+1024)
	le.PutUint64(file[144:], 16)
	le.PutUint32(file[152:], 1024)
	return file
}

func plutil(args []string) error {
	if filepath.Base(args[len(args)-1]) == "IconState.plist" {
		return iconsBy(args)
	}
	if args[0] == "-convert" {
		if args[len(args)-1] == "-" {
			_, err := io.Copy(os.Stdout, os.Stdin)
			return err
		}
		raw, err := os.ReadFile(args[len(args)-1])
		fmt.Print(string(raw))
		return err
	}
	answers := map[string]string{"CFBundleSupportedPlatforms.0": os.Getenv("STAND_IN_PLATFORM"), "CFBundleIdentifier": idOf(filepath.Dir(args[len(args)-1])), "CFBundleExecutable": "Shop"}
	if os.Getenv("STAND_IN_APP") == "outside" {
		answers["CFBundleExecutable"] = "../../outside"
	}
	fmt.Println(answers[args[1]])
	return nil
}

func infoIn(folder string) (map[string]any, error) {
	raw, err := os.ReadFile(filepath.Join(folder, "Info.plist"))
	if err != nil {
		return nil, err
	}
	return readPlist(string(raw))
}

// runtimeRoot is where the stand-in for iOS lies.
func runtimeRoot(folder string) string {
	return filepath.Join(folder, "iOS 26.5.simruntime", "RuntimeRoot")
}

// spoiler breaks something in an iOS before the demo sees it.
var spoiler func(root string)

// systemApps lays out the programs of an iOS. Nobody can write into their folders.
func systemApps(t *testing.T, folder string) {
	root := runtimeRoot(folder)
	t.Cleanup(func() { // else nobody could remove them
		_ = filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})
	apps, other := filepath.Join(root, "Applications"), filepath.Join(root, "System/Cryptexes/App/Applications")
	must(t, errors.Join(os.MkdirAll(apps, 0o755), os.MkdirAll(other, 0o755)))
	for name, id := range map[string]string{"Preferences": preferences, "MobileSMS": "com.apple.MobileSMS", "PosterBoard": "com.apple.PosterBoard",
		"Family": "com.apple.family", "MobileSafari": safari} {
		at := filepath.Join(apps, name+".app")
		if name == "MobileSafari" { // the real one is a link too
			at = filepath.Join(other, name+".app")
			must(t, os.Symlink("../System/Cryptexes/App/Applications/"+name+".app", filepath.Join(apps, name+".app")))
		}
		must(t, os.MkdirAll(filepath.Join(at, "PlugIns", name+"Widget.appex"), 0o755))
		info := map[string]any{"CFBundleIdentifier": id, "CFBundleExecutable": name, "CFBundleVersion": "8621.2",
			"CFBundleURLTypes": []any{map[string]any{"CFBundleURLSchemes": []any{"http", "https"}}}}
		if name == "Family" {
			info["SBAppTags"] = []any{"hidden"}
		}
		must(t, errors.Join(os.WriteFile(filepath.Join(at, name), []byte("Apple's "+name), 0o755),
			os.WriteFile(filepath.Join(at, "Info.plist"), writePlist(info), 0o644), os.Chmod(at, 0o555)))
	}
	// Only a name, as 86 of iOS 26.5 are, and two that iOS has elsewhere: nobody can open them.
	must(t, errors.Join(os.MkdirAll(filepath.Join(apps, "Camera.app", "en.lproj"), 0o755),
		os.WriteFile(filepath.Join(apps, "Camera.app", "Assets.car"), []byte("BOMStore"), 0o644), os.WriteFile(filepath.Join(apps, "Camera.app", "empty"), nil, 0o644),
		os.Symlink("en.lproj", filepath.Join(apps, "Camera.app", "Base.lproj")), os.Symlink("nowhere", filepath.Join(apps, "Camera.app", "gone"))))
	elsewhere(t, root, "SpringBoard", map[string]any{"CFBundleIdentifier": "com.apple.springboard"})
	elsewhere(t, root, "AccessibilityUIServer", map[string]any{"CFBundleIdentifier": "com.apple.AccessibilityUIServer", "SBAppTags": []any{"hidden"}})
	if spoiler != nil {
		spoiler(root)
	}
}

func elsewhere(t *testing.T, root, name string, info map[string]any) {
	at := filepath.Join(root, "System/Library/CoreServices", name+".app")
	must(t, errors.Join(os.MkdirAll(at, 0o755), os.WriteFile(filepath.Join(at, "Info.plist"), writePlist(info), 0o644)))
}

// sudo lays an empty folder over another one, or gives it away.
func sudo(args []string) error {
	if err := nothing(args); err != nil {
		return err
	}
	if os.Getenv("STAND_IN_SUDO") == "no" {
		return errors.New("sudo: a password is required")
	}
	folder := args[len(args)-1]
	switch args[1] {
	case "/sbin/mount_tmpfs":
		aside := folder + " covered"
		return errors.Join(os.Rename(folder, aside), os.Mkdir(folder, 0o555))
	case "/sbin/umount":
		return errors.Join(os.RemoveAll(folder), os.Rename(folder+" covered", folder))
	case "/usr/sbin/chown":
		return os.Chmod(folder, 0o755)
	case "/bin/ln": // the time zone
		return newZone(strings.TrimPrefix(args[3], "/var/db/timezone/zoneinfo/"))
	}
	return fmt.Errorf("sudo %v", args)
}

// fakeLog is the log of iOS: what a test has written into this file, or where the stand-in says that an app is at rest. That one needs a moment
// before it listens, and has nothing of what was said before.
func fakeLog(rest bool) error {
	if rest && os.Getenv("STAND_IN_LOG") == "no" {
		return errors.New("no log today")
	}
	file, from := filepath.Join(os.Getenv(standInFolder), "log of iOS"), 0
	if rest {
		file += " at rest"
		time.Sleep(200 * time.Millisecond)
		said, _ := os.ReadFile(file)
		from = len(said)
	}
	fmt.Println("Filtering the log data using ...")
	for ; ; time.Sleep(10 * time.Millisecond) {
		said, _ := os.ReadFile(file)
		_, _ = os.Stdout.Write(said[from:])
		from = len(said)
		if bytes.HasSuffix(said, []byte("the end\n")) {
			return nil
		}
		if _, err := os.Stat(isOffNow()); err == nil && rest {
			return errors.New("iOS is off")
		}
	}
}

func isOffNow() string { return filepath.Join(os.Getenv(standInFolder), "iOS is off") }

// fakeLetters is the program inside the phone.
func fakeLetters() error {
	if os.Getenv("STAND_IN_LETTERS") == "no" {
		fmt.Println("no: no event for Unicode")
		return errors.New("it has ended")
	}
	time.Sleep(300 * time.Millisecond) // a visitor can be quicker
	fmt.Println("ready", os.Getpid())
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		if os.Getenv("STAND_IN_LETTERS") == "slow" {
			time.Sleep(time.Duration(time.Now().UnixNano()%7) * time.Millisecond)
		}
		said := lines.Text()
		if digits, ok := strings.CutPrefix(said, "text "); ok {
			text, err := hex.DecodeString(digits)
			if err != nil {
				return err
			}
			if d, stays := theDevice(); stays {
				if err := d.types(string(text)); err != nil {
					return err
				}
			}
			said = "letters: " + string(text)
		}
		if err := note(said); err != nil {
			return err
		}
		if first := filepath.Join(os.Getenv(standInFolder), "the late one"); os.Getenv("STAND_IN_LETTERS") == "late" {
			if _, err := os.Stat(first); err != nil { // the one after it is in time
				if err := os.WriteFile(first, nil, 0o600); err != nil {
					return err
				}
				time.Sleep(3 * time.Second)
				if err := note("late, and still there"); err != nil {
					return err
				}
			}
		}
		if os.Getenv("STAND_IN_LETTERS") == "one" {
			return errors.New("it ends beside its first text")
		}
		if os.Getenv("STAND_IN_LETTERS") == "wrong" {
			fmt.Println("no: not this one")
			continue
		}
		fmt.Println("done")
	}
	return nil
}

// fakeScreen sends pictures of a few bytes, and as the real one a key frame only when it is asked.
func fakeScreen(args []string) error {
	if err := nothing(args); err != nil {
		return err
	}
	if os.Getenv("STAND_IN_SCREEN") == "silent" {
		time.Sleep(time.Minute)
	}
	var mu sync.Mutex
	kind, key, shown := byte(1), true, false
	width, height := whatIsShown(args[0], args[1])
	form, last := true, time.Now()
	// The glass of a real one stands still but for its keeper, and then there is no picture.
	rests := func() bool {
		if os.Getenv("STAND_IN_SCREEN") != "rests" || form || key || time.Since(last) < 100*time.Millisecond {
			return false
		}
		d, _ := theDevice()
		id, _ := d.front()
		return id != "io.iogrid.keeper"
	}
	send := func(kind, flags byte, data []byte) {
		head := binary.BigEndian.AppendUint32(nil, uint32(len(data)+2))
		_, _ = os.Stdout.Write(append(append(head, kind, flags), data...))
	}
	dark := false
	look := func() {
		if _, err := os.Stat(darkGlass()); dark != (err == nil) {
			dark = !dark
			send(3, 0, fmt.Appendf(nil, `{"dark":%t}`, dark))
		}
	}
	look()
	go func() {
		for range time.Tick(5 * time.Millisecond) {
			mu.Lock()
			look()
			if shown && !rests() {
				if form {
					codec := map[byte]string{1: "avc1.42e028", 2: "jpeg"}[kind]
					raw, _ := json.Marshal(map[string]any{"width": width, "height": height, "codec": codec})
					send(3, 0, raw)
				}
				flags := byte(0)
				if key || kind == 2 {
					flags = 1
				}
				form, key = false, false
				send(kind, flags, []byte{0, 0, 0, 1, 0x65, 1, 2, 3})
			}
			mu.Unlock()
		}
	}()
	send(3, 0, []byte(`{"ready":true}`))
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		if err := note("screen: " + lines.Text()); err != nil {
			return err
		}
		if d, stays := theDevice(); stays && isOwners() {
			if err := d.ordered(lines.Text()); err != nil {
				return err
			}
		} else if stays && os.Getenv("STAND_IN_KEEPER") != "" && strings.HasPrefix(lines.Text(), "touch up") {
			if err := d.touches(); err != nil {
				return err
			}
		}
		mu.Lock()
		last = time.Now()
		switch words := strings.Fields(lines.Text()); words[0] {
		case "show":
			if os.Getenv("STAND_IN_SCREEN") == "ends" {
				return errors.New("this screen always ends")
			}
			shown = true
		case "keyframe":
			key = true
		case "codec":
			kind = map[string]byte{"h264": 1, "jpeg": 2}[words[1]]
			form, key = true, true
		case "turn":
			if os.Getenv("STAND_IN_SCREEN") == "upright" { // iOS refuses, and screen.swift goes on as before
				break
			}
			width, height = max(width, height), min(width, height)
			if words[1] == "portrait" {
				width, height = height, width
			}
			form, key = true, true
		}
		mu.Unlock()
	}
	return nil
}

// glasses are the points of the screens, as Xcode has them, and whatIsShown is what screen.swift makes of one (Maker.size).
var glasses = map[string][2]int{"SMALL": {750, 1334}, "SEVENTEEN": {1206, 2622}, "PROMAX": {1320, 2868}, "IPAD": {1640, 2360}}

func whatIsShown(udid, longest string) (width, height int) {
	most, _ := strconv.Atoi(longest)
	glass := glasses[udid]
	part := min(1, float64(most)/float64(glass[1]))
	return int(float64(glass[0])*part) &^ 15, int(float64(glass[1])*part) &^ 15
}

const phones = `{"devices":{
 "com.apple.CoreSimulator.SimRuntime.watchOS-26-5":[{"udid":"W","name":"Apple Watch","state":"Shutdown"}],
 "com.apple.CoreSimulator.SimRuntime.iOS-18-6":[{"udid":"OLD","name":"iPhone 19","state":"Shutdown"}],
 "com.apple.CoreSimulator.SimRuntime.iOS-26-5":[
  {"udid":"IPAD","name":"iPad (A16)","state":"Shutdown"},{"udid":"PROMAX","name":"iPhone 17 Pro Max","state":"Shutdown"},
  {"udid":"PRO","name":"iPhone 17 Pro","state":"Shutdown"},{"udid":"E","name":"iPhone 17e","state":"Shutdown"},
  {"udid":"SEVENTEEN","name":"iPhone 17","lastBootedAt":"2026-12-24T23:47:13Z","state":"Shutdown"},{"udid":"SIXTEEN","name":"iPhone 16","state":"Shutdown"}]}}`

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// stands reads what lies in the place of one of the phone's own programs now.
func stands(t *testing.T, folder, name string) (program string, info map[string]any) {
	t.Helper()
	at := filepath.Join(runtimeRoot(folder), "Applications", name+".app")
	raw, err := os.ReadFile(filepath.Join(at, name))
	must(t, err)
	list, err := os.ReadFile(filepath.Join(at, "Info.plist"))
	must(t, err)
	info, err = readPlist(string(list))
	must(t, err)
	return string(raw), info
}

// Before the phone starts, each program that a person could open is our sign. Home leads to the sign, and from there the
// app comes back as it was.
func TestOnlyTheApp(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	for _, name := range []string{"MobileSafari", "Preferences", "MobileSMS"} {
		program, info := stands(t, w.folder, name)
		if program != "our sign" || info[signFile] != w.demo.sign || info["CFBundleExecutable"] != name || info["CFBundleVersion"] != "8621.2" ||
			!reflect.DeepEqual(info["CFBundleURLTypes"], []any{map[string]any{"CFBundleURLSchemes": []any{"http", "https"}}}) {
			t.Errorf("in the place of %s stands %q, %v", name, program, info)
		}
	}
	for _, name := range []string{"PosterBoard", "Family"} {
		if program, _ := stands(t, w.folder, name); program != "Apple's "+name {
			t.Errorf("iOS needs %s, and there stands %q", name, program)
		}
	}
	calls := w.calls()
	boot := slices.Index(calls, "xcrun simctl boot SEVENTEEN")
	last := boot
	for i, call := range calls {
		if strings.HasPrefix(call, "sudo") {
			last = max(last, i)
		}
	}
	if boot < 0 || last > boot {
		t.Errorf("the phone starts before the others are closed: %v", calls)
	}
	if raw, err := os.ReadFile(filepath.Join(w.demo.reports, "closed.txt")); err != nil || !strings.Contains(string(raw), "covered  MobileSafariWidget.appex") ||
		!strings.Contains(string(raw), "stays  hidden, and no link opens it, links: http https  FamilyWidget.appex") || !strings.Contains(string(raw), "stays  only a name") {
		t.Errorf("the list of what is closed: %s, %v", raw, err)
	}

	from := time.Now()
	w.send(`{"t":"button","name":"home"}`)
	w.has("screen: show", "xcrun simctl launch SEVENTEEN "+safari, "xcrun simctl launch SEVENTEEN com.example.shop")
	if long := time.Since(from); long < toRead {
		t.Errorf("nobody can read that in %v", long)
	}
	w.send(`{"t":"key","key":"tab"}`)
	w.has("xcrun simctl launch SEVENTEEN com.example.shop", "key 43")
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// kill returns when the program has ended.
func kill(t *testing.T, pid int) {
	t.Helper()
	must(t, syscall.Kill(pid, syscall.SIGKILL))
	for alive(pid) {
		time.Sleep(time.Millisecond)
	}
}

// When the app has ended the home screen is there. Nothing that the visitor does gets to it, only a finger is lifted.
func TestNoHomeScreen(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.until("a picture", isKeyFrame)
	w.send(`{"t":"touch","phase":"down","x":0.125,"y":0.5,"id":0}`)
	w.has("screen: touch down 0 0.12500")
	w.demo.mu.Lock()
	pid := w.demo.pid
	w.demo.mu.Unlock()
	kill(t, pid)
	// Quicker than anybody can say that it has ended.
	w.send(`{"t":"touch","phase":"up","x":0.125,"y":0.5,"id":0}`, `{"t":"touch","phase":"down","x":0.375,"y":0.5,"id":0}`,
		`{"t":"touch","phase":"up","x":0.375,"y":0.5,"id":0}`,
		`{"t":"touch","phase":"down","x":0.375,"y":0.5,"id":2}`, `{"t":"touch","phase":"down","x":0.375,"y":0.5,"id":-1}`,
		`{"t":"text","text":"example.org"}`, `{"t":"key","key":"enter"}`, `{"t":"button","name":"home"}`)
	w.until("the app has stopped", isState(appStopped))
	w.send(`{"t":"restart"}`)
	w.until("the app runs again", isState(running))
	w.send(`{"t":"key","key":"tab"}`)
	w.has("screen: touch up 0 0.12500", "xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop", "key 43")
	proofs := 0
	for _, call := range w.calls() {
		if strings.HasSuffix(call, safari) {
			if proofs++; proofs == 1 {
				continue // the proof, before he has the phone
			}
		}
		if strings.Contains(call, "0.37500") || strings.Contains(call, "example.org") || strings.Contains(call, "key 40") || strings.Contains(call, safari) {
			t.Errorf("this went to the home screen: %s", call)
		}
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// When one of them cannot be covered there is no demo, and the phone does not even start.
func TestOpenPhoneIsNoDemo(t *testing.T) {
	for name, spoil := range map[string]func(root string){
		"no rights": func(string) { t.Setenv("STAND_IN_SUDO", "no") },
		"no Safari": func(root string) {
			must(t, os.Remove(filepath.Join(root, "Applications", "MobileSafari.app")))
			must(t, os.Rename(filepath.Join(root, "System/Cryptexes/App/Applications"), filepath.Join(root, "elsewhere")))
		},
		"no programs": func(root string) {
			must(t, os.Rename(filepath.Join(root, "Applications"), filepath.Join(root, "elsewhere")))
		},
		"no iOS": func(root string) { must(t, os.Rename(root, root+" elsewhere")) },
		"outside": func(root string) {
			elsewhere := t.TempDir() // a whole program, but not one of the phone
			must(t, os.WriteFile(filepath.Join(elsewhere, "Info.plist"), writePlist(map[string]any{"CFBundleIdentifier": "com.example.news", "CFBundleExecutable": "News"}), 0o600))
			must(t, os.Symlink(elsewhere, filepath.Join(root, "Applications", "News.app")))
		},
		"a program without a list of keys": func(root string) {
			at := filepath.Join(root, "Applications", "News.app")
			must(t, errors.Join(os.Mkdir(at, 0o755), os.WriteFile(filepath.Join(at, "Reader"), []byte("\xcf\xfa\xed\xfe and more"), 0o600)))
		},
		"a link to a program": func(root string) {
			at := filepath.Join(root, "Applications", "News.app")
			must(t, errors.Join(os.Mkdir(at, 0o755), os.WriteFile(filepath.Join(root, "reader"), []byte("\xcf\xfa\xed\xfe and more"), 0o600),
				os.Symlink("../../reader", filepath.Join(at, "Reader"))))
		},
		"a file with the name of a program": func(root string) {
			at := filepath.Join(root, "Applications", "News.app")
			must(t, errors.Join(os.Mkdir(at, 0o755), os.WriteFile(filepath.Join(at, "news"), []byte("#!/bin/sh"), 0o600)))
		},
		"no list of keys": func(root string) {
			at := filepath.Join(root, "Applications", "News.app")
			must(t, errors.Join(os.Mkdir(at, 0o755), os.WriteFile(filepath.Join(at, "Info.plist"), []byte("broken"), 0o600)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("STAND_IN_SUDO", "")
			spoiler = spoil
			defer func() { spoiler = nil }()
			w := newWorld(t)
			if err := w.wait(); !errors.Is(err, errOpen) {
				t.Errorf("%v", err)
			}
			if slices.ContainsFunc(w.calls(), func(call string) bool { return strings.Contains(call, "simctl boot") }) {
				t.Error("the phone was started")
			}
		})
	}
}

// The covers are there, and the phone does not do what it should: nobody gets it, and the app does not even start.
func TestPhoneHasToShowIt(t *testing.T) {
	quickly(t)
	before := signTime
	signTime = 500 * time.Millisecond
	defer func() { signTime = before }()
	browser := func(root string) {
		elsewhere(t, root, "Browser", map[string]any{"CFBundleIdentifier": "com.example.browser"})
	}
	for name, c := range map[string]struct {
		set, to string
		spoil   func(root string)
		says    string
	}{
		"the sign does not come": {"STAND_IN_SIGN", "no", nil, "the sign does not come for Safari"},
		"a program elsewhere":    {"", "", browser, "com.example.browser in System/Library/CoreServices/Browser.app"},
		"a strange list":         {"STAND_IN_LIST", "{ apps = 1; }", nil, "{ apps = 1; }"},
		"a list without places":  {"STAND_IN_LIST", string(writePlist(map[string]any{safari: map[string]any{}, preferences: map[string]any{}})), nil, "no Path for " + preferences},
		"an empty list":          {"STAND_IN_LIST", string(writePlist(map[string]any{})), nil, "it names no Safari or no Settings"},
	} {
		t.Run(name, func(t *testing.T) {
			if c.set != "" {
				t.Setenv(c.set, c.to)
			}
			spoiler = c.spoil
			defer func() { spoiler = nil }()
			w := newWorld(t)
			if err := w.wait(); !errors.Is(err, errOpen) || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%v", err)
			}
			if slices.ContainsFunc(w.calls(), func(call string) bool { return strings.HasSuffix(call, "com.example.shop") }) {
				t.Error("the app was started")
			}
		})
	}
}

// What a demo before this one has left goes away, and the list of the phone is a result.
func TestAppFromBefore(t *testing.T) {
	t.Setenv("STAND_IN_LEFT", "com.example.before")
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	w.has("xcrun simctl uninstall SEVENTEEN com.example.before")
	if slices.Contains(w.calls(), "xcrun simctl uninstall SEVENTEEN com.example.shop") {
		t.Error("the app itself is gone")
	}
	if raw, err := os.ReadFile(filepath.Join(w.demo.reports, "listapps.txt")); err != nil || !strings.Contains(string(raw), "com.example.before") {
		t.Errorf("%s, %v", raw, err)
	}
}

// A cover that is gone later ends the demo.
func TestCoverFallsOff(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	folder := filepath.Join(runtimeRoot(w.folder), "System/Cryptexes/App/Applications/MobileSafari.app")
	must(t, errors.Join(os.Rename(folder, folder+" fell off"), os.Rename(folder+" covered", folder)))
	if err := w.wait(); !errors.Is(err, errOpen) {
		t.Errorf("%v", err)
	}
}

// A second demo on the same machine finds the covers of the first one. It makes them its own.
func TestCoveredBefore(t *testing.T) {
	folder := standInsFor(t)
	p := &phone{root: runtimeRoot(folder)}
	for _, mark := range []string{"first", "second"} {
		all, err := p.programs(t.Context())
		must(t, err)
		must(t, cover(t.Context(), all, []byte("sign of the "+mark), mark))
		for _, name := range []string{"MobileSafari", "Preferences"} {
			if program, info := stands(t, folder, name); program != "sign of the "+mark || info[signFile] != mark {
				t.Errorf("%s: %q, %v", name, program, info)
			}
		}
	}
	raw, err := os.ReadFile(filepath.Join(folder, "calls"))
	if n := strings.Count(string(raw), "mount_tmpfs"); err != nil || n != 3 {
		t.Errorf("%d covers for three programs: %v", n, err)
	}
	if err := cover(t.Context(), nil, nil, ""); !errors.Is(err, errOpen) {
		t.Errorf("without a sign: %v", err)
	}
}

func TestPlist(t *testing.T) {
	const raw = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>Name</key><string>Tom &amp; Ann</string>
	<key>None</key><array/>
	<key>SBAppTags</key><array><string>hidden</string><dict><key>deep</key><true/></dict><integer>7</integer></array>
	<key>When</key><date>2026-01-01T00:00:00Z</date><key>Bytes</key><data>AAEC</data><key>No</key><false/>
</dict></plist>`
	want := map[string]any{"Name": "Tom & Ann", "None": []any{}, "SBAppTags": []any{"hidden", map[string]any{"deep": true}, "7"},
		"When": "2026-01-01T00:00:00Z", "Bytes": "AAEC", "No": false}
	got, err := readPlist(raw)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%#v, %v", got, err)
	}
	if again, err := readPlist(string(writePlist(got))); err != nil || !reflect.DeepEqual(again, want) {
		t.Errorf("written and read again: %#v, %v", again, err)
	}
	if !hidden(got) || hidden(map[string]any{"SBAppTags": []any{"other"}}) {
		t.Error("the tag that hides")
	}
	for _, broken := range []string{"", "<plist><array/></plist>", "<plist><dict><key>a</key>", "no list at all"} {
		if got, err := readPlist(broken); err == nil {
			t.Errorf("%q is read as %v", broken, got)
		}
	}
}

// The list of the phone is made while the app goes in: its own line in it may be half.
func TestAppHalfInTheList(t *testing.T) {
	t.Setenv("STAND_IN_INSTALL", "half")
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// A program that lies only in the second place is covered too.
func TestSecondPlace(t *testing.T) {
	spoiler = func(root string) {
		at := filepath.Join(root, "System/Cryptexes/App/Applications/Reader.app")
		must(t, errors.Join(os.Mkdir(at, 0o755),
			os.WriteFile(filepath.Join(at, "Info.plist"), writePlist(map[string]any{"CFBundleIdentifier": "com.example.reader", "CFBundleExecutable": "Reader"}), 0o600)))
	}
	defer func() { spoiler = nil }()
	folder := standInsFor(t)
	all, err := (&phone{root: runtimeRoot(folder)}).programs(t.Context())
	must(t, err)
	if !slices.ContainsFunc(all, func(o program) bool { return o.id == "com.example.reader" && !o.stays }) {
		t.Errorf("nobody covers it: %v", all)
	}
}

// macOS remembers the signature of a program that has run. So a second demo gives it a new file, and not other bytes.
func TestNewFileForTheSign(t *testing.T) {
	o := &program{folder: t.TempDir(), id: "com.example.reader", info: map[string]any{"CFBundleExecutable": "Reader", signFile: "mark"}}
	must(t, o.cover(t.Context(), []byte("one"), "mark"))
	first, err := os.Open(filepath.Join(o.folder, "Reader"))
	must(t, err)
	defer func() { _ = first.Close() }()
	must(t, o.cover(t.Context(), []byte("two"), "mark"))
	if raw, err := io.ReadAll(first); err != nil || string(raw) != "one" {
		t.Errorf("the same file with other bytes: %q, %v", raw, err)
	}
}

// A phone that runs already may show something that was covered later.
func TestPhoneThatRunsStartsAgain(t *testing.T) {
	folder := standInsFor(t)
	p := &phone{udid: "SEVENTEEN", runs: true}
	must(t, p.begin(t.Context()))
	raw, err := os.ReadFile(filepath.Join(folder, "calls"))
	must(t, err)
	if off, on := strings.Index(string(raw), "simctl shutdown SEVENTEEN"), strings.Index(string(raw), "simctl boot SEVENTEEN"); off < 0 || on < off {
		t.Errorf("%s", raw)
	}
}

// The app that comes back may be another process than before. From then on that one counts.
func TestAppThatCameBackCounts(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.until("a picture", isKeyFrame)
	pid := func() int {
		w.demo.mu.Lock()
		defer w.demo.mu.Unlock()
		return w.demo.pid
	}
	before := pid()
	w.send(`{"t":"button","name":"home"}`)
	w.has("xcrun simctl launch SEVENTEEN com.example.shop")
	for end := time.Now().Add(10 * time.Second); pid() == before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still the old number")
		}
	}
	must(t, syscall.Kill(pid(), syscall.SIGKILL))
	w.until("the app has stopped", isState(appStopped))
}

// iOS leaves a program out of its list for good when it is covered in the first start of a phone. So a new phone starts once
// without covers, also when a demo with another phone has left some.
func TestPhoneThatNeverRan(t *testing.T) {
	before := toWrite
	toWrite = 50 * time.Millisecond
	t.Cleanup(func() { toWrite = before })
	t.Setenv("STAND_IN_PHONE", "new")
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	if program, _ := stands(t, w.folder, "MobileSafari"); program != "our sign" {
		t.Errorf("the visitor has the phone, and there stands %q", program)
	}
	w.has("xcrun simctl boot SEVENTEEN", "iOS is ready", "xcrun simctl listapps SEVENTEEN", "xcrun simctl shutdown SEVENTEEN", "sudo -n /sbin/mount_tmpfs",
		"xcrun simctl boot SEVENTEEN", "xcrun simctl install SEVENTEEN", "xcrun simctl launch SEVENTEEN "+safari)
	calls := strings.Join(w.calls(), "\n")
	if first, _, _ := strings.Cut(calls, "simctl shutdown"); strings.Contains(first, "install") || strings.Contains(first, "screen:") || strings.Contains(first, "mount") {
		t.Errorf("in the first start there is more than iOS: %s", first)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
	if n := strings.Count(strings.Join(w.calls(), "\n"), "simctl boot SEVENTEEN"); n != 2 {
		t.Errorf("%d starts", n)
	}
}

func TestCoversOfAnotherPhone(t *testing.T) {
	before := toWrite
	toWrite = 0
	t.Cleanup(func() { toWrite = before })
	t.Setenv("STAND_IN_PHONE", "new")
	folder := standInsFor(t)
	p := &phone{}
	must(t, p.find(t.Context()))
	must(t, cover(t.Context(), p.others, []byte("old sign"), "mark"))
	must(t, p.find(t.Context()))
	if !p.isNew {
		t.Error("this phone never ran")
	}
	must(t, p.learn(t.Context(), t.Logf))
	if p.runs { // simctl calls it an error to shut down a phone that is off
		t.Error("it is off, and nobody knows")
	}
	if program, _ := stands(t, folder, "MobileSafari"); program != "Apple's MobileSafari" {
		t.Errorf("in its first start there stood %q", program)
	}
	must(t, cover(t.Context(), p.others, []byte("new sign"), "mark")) // they have to be laid anew
	if program, _ := stands(t, folder, "MobileSafari"); program != "new sign" {
		t.Errorf("after its first start there stands %q", program)
	}
	must(t, p.find(t.Context()))
	if p.isNew || p.runs {
		t.Errorf("it ran once and is off: %+v", p)
	}
}

// A phone that knows no Safari would show the visitor nothing at all, so there is no demo.
func TestPhoneWithoutItsPrograms(t *testing.T) {
	t.Setenv("STAND_IN_PHONE", "new")
	folder := standInsFor(t)
	p := &phone{root: runtimeRoot(folder), udid: "SEVENTEEN"}
	var err error
	p.others, err = p.programs(t.Context())
	must(t, err)
	must(t, cover(t.Context(), p.others, []byte("sign"), "mark"))
	must(t, p.begin(t.Context()))
	said, err := p.names(t.Context(), 0)
	if !errors.Is(err, errForgot) {
		t.Errorf("%v", err)
	}
	if err := p.proof(t.Context(), said, "mark"); !errors.Is(err, errOpen) || !strings.Contains(err.Error(), "it names no Safari or no Settings") {
		t.Errorf("%v", err)
	}
}

// The programs of iOS 26.5 as a Mac had them (testdata/ios-26.5.txt): the phone can be closed, and iOS's own list, with the
// covers and without them, names nothing that we have not seen. The list of a phone whose first start was with covers is none.
func TestRealProgramsOfIOS(t *testing.T) {
	raw, err := os.ReadFile("testdata/ios-26.5.txt")
	must(t, err)
	standInsFor(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	lists := map[string]map[string]any{}
	for line := range strings.Lines(string(raw)) {
		words := strings.Split(strings.TrimRight(line, "\n"), " | ")
		if strings.HasPrefix(line, "#") || len(words) < 3 {
			continue
		}
		kind, place, _ := strings.Cut(words[0], " ")
		at, id, tags := filepath.Join(root, place), words[1], []any{}
		for _, tag := range strings.Fields(words[2]) {
			tags = append(tags, tag)
		}
		must(t, os.MkdirAll(at, 0o755))
		if _, err := os.Stat(filepath.Join(at, "Info.plist")); err != nil && id != "-" {
			info := map[string]any{"CFBundleIdentifier": id, "CFBundleExecutable": "x", "SBAppTags": tags}
			if len(words) > 3 {
				links := []any{}
				for _, link := range strings.Fields(words[3]) {
					links = append(links, link)
				}
				info["CFBundleURLTypes"] = []any{map[string]any{"CFBundleURLSchemes": links}}
			}
			must(t, os.WriteFile(filepath.Join(at, "Info.plist"), writePlist(info), 0o600))
		}
		if kind != "folder" {
			if lists[kind] == nil {
				lists[kind] = map[string]any{"com.example.shop": map[string]any{"Path": t.TempDir()}}
			}
			lists[kind][id] = map[string]any{"Path": at, "SBAppTags": tags}
		}
	}
	p := &phone{root: root, bundle: "com.example.shop"}
	p.others, err = p.programs(t.Context())
	must(t, err)
	covered, names := 0, 0
	var special []string
	for _, o := range p.others {
		if o.info == nil {
			names++
		} else if !o.stays {
			covered++
			if hidden(o.info) || o.id == "com.apple.mobileslideshow" {
				special = append(special, o.id)
			}
		}
	}
	slices.Sort(special)
	// A link opened the first four in front of the visitor, on a Mac.
	if len(p.others) != 245 || covered != 35 || names != 86 ||
		!slices.Equal(special, []string{"com.apple.CarPlaySettings", "com.apple.PeopleMessageService", "com.apple.PeopleViewService", "com.apple.TVRemoteUIService", "com.apple.mobileslideshow"}) {
		t.Errorf("%d folders, %d to cover, with %v, %d only a name", len(p.others), covered, special, names)
	}
	if len(lists) != 3 {
		t.Errorf("lists: %d", len(lists))
	}
	for name, list := range lists {
		left, err := p.compare(t.Context(), string(writePlist(list)))
		if name == "fresh" {
			if err == nil || !strings.Contains(err.Error(), "it names no Safari or no Settings") {
				t.Errorf("%s: %v", name, err)
			}
		} else if err != nil || len(left) > 0 || len(list) != 26 {
			t.Errorf("%s, %d programs: %v, left: %v", name, len(list), err, left)
		}
	}
}

// The phone of the first start is open. When it does not go off, nobody gets it.
func TestOpenPhoneThatStaysOn(t *testing.T) {
	quickly(t)
	t.Setenv("STAND_IN_PHONE", "new")
	t.Setenv("STAND_IN_SHUTDOWN", "no")
	w := newWorld(t)
	if err := w.wait(); err == nil || !strings.Contains(err.Error(), "it does not go off") {
		t.Errorf("%v", err)
	}
	if calls := strings.Join(w.calls(), "\n"); strings.Contains(calls, "mount_tmpfs") || strings.Contains(calls, "simctl install") || strings.Contains(calls, "screen:") {
		t.Errorf("it went on: %s", calls)
	}
}

func quickly(t *testing.T) {
	write, learn, start := toWrite, toLearn, soon
	toWrite, toLearn, soon = 0, 0, 0
	t.Cleanup(func() { toWrite, toLearn, soon = write, learn, start })
}

// No app, and nobody who sees the phone, learns where the Mac is: before the app comes the phone has another place.
func TestMadeUpPlace(t *testing.T) {
	quickly(t)
	const set = "xcrun simctl location SEVENTEEN set 37.334606,-122.009102"
	t.Run("in each start", func(t *testing.T) {
		t.Setenv("STAND_IN_PHONE", "new")
		w := newWorld(t)
		w.connected()
		w.until("running", isState(running))
		w.has("iOS is ready", set, "xcrun simctl shutdown SEVENTEEN", "iOS is ready", set, "xcrun simctl launch")
		if err := w.end(); err != nil {
			t.Error(err)
		}
	})
	t.Run("it is not taken", func(t *testing.T) {
		t.Setenv("STAND_IN_PLACE", "no")
		w := newWorld(t)
		if err := w.wait(); err == nil || !strings.Contains(err.Error(), "the phone does not take a made-up place") {
			t.Errorf("%v", err)
		}
		if slices.ContainsFunc(w.calls(), func(call string) bool { return strings.HasSuffix(call, "com.example.shop") }) {
			t.Error("the app was started")
		}
	})
}

// A phone whose first start was cut short ran before, and never names its programs. It is put right, once.
func TestPhoneThatWasCut(t *testing.T) {
	quickly(t)
	t.Setenv("STAND_IN_PHONE", "cut")
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.has("sudo -n /sbin/mount_tmpfs", "xcrun simctl boot SEVENTEEN", "xcrun simctl listapps SEVENTEEN", "xcrun simctl shutdown SEVENTEEN", "xcrun simctl erase SEVENTEEN",
		"sudo -n /sbin/umount", "xcrun simctl boot SEVENTEEN", "xcrun simctl listapps SEVENTEEN", "xcrun simctl shutdown SEVENTEEN", "sudo -n /sbin/mount_tmpfs",
		"xcrun simctl boot SEVENTEEN", "xcrun simctl install SEVENTEEN", "xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop")
	if program, _ := stands(t, w.folder, "MobileSafari"); program != "our sign" {
		t.Errorf("the visitor has the phone, and there stands %q", program)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

func TestPhoneThatForgetsAlways(t *testing.T) {
	for _, when := range []string{"forgets", "forgets later"} {
		t.Run(when, func(t *testing.T) { forgetsAlways(t, when) })
	}
}

func forgetsAlways(t *testing.T, when string) {
	quickly(t)
	t.Setenv("STAND_IN_PHONE", when)
	w := newWorld(t)
	w.connected()
	if err := w.wait(); !errors.Is(err, errOpen) || !errors.Is(err, errForgot) {
		t.Errorf("%v", err)
	}
	calls := strings.Join(w.calls(), "\n")
	if list, err := os.ReadFile(filepath.Join(w.demo.reports, "listapps.txt")); err != nil || !strings.Contains(string(list), "com.apple.family") {
		t.Errorf("what iOS said is lost: %q, %v", list, err)
	}
	if n := strings.Count(calls, "simctl erase"); n != 1 || strings.Contains(calls, "simctl launch") {
		t.Errorf("erased %d times: %s", n, calls)
	}
	if strings.Contains(w.log.String(), "iPhone 17 has started") {
		t.Error("it went on with a phone that names no Safari")
	}
}

package main

import (
	"errors"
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
	if raw, err := os.ReadFile(filepath.Join(w.demo.reports, "closed.txt")); err != nil || !strings.Contains(string(raw), "covered  MobileSafariWidget.appex") {
		t.Errorf("the list of what is closed: %s, %v", raw, err)
	}

	w.send(`{"t":"button","name":"home"}`)
	w.has("screen: show", "xcrun simctl launch SEVENTEEN "+safari)
	from := time.Now()
	must(t, os.WriteFile(w.demo.sign, nil, 0o600)) // the real one does it when it is seen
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
	must(t, syscall.Kill(pid, syscall.SIGKILL))
	for alive(pid) {
		time.Sleep(time.Millisecond)
	}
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
	for _, call := range w.calls() {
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
		"no list of keys": func(root string) { must(t, os.Mkdir(filepath.Join(root, "Applications", "News.app"), 0o755)) },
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

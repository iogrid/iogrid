//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/demo-device/internal/android"
	"github.com/iogrid/iogrid/demo-device/internal/android/madeup"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

// green is a world with a phone with Android.
type green struct {
	*world
	phone *madeup.Phone
}

const shop = "com.example.shop"

var theApp = madeup.APK{Package: shop, Start: ".Main", Signed: true}

// newGreen starts a demo with the made-up phone and returns when the relay has its connection. The page wants JPEG or H.264.
func newGreen(t *testing.T, app madeup.APK) *green {
	phone := madeup.New(t)
	return greenWith(t, phone, app)
}

func greenWith(t *testing.T, phone *madeup.Phone, app madeup.APK) *green {
	g := &green{&world{t: t, relay: newRelay(t), ended: make(chan error, 1), log: &safe{}}, phone}
	log.SetFlags(0)
	log.SetOutput(g.log)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("log:\n%s", g.log)
		}
	})
	g.demo = newDemo(settings{url: "ws" + strings.TrimPrefix(g.relay.URL, "http"), key: key, app: phone.File(app), sources: phone.Programs(),
		work: t.TempDir(), reports: t.TempDir(), first: 2 * time.Second, whole: ofOwner, size: ofSize})
	ofOwner, ofSize = nil, ""
	must(t, g.demo.forAndroid())
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	go func() { g.ended <- g.demo.run(ctx) }()
	return g
}

// seen decodes a JPEG and says which colour is at a place, as parts of the picture.
func seen(t *testing.T, g got, x, y float64) string {
	t.Helper()
	picture, err := jpeg.Decode(bytes.NewReader(g.picture[16:]))
	must(t, err)
	return colour(picture, x, y)
}

func colour(picture image.Image, x, y float64) string {
	size := picture.Bounds().Size()
	r, g, b, _ := picture.At(int(x*float64(size.X)), int(y*float64(size.Y))).RGBA()
	switch r, g, b := r>>8, g>>8, b>>8; {
	case r > 230 && g > 230 && b > 230:
		return "white"
	case r < 30 && g > 140 && g < 180 && b < 100:
		return "green"
	case r < 40 && g < 45 && b < 60:
		return "dark"
	}
	return "another colour"
}

func isJPEG(g got) bool { return g.picture != nil && g.picture[0] == wire.JPEG }

// withVideo is for a test that needs H.264.
func withVideo(t *testing.T) {
	if os.Getenv("OPENH264") == "" {
		t.Skip("NOT RUN: OPENH264 names no library (check.sh does)")
	}
}

// inJPEG makes the visitor's page ask for JPEG before there is a phone, as one does that has no decoder.
func (g *green) inJPEG() {
	g.t.Helper()
	g.connected()
	g.send(`{"t":"codec","want":"jpeg"}`)
}

// The usual page: H.264 through the relay, then directly.
func TestAndroidVideo(t *testing.T) {
	withVideo(t)
	w := newGreen(t, theApp)
	h := visitedAt(w.world, "h264")
	first := h.picture()
	if !first.Key {
		t.Error("the first picture of the direct way is no key frame")
	}
	must(t, h.him.Hand(`{"t":"touch","phase":"down","x":0.5,"y":0.5,"id":0,"n":1}`))
	w.phone.Has("eye: touch down 0 0.50000 0.50000")
	must(t, h.him.Hand(`{"t":"button","name":"back","n":2}`))
	w.phone.Has("eye: key 4", "adb shell am start -W")
	h.him.Sees()
	h.send(`{"t":"rotate","to":"landscape","n":3}`)
	n := h.sees("the wide form", 0, isHello(1280, "avc1.42c01f"))
	h.him.GivesUp()
	n = h.sees("a picture of the relay", n, isPicture)
	if last := h.since(n - 1)[0]; !isKeyFrame(last) || last.picture[0] != wire.H264 {
		t.Error("the relay's pictures begin without a key frame")
	}
	if err := w.end(); err != nil {
		t.Errorf("the end: %v", err)
	}
}

func TestAndroidDemo(t *testing.T) {
	w := newGreen(t, theApp)
	w.inJPEG()
	first := w.next()
	if m := first.message; m["t"] != "hello" || m["platform"] != "android" || m["device"] != "Android 14" || m["scale"] != 2.0 ||
		m["width"] != 720.0 || m["height"] != 1280.0 {
		t.Errorf("the first message: %v", m)
	}
	begin := w.until("a picture", isJPEG)
	var states []string
	for _, g := range begin {
		if s, ok := g.message["state"].(string); ok && !slices.Contains(states, s) {
			states = append(states, s)
		}
	}
	if !slices.Equal(states, []string{booting, installing, launching, running}) && !slices.Equal(states, []string{booting, installing, launching}) {
		t.Errorf("states: %v", states)
	}
	picture := begin[len(begin)-1]
	if at := seen(t, picture, 0.5, 0.5); at != "green" {
		t.Errorf("the app is not on the first picture: %s", at)
	}
	w.phone.Has("docker image inspect", "sudo -n modprobe binder_linux", "docker run", "sudo -n iptables-restore", "sudo -n nsenter --target 4242 --net iptables-restore",
		"docker exec iogrid-phone /system/bin/getprop", "docker exec --user 19999:19999", "adb install -r -t", "docker exec iogrid-phone /system/bin/sh -c export PATH=/system/bin; cmd package set-home-activity",
		"adb shell cmd package query-activities", "adb install -r -t", "adb shell am force-stop com.example.shop && am start")

	w.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`)
	w.until("the finger on the picture", func(g got) bool { return isJPEG(g) && seen(t, g, 0.51, 0.26) == "white" })
	w.send(`{"t":"touch","phase":"up","x":0.5,"y":0.25,"id":0}`, `{"t":"text","text":"Hi\nGrüße\tمرحبا"}`, `{"t":"key","key":"delete"}`,
		`{"t":"touch","phase":"down","x":0.75,"y":0.5,"id":1}`, `{"t":"touch","phase":"move","x":0.8,"y":0.5,"id":1}`, `{"t":"touch","phase":"down","x":0.8,"y":0.5,"id":2}`,
		`{"t":"run","command":"id"}`, `{"t":"button","name":"home"}`, `{"t":"key","key":"escape"}`)
	w.phone.Has("eye: touch down 0 0.50000 0.25000", "eye: touch up 0", "eye: text Hi", "eye: key 66", "eye: text Grüße", "eye: key 61", "eye: text مرحبا", "eye: key 67",
		"eye: touch down 1 0.75000 0.50000", "eye: touch move 1 0.80000 0.50000", "eye: key 111")

	w.send(`{"t":"rotate","to":"landscape"}`)
	w.until("the wide form", isHello(1280, "jpeg"))
	w.send(`{"t":"rotate","to":"portrait"}`)
	w.until("the upright form", isHello(720, "jpeg"))

	// Back leads out of the app, and the app comes back by itself.
	w.send(`{"t":"button","name":"back"}`)
	w.phone.Has("eye: key 4", "adb shell am start -W")
	w.until("the app again", func(g got) bool { return isJPEG(g) && seen(t, g, 0.5, 0.9) == "green" })
	w.send(`{"t":"restart"}`)
	w.until("the app starts again", isState(launching))
	w.until("the app runs again", isState(running))
	w.phone.Crash()
	w.until("the app has stopped", isState(appStopped))
	w.send(`{"t":"restart"}`)
	w.until("the app runs once more", isState(running))

	if err := w.end(); err != nil {
		t.Errorf("the end: %v", err)
	}
	w.phone.Has("docker run", "docker rm --force iogrid-phone")
	for _, secret := range []string{key, "Grüße", "Hi", "0.25"} {
		if strings.Contains(w.log.String(), secret) {
			t.Errorf("the log has %q", secret)
		}
	}
	for _, call := range w.phone.Calls() {
		if strings.Contains(call, "THE KEY") || strings.Contains(call, key) {
			t.Errorf("another program got the key: %s", call)
		}
		if strings.HasPrefix(call, "eye: ") {
			continue
		}
		if strings.Contains(call, "Grüße") || strings.Contains(call, "Hi") {
			t.Errorf("the text stands on a command line: %s", call)
		}
	}
	if n := strings.Count(strings.Join(w.phone.Calls(), "\n"), "key 3\n"); n > 0 || slices.ContainsFunc(w.phone.Calls(), func(c string) bool { return strings.Contains(c, " 2 0.8") }) {
		t.Error("something went into the phone that a visitor does not have")
	}
}

// As on an iPhone, and also when the app does not start: he hears that once, and the next press is a new restart.
func TestAndroidManyPressesAreOneRestart(t *testing.T) {
	w := newGreen(t, theApp)
	w.inJPEG()
	w.until("the visitor has the phone", isState(running))
	n := len(w.phone.Calls())
	w.phone.Say("slow start", "500ms") // all presses come before the first restart is over
	w.send(again, `{"t":"text","text":"abc"}`, again, `{"t":"key","key":"tab"}`, again, again, `{"t":"text","text":"d"}`, again)
	if said := states(w.until("it runs", isState(running))); !slices.Equal(said, []string{launching, running}) {
		t.Errorf("five presses: %q", said)
	}
	w.phone.Has("eye: text abc", "eye: key 61", "eye: text d")

	w.phone.Say("start", "fails")
	w.send(again, again, again)
	if said := states(w.until("it does not start", isState(appStopped))); !slices.Equal(said, []string{launching, appStopped}) {
		t.Errorf("three presses, and the app does not start: %q", said)
	}
	w.phone.Say("start", "")
	w.send(again)
	if said := states(w.until("it runs once more", isState(running))); !slices.Equal(said, []string{launching, running}) {
		t.Errorf("the press after that: %q", said)
	}
	w.send(`{"t":"key","key":"escape"}`)
	w.phone.Has("eye: key 111")

	const anew = "adb shell am force-stop com.example.shop"
	var did []string
	for _, call := range w.phone.Calls()[n:] {
		if strings.HasPrefix(call, anew) {
			did = append(did, anew)
		} else if strings.HasPrefix(call, "eye: text ") || strings.HasPrefix(call, "eye: key ") {
			did = append(did, call)
		}
	}
	if !slices.Equal(did, []string{anew, "eye: text abc", "eye: key 61", "eye: text d", anew, anew, "eye: key 111"}) {
		t.Errorf("what was done: %q", did)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// Nothing of the app gets into the phone before the relay has taken the key.
func TestAndroidWaitsForHello(t *testing.T) {
	phone := madeup.New(t)
	w := &green{&world{t: t, relay: newRelay(t), ended: make(chan error, 1), log: &safe{}}, phone}
	w.relay.say(503)
	log.SetOutput(w.log)
	w.demo = newDemo(settings{url: "ws" + strings.TrimPrefix(w.relay.URL, "http"), key: key, app: phone.File(theApp), sources: phone.Programs(),
		work: t.TempDir(), reports: t.TempDir(), first: 20 * time.Second})
	must(t, w.demo.forAndroid())
	go func() { w.ended <- w.demo.run(t.Context()) }()
	phone.Has("adb shell dumpsys statusbar")
	time.Sleep(300 * time.Millisecond)
	if n := strings.Count(phone.Asks("calls"), "adb install"); n != 1 {
		t.Errorf("%d installs, and only ours may be one", n)
	}
	w.relay.say(0)
	w.connected()
	phone.Has("adb install", "adb install")
	must(t, w.end())
}

// Without a phone that is closed there is no demo, and the app does not come into it.
func TestAndroidOpen(t *testing.T) {
	for _, one := range []struct{ name, say, value, want string }{
		{"no rule in the phone", "no rules", "rules in the phone", "cannot be closed"},
		{"root for everybody", "root", "yes", "an app reaches root"},
		{"a first process that closes nothing", "kernel", "open", "an app reaches the way from machine to machine"},
		{"a proof that proves nothing", "proof", "broken", "the proof itself did not work"},
		{"programs that stay on", "rest", "stays", "the rest of the phone cannot be closed"},
		{"no image", "image", "no", "no phone with Android"},
		{"no binder", "binder", "no", "no binder"},
		{"it dies", "dies", "init: no /dev/binder", "init: no /dev/binder"},
	} {
		t.Run(one.name, func(t *testing.T) {
			phone := madeup.New(t)
			phone.Say(one.say, one.value)
			w := greenWith(t, phone, theApp)
			w.connected()
			err := w.wait()
			if err == nil || !strings.Contains(err.Error(), one.want) {
				t.Errorf("it ends with: %v", err)
			}
			if slices.ContainsFunc(phone.Calls(), func(c string) bool { return strings.Contains(c, "am start") }) {
				t.Error("the app was opened")
			}
			if phone.Asks("container") != "" {
				t.Error("the phone runs on")
			}
		})
	}
}

// An interface of Android that does not begin anew when the home app is off holds up no demo.
func TestAndroidFaceStays(t *testing.T) {
	phone := madeup.New(t)
	phone.Say("face", "stays")
	w := greenWith(t, phone, theApp)
	w.inJPEG()
	w.until("a picture", isJPEG)
	if !strings.Contains(w.log.String(), "has not begun anew") {
		t.Error("the log does not say that it waited for nothing")
	}
	must(t, w.end())
}

// The maker reads in the log of his order what is wrong with his app.
func TestAndroidApps(t *testing.T) {
	unsigned := theApp
	unsigned.Signed = false
	unsigned.Start = ".Main leaks.Launcher" // a second icon
	w := newGreen(t, unsigned)
	w.inJPEG()
	w.until("the app that nobody had signed", isState(running))
	w.phone.Has("keytool -genkeypair", "apksigner sign", "adb install", "adb shell am force-stop com.example.shop && am start -W -a android.intent.action.MAIN "+
		"-c android.intent.category.LAUNCHER -n 'com.example.shop/.Main'")
	must(t, w.end())

	for name, one := range map[string]struct {
		app  madeup.APK
		want string
	}{
		"wrong processor": {madeup.APK{Package: shop, Refused: "INSTALL_FAILED_NO_MATCHING_ABIS"}, "arm64-v8a"},
		"newer Android":   {madeup.APK{Package: shop, Refused: "INSTALL_FAILED_OLDER_SDK"}, "newer Android than 14"},
		"no icon":         {madeup.APK{Package: shop, Signed: true}, "no screen that an icon opens"},
		"Android's key":   {madeup.APK{Package: shop, Start: ".Main", Signed: true, Keys: "signatures:[a11ad401], past signatures:[]"}, "a key of Android itself"},
		"once Android's":  {madeup.APK{Package: shop, Start: ".Main", Signed: true, Keys: "signatures:[5e1ec7ed], past signatures:[a11ad401 flags: 17, 5e1ec7ed flags: 17]"}, "a key of Android itself"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newGreen(t, one.app)
			w.connected()
			if err := w.wait(); err == nil || !strings.Contains(err.Error(), one.want) {
				t.Errorf("it ends with: %v", err)
			}
			if slices.ContainsFunc(w.phone.Calls(), func(c string) bool { return strings.Contains(c, "am start") }) {
				t.Error("it was opened")
			}
		})
	}
}

// An app that does not stay on the glass is one that has stopped, and not a fight without an end.
func TestAndroidLeaves(t *testing.T) {
	w := newGreen(t, theApp)
	w.inJPEG()
	w.until("the app runs", isState(running))
	stay := make(chan struct{})
	go func() {
		defer close(stay)
		for w.demo.isIn(running) {
			_ = os.WriteFile(w.phone.Folder+"/front", []byte(android.HomeInFront), 0o600)
			time.Sleep(20 * time.Millisecond)
		}
	}()
	w.until("the end of it", isState(appStopped))
	<-stay
	must(t, w.end())
}

// An app can open a program of the phone, again and again, and then that one stays on the glass. Nothing that the visitor does goes into
// it. Only the finger that was in the app is lifted, and `restart` leads back.
func TestAndroidNothingBesideTheApp(t *testing.T) {
	w := newGreen(t, theApp)
	w.inJPEG()
	w.until("the app runs", isState(running))
	w.send(`{"t":"touch","phase":"down","x":0.5,"y":0.5,"id":0}`)
	w.phone.Has("eye: touch down 0 0.50000 0.50000")
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				_ = os.WriteFile(w.phone.Folder+"/front", []byte("com.android.htmlviewer/com.android.htmlviewer.HTMLViewerActivity"), 0o600)
			}
		}
	}()
	w.until("the app does not stay", isState(appStopped))
	w.send(`{"t":"touch","phase":"up","x":0.5,"y":0.5,"id":0}`, `{"t":"touch","phase":"down","x":0.1,"y":0.1,"id":1}`, `{"t":"touch","phase":"up","x":0.1,"y":0.1,"id":1}`,
		`{"t":"text","text":"secret"}`, `{"t":"key","key":"enter"}`, `{"t":"button","name":"back"}`, `{"t":"rotate","to":"portrait"}`)
	w.phone.Has("eye: touch up 0")
	w.phone.Has("adb shell wm user-rotation lock 0") // it goes another way
	time.Sleep(300 * time.Millisecond)               // for what must not come
	for _, call := range w.phone.Calls() {
		if strings.HasPrefix(call, "eye: touch down 1") || strings.HasPrefix(call, "eye: touch up 1") || strings.HasPrefix(call, "eye: text") || strings.HasPrefix(call, "eye: key") {
			t.Errorf("the visitor is in another program: %s", call)
		}
	}
	close(stop)
	<-stopped
	w.send(`{"t":"restart"}`)
	w.until("the app starts again", isState(launching))
	w.until("the app runs again", isState(running))
	w.send(`{"t":"text","text":"again"}`)
	w.phone.Has("eye: text again")
	must(t, w.end())
}

func (d *demo) isIn(state string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state == state
}

// The messages of the contract for a phone of either kind.
func TestPlatformVectors(t *testing.T) {
	raw, err := os.ReadFile("../docs/contracts/demo-v1/vectors-platform.json")
	must(t, err)
	var file struct {
		Vectors []struct{ Name, From, Text, Does, Out string } `json:"vectors"`
	}
	must(t, json.Unmarshal(raw, &file))
	hellos := map[string][]byte{
		"hello of an Android phone":                                       wire.Hello(wire.Form{Width: 720, Height: 1280, Codec: "avc1.42e01f"}, wire.Device{Name: "Android 14", Scale: 2, Platform: wire.Android}),
		"hello of an Android phone with JPEG":                             wire.Hello(wire.Form{Width: 720, Height: 1280, Codec: "jpeg"}, wire.Device{Name: "Android 14", Scale: 2, Platform: wire.Android}),
		"hello of an iPhone that says so":                                 wire.Hello(wire.Form{Width: 1206, Height: 2622, Codec: "avc1.640032"}, wire.Device{Name: "iPhone 17", Scale: 3, Platform: "ios"}),
		"hello without the word is an iPhone, and the relay adds nothing": wire.Hello(wire.Form{Width: 1206, Height: 2622, Codec: "avc1.640032"}, wire.Device{Name: "iPhone 17", Scale: 3}),
		"hello of an Android phone for its owner":                         wire.Hello(wire.Form{Width: 720, Height: 1280, Codec: "jpeg"}, wire.Device{Name: "Android 14", Scale: 2, Platform: wire.Android, Buttons: []string{"back", "home"}}),
		"hello of an iPhone for its owner":                                wire.Hello(wire.Form{Width: 1206, Height: 2622, Codec: "jpeg"}, wire.Device{Name: "iPhone 17", Scale: 3, Platform: "ios", Buttons: []string{"home"}}),
		"hello of a phone that opens pages of the web, too":               wire.Hello(wire.Form{Width: 1206, Height: 2622, Codec: "jpeg"}, wire.Device{Name: "iPhone 17", Scale: 3, Platform: "ios", Buttons: []string{"home"}, Browser: true}),
	}
	read := 0
	for _, v := range file.Vectors {
		switch {
		case v.From == "device" && v.Out != "": // of a device that is newer than this one: the relay takes something out
		case v.From == "device" && v.Does == "pass":
			if string(hellos[v.Name]) != v.Text {
				t.Errorf("%s: this program says %s", v.Name, hellos[v.Name])
			}
			read++
		case v.From == "visitor":
			_, ok, err := wire.ReadDirect([]byte(strings.Replace(v.Text, "}", `,"n":1}`, 1)))
			if want := v.Does == "pass"; ok != want || err != nil && want {
				t.Errorf("%s: %t, %v", v.Name, ok, err)
			}
			read++
		}
	}
	if read != len(hellos)+3 {
		t.Errorf("%d examples of the contract are for this side, and %d were read", len(hellos)+3, read)
	}
}

// The trial for a real phone (try/android), against the made-up one: so its time on a real machine goes into the phone and not into the
// trial. It takes minutes, so it runs only when it is asked for.
func TestAndroidTrial(t *testing.T) {
	if os.Getenv("TRIAL") == "" {
		t.Skip("NOT RUN: TRIAL is not set")
	}
	withVideo(t)
	phone, folder := madeup.New(t), t.TempDir()
	try := filepath.Join(folder, "try")
	if said, err := exec.Command("go", "build", "-race", "-o", try, "./try/android").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, said)
	}
	self, err := os.Executable()
	must(t, err)
	cmd := exec.Command(try, phone.File(madeup.APK{Package: "org.iogrid.probe", Start: ".Main", Signed: true}), folder, self)
	cmd.Env = append(os.Environ(), "AS_DEMO_DEVICE="+phone.Folder, "AS_DEMO_PROGRAMS="+phone.Programs())
	said, err := cmd.CombinedOutput()
	t.Logf("%v\n%s", err, said)
	if err != nil {
		t.Fail()
	}
	if films, _ := filepath.Glob(filepath.Join(folder, "visitor-*.mp4")); len(films) == 0 {
		t.Error("no film")
	}
}

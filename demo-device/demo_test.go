package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

const key = "key-of-the-test"

// relay stands for demo-gateway: each connection of the device comes out of conns.
type relay struct {
	*httptest.Server
	conns  chan *websocket.Conn
	mu     sync.Mutex
	status int // when it does not want the device
}

func newRelay(t *testing.T) *relay {
	r := &relay{conns: make(chan *websocket.Conn, 4)}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		status := r.status
		r.mu.Unlock()
		if req.Header.Get("Authorization") != "Bearer "+key || req.Header.Get("Origin") != "" {
			status = http.StatusUnauthorized
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}})
		if err != nil {
			t.Error(err)
			return
		}
		conn.SetReadLimit(wire.MaxPicture)
		r.conns <- conn
		<-req.Context().Done()
	}))
	t.Cleanup(r.CloseClientConnections)
	return r
}

func (r *relay) say(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = status
}

type world struct {
	t      *testing.T
	relay  *relay
	conn   *websocket.Conn
	folder string
	demo   *demo
	ended  chan error
	log    *safe
}

type safe struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safe) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *safe) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// newWorld starts a demo with stand-ins and returns when the relay has its connection.
func newWorld(t *testing.T, others ...func(*settings)) *world {
	w := &world{t: t, folder: standInsFor(t), relay: newRelay(t), ended: make(chan error, 1), log: &safe{}}
	log.SetFlags(0)
	log.SetOutput(w.log)
	t.Cleanup(func() {
		if locked := w.demo != nil && w.demo.whole == nil; locked && slices.ContainsFunc(w.calls(), func(c string) bool { return c == "screen: whole" || c == "screen: home" }) {
			t.Error("a phone that is locked to its app opens its home screen, or iOS's edges")
		}
		if t.Failed() {
			t.Logf("log:\n%s\ncalls:\n%s", w.log, strings.Join(w.calls(), "\n"))
		}
	})
	s := settings{url: "ws" + strings.TrimPrefix(w.relay.URL, "http"), key: key, app: "app.zip", sources: "swift",
		work: t.TempDir(), reports: filepath.Join(w.folder, "build"), first: 2 * time.Second}
	for _, change := range others {
		change(&s)
	}
	w.demo = newDemo(s)
	w.runs(context.Background())
	return w
}

// runs starts the program. The test waits for its end before its folders are removed: until then the program writes into them.
func (w *world) runs(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	over := make(chan struct{})
	go func() {
		defer close(over)
		w.ended <- w.demo.run(ctx)
	}()
	w.t.Cleanup(func() {
		cancel()
		if w.conn != nil {
			_ = w.conn.CloseNow() // nobody reads any more, see wait
		}
		select {
		case <-over:
		case <-time.After(20 * time.Second):
			w.t.Error("the program does not end after the test")
		}
	})
}

// standInsFor puts the stand-ins into the way of this test. They write what they are asked into the folder.
func standInsFor(t *testing.T) string {
	folder := t.TempDir()
	bin := filepath.Join(folder, "bin")
	self, err := os.Executable()
	must(t, errors.Join(err, os.Mkdir(bin, 0o700)))
	for name := range standIns {
		if !slices.Contains([]string{"screen", "counts", "settings", "leaves", "rests", "leftover"}, name) { // that one is compiled, and these are no programs of the Mac
			must(t, os.Symlink(self, filepath.Join(bin, name)))
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv(standInFolder, folder)
	t.Setenv("GORACE", "atexit_sleep_ms=0") // else each stand-in takes a second to end
	if os.Getenv("STAND_IN_PLATFORM") == "" {
		t.Setenv("STAND_IN_PLATFORM", "iPhoneSimulator")
	}
	launchdFolder = folder
	systemApps(t, folder)
	return folder
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) calls() []string {
	raw, _ := os.ReadFile(filepath.Join(w.folder, "calls"))
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func (w *world) connected() {
	w.t.Helper()
	select {
	case w.conn = <-w.relay.conns:
	case <-time.After(10 * time.Second):
		w.t.Fatal("the device does not connect")
	}
}

type got struct {
	message map[string]any
	picture []byte
}

func (w *world) next() got {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	kind, raw, err := w.conn.Read(ctx)
	must(w.t, err)
	if kind == websocket.MessageBinary {
		return got{picture: raw}
	}
	var m map[string]any
	must(w.t, json.Unmarshal(raw, &m))
	return got{message: m}
}

// until reads up to a message for which ok says yes, and returns all of them.
func (w *world) until(what string, ok func(got) bool) []got {
	w.t.Helper()
	var all []got
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); {
		g := w.next()
		all = append(all, g)
		if ok(g) {
			return all
		}
	}
	w.t.Fatalf("never came: %s", what)
	return nil
}

func isState(state string) func(got) bool {
	return func(g got) bool { return g.message["t"] == "state" && g.message["state"] == state }
}

func isHello(width int, codec string) func(got) bool {
	return func(g got) bool {
		return g.message["t"] == "hello" && g.message["width"] == float64(width) && g.message["codec"] == codec
	}
}

func isKeyFrame(g got) bool { return g.picture != nil && g.picture[1] == 1 }

func (w *world) send(messages ...string) {
	w.t.Helper()
	for _, m := range messages {
		must(w.t, w.conn.Write(context.Background(), websocket.MessageText, []byte(m)))
	}
}

func (w *world) end() error {
	w.t.Helper()
	go func() { _ = w.conn.Close(websocket.StatusNormalClosure, "") }()
	return w.wait()
}

// wait is for the end of the program. The relay reads meanwhile, as the real one: else its closing of the line waits 5 s for an answer.
func (w *world) wait() error {
	w.t.Helper()
	go func(conn *websocket.Conn) {
		if conn == nil {
			select {
			case conn = <-w.relay.conns:
			case <-time.After(20 * time.Second):
				return
			}
		}
		for {
			if _, _, err := conn.Read(context.Background()); err != nil {
				return
			}
		}
	}(w.conn)
	select {
	case err := <-w.ended:
		return err
	case <-time.After(20 * time.Second):
		w.t.Fatal("the program does not end")
		return nil
	}
}

// has waits until these calls were made, in this order.
func (w *world) has(want ...string) {
	w.t.Helper()
	left := want
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		left = want
		for _, call := range w.calls() {
			if len(left) > 0 && strings.HasPrefix(call, left[0]) {
				left = left[1:]
			}
		}
		if len(left) == 0 {
			return
		}
	}
	w.t.Fatalf("not done, or not in this order, from %q on", left[0])
}

func TestNothingRunsOnAfterATest(t *testing.T) {
	var w *world
	t.Run("it leaves an open phone", func(t *testing.T) {
		w = newWorld(t)
		w.connected()
		w.until("a picture", func(g got) bool { return g.picture != nil })
	})
	select {
	case <-w.ended:
	default:
		t.Error("the program runs on")
	}
}

func TestDemo(t *testing.T) {
	t.Setenv("STAND_IN_COMPILE", "1500ms") // who does not wait for the compiler is seen
	w := newWorld(t)
	w.connected()
	first := w.next()
	if !isHello(800, "avc1.42e028")(first) {
		t.Fatalf("the first message is no hello: %v", first)
	}
	begin := w.until("a picture", func(g got) bool { return g.picture != nil })
	var states []string
	for _, g := range begin {
		if s, ok := g.message["state"].(string); ok && !slices.Contains(states, s) {
			states = append(states, s)
		}
	}
	// "running" and the first picture come from two sides, so the picture may be a little earlier.
	if !slices.Equal(states, []string{booting, installing, launching, running}) && !slices.Equal(states, []string{booting, installing, launching}) {
		t.Errorf("states: %v", states)
	}
	if last := begin[len(begin)-2]; !isKeyFrame(begin[len(begin)-1]) || last.message["t"] != "hello" && last.message["t"] != "state" {
		t.Error("the first picture is no key frame, or nothing says its form")
	}
	if !slices.ContainsFunc(begin, func(g got) bool { return g.message["device"] == "iPhone 17" }) {
		t.Error("the phone does not say its name")
	}
	w.has("xcrun simctl runtime dyld_shared_cache update --all", "xcrun simctl boot SEVENTEEN", "iOS is ready",
		"xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop", "screen: show")
	w.has("xcrun simctl boot SEVENTEEN", "xcrun simctl install SEVENTEEN", "xcrun simctl launch")
	w.has("xcrun simctl boot SEVENTEEN", "screen SEVENTEEN 1744 30 2500", "screen: connect", "screen: show")
	w.has("xcrun simctl bootstatus SEVENTEEN -b", "xcrun simctl spawn SEVENTEEN "+filepath.Join(w.demo.work, "letters"))
	inner := "codesign --force --sign - --timestamp=none " + filepath.Join(w.demo.work, "app", "Shop.app", "Frameworks", "Inner.framework")
	w.has(inner+"/Frameworks/Deep.framework", inner, strings.TrimSuffix(inner, "/Frameworks/Inner.framework"), "xcrun simctl bootstatus SEVENTEEN -b")
	w.has("xcrun --sdk macosx swiftc -O swift/screen.swift", "compiled swift/screen.swift", "xcrun simctl boot SEVENTEEN")
	w.has("xcrun --sdk iphonesimulator swiftc -O -target arm64-apple-ios17.0-simulator swift/letters.swift", "compiled swift/letters.swift",
		"xcrun simctl boot SEVENTEEN")

	if _, err := os.Stat(services("SEVENTEEN")); err != nil {
		t.Errorf("the phone's own services were not switched off: %v", err)
	}

	w.send(`{"t":"touch","phase":"down","x":0.5,"y":0.25,"id":0}`, `{"t":"touch","phase":"up","x":0.5,"y":0.25,"id":0}`,
		`{"t":"text","text":"Hi"}`, `{"t":"key","key":"enter"}`, `{"t":"text","text":"Grüße مرحبا"}`, `{"t":"key","key":"arrow-left"}`,
		`{"t":"touch","phase":"down","x":0.75,"y":0.5,"id":1}`,
		`{"t":"run","command":"id"}`, `{"t":"button","name":"home"}`, `{"t":"text","text":"-"}`, `{"t":"key","key":"tab"}`,
		`{"t":"rotate","to":"landscape"}`)
	w.has("screen: touch down 0 0.50000 0.25000", "screen: touch up 0 0.50000 0.25000", "letters: Hi", "key 40",
		"letters: Grüße مرحبا", "key 80", "screen: touch down 1 0.75000 0.50000", "xcrun simctl launch SEVENTEEN "+safari, "letters: -", "key 43", "screen: turn landscape")
	w.until("the wide picture", isHello(1744, "avc1.42e028"))
	if g := w.next(); !isKeyFrame(g) {
		t.Errorf("after hello comes no key frame: %v", g.message)
	}

	w.send(`{"t":"codec","want":"jpeg"}`)
	w.until("JPEG", isHello(1744, "jpeg"))
	if g := w.next(); !isKeyFrame(g) || g.picture[0] != wire.JPEG {
		t.Errorf("no JPEG after the hello that says so")
	}
	w.send(`{"t":"quality","kbps":1500}`, `{"t":"keyframe"}`, `{"t":"restart"}`)
	w.has("screen: kbps 1500", "screen: keyframe")
	w.until("the app starts again", isState(launching))
	w.until("the app runs again", isState(running))

	if err := w.end(); err != nil {
		t.Errorf("the end: %v", err)
	}
	for _, secret := range []string{key, "Grüße", "Hi", "0.25"} {
		if strings.Contains(w.log.String(), secret) {
			t.Errorf("the log has %q", secret)
		}
	}
	for _, call := range w.calls() {
		if strings.Contains(call, "THE KEY") || strings.Contains(call, key) {
			t.Errorf("another program got the key: %s", call)
		}
		if strings.HasPrefix(call, "xcrun") && strings.Contains(call, "Grüße") {
			t.Errorf("the text stands on a command line: %s", call)
		}
	}
}

// typed is what has gone into the phone, in its order: letters as they are, keys and taps in brackets.
func typed(w *world) string {
	var in strings.Builder
	for _, call := range w.calls() {
		if letters, ok := strings.CutPrefix(call, "letters: "); ok {
			in.WriteString(letters)
		} else if key, ok := strings.CutPrefix(call, "key "); ok {
			in.WriteString("<" + key + ">")
		} else if strings.HasPrefix(call, "screen: press") || strings.Contains(call, "pbcopy") {
			in.WriteString("<FROM OUTSIDE>")
		} else if strings.HasPrefix(call, "screen: touch down") {
			in.WriteString("<tap>")
		}
	}
	return in.String()
}

// Somebody types quickly on a busy machine: keys, letters without a key and taps between them. All of it goes in, once,
// in his order.
func TestNothingOvertakes(t *testing.T) {
	t.Setenv("STAND_IN_LETTERS", "slow")
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	busy, stop := context.WithCancel(t.Context())
	defer stop()
	for range 2 * runtime.NumCPU() {
		go func() {
			for busy.Err() == nil {
			}
		}()
	}
	want := ""
	for round := range 12 {
		for _, r := range "zwölf Straßen, -- it's 你好🙂" {
			w.send(`{"t":"text","text":"` + string(r) + `"}`)
			want += string(r)
			if r == 'ö' || r == 's' {
				w.send(`{"t":"key","key":"delete"}`)
				want += "<42>"
			}
		}
		if round%3 == 0 {
			w.send(`{"t":"touch","phase":"down","x":0.5,"y":0.5,"id":0}`)
			want += "<tap>"
		}
	}
	w.send(`{"t":"key","key":"enter"}`)
	want += "<40>"
	w.has("key 40")
	if got := typed(w); got != want {
		t.Errorf("it went in as\n%s\nand should have been\n%s", got, want)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// The ends of lines and fields are keys. What somebody pastes may be long, and may come from Windows.
func TestLongText(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	long := strings.Repeat("ü", 450)
	w.send(`{"t":"text","text":"a\nb\r\nc\td"}`, `{"t":"key","key":"tab"}`, `{"t":"text","text":"`+long+`"}`, `{"t":"key","key":"enter"}`)
	w.has("key 43", "key 43", "key 40")
	if got, want := typed(w), "a<40>b<40>c<43>d<43>"+long+"<40>"; got != want {
		t.Errorf("it went in as %q", got)
	}
	for _, call := range w.calls() {
		if n := len([]rune(call)); strings.HasPrefix(call, "letters: ") && n > 220 {
			t.Errorf("a line of %d letters: the program in the phone has no time for it", n)
		}
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// A tap and a letter go into the phone by two ways, so between them there is a moment. Taps alone never wait.
func TestTwoWays(t *testing.T) {
	d := newDemo(settings{})
	took := func(inside bool) time.Duration {
		d.last = time.Now()
		d.way(t.Context(), inside)
		return time.Since(d.last)
	}
	if long := took(true); long < betweenWays {
		t.Errorf("a letter waits %v for the tap before it", long)
	}
	if long := took(false); long >= betweenWays {
		t.Errorf("a tap waits %v for another tap", long)
	}
}

// What is typed before the program in the phone has started waits for it.
func TestLettersWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := newLetters().do(ctx, "key 40"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("it did not wait: %v", err)
	}
}

// The app goes in while iOS starts. When iOS does not take it yet, it goes in as soon as iOS is ready.
func TestInstallBesideTheStart(t *testing.T) {
	t.Setenv("STAND_IN_BOOT", "700ms")
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.has("xcrun simctl install", "iOS is ready", "xcrun simctl launch")
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

func TestInstallTooEarly(t *testing.T) {
	t.Setenv("STAND_IN_BOOT", "700ms")
	t.Setenv("STAND_IN_INSTALL", "late")
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.has("xcrun simctl install", "iOS is ready", "xcrun simctl install", "xcrun simctl launch")
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// Without the program inside the phone the texts are pasted.
func TestWithoutLetters(t *testing.T) {
	t.Setenv("STAND_IN_LETTERS", "no")
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	w.send(`{"t":"text","text":"für"}`, `{"t":"key","key":"tab"}`, `{"t":"text","text":"é"}`, `{"t":"key","key":"tab"}`)
	w.has("xcrun simctl pbcopy SEVENTEEN", "clipboard für", "screen: press 25 8", "screen: press 43 0", "clipboard é", "screen: press 25 8", "screen: press 43 0")
	if n := strings.Count(strings.Join(w.calls(), "\n"), "xcrun simctl spawn SEVENTEEN "+w.demo.work); n != 1 {
		t.Errorf("a program that never ran was started %d times", n)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// It ends in the middle, or says that it cannot. What it had goes in by no other way, and for the next line it is started
// again; after some times that is enough.
func TestLettersEnd(t *testing.T) {
	for _, how := range []string{"one", "wrong"} {
		t.Run(how, func(t *testing.T) {
			t.Setenv("STAND_IN_LETTERS", how)
			w := newWorld(t)
			w.connected()
			w.until("a picture", isKeyFrame)
			want := ""
			for _, letter := range []string{"ä", "ö", "ü"} {
				w.send(`{"t":"text","text":"`+letter+`"}`, `{"t":"key","key":"tab"}`)
				want += letter + "<43>"
			}
			w.send(`{"t":"key","key":"enter"}`, `{"t":"key","key":"tab"}`)
			w.has("screen: press 40 0", "screen: press 43 0")
			if got := typed(w); got != want+"<FROM OUTSIDE><FROM OUTSIDE>" {
				t.Errorf("it went in as %q", got)
			}
			if err := w.end(); err != nil {
				t.Error(err)
			}
		})
	}
}

// A program that is only late has the line and types it, so the line goes in by no other way. That program is ended before the
// next line goes in, else the two would mix.
func TestLateLettersAreTypedOnce(t *testing.T) {
	before := patience
	patience = 2 * time.Second // the one after it has to answer in this time, also on a full machine
	t.Cleanup(func() { patience = before })
	t.Setenv("STAND_IN_LETTERS", "late")
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	w.send(`{"t":"text","text":"abc"}`, `{"t":"key","key":"tab"}`)
	w.has("letters: abc", "xcrun simctl spawn SEVENTEEN "+w.demo.work, "key 43")
	if got := typed(w); got != "abc<43>" {
		t.Errorf("it went in as %q", got)
	}
	time.Sleep(1500 * time.Millisecond)
	if strings.Contains(strings.Join(w.calls(), "\n"), "still there") {
		t.Error("the late program goes on beside the new one")
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// The relay lets only known words through. If it ever does not, a word is still no way to another order for the phone.
func TestAWordIsNoOrder(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	before := len(w.calls()) // the proof opens Safari's sign once
	w.send(`{"t":"touch","phase":"down\nhome","x":0.5,"y":0.5,"id":0}`, `{"t":"rotate","to":"landscape\nhome"}`,
		`{"t":"codec","want":"jpeg\nhome"}`, `{"t":"button","name":"power"}`, `{"t":"key","key":"tab\nhome"}`, `{"t":"text","text":"x\u0000home"}`, `{"t":"key","key":"tab"}`)
	w.has("key 43")
	if slices.ContainsFunc(w.calls()[before:], func(call string) bool {
		return strings.HasPrefix(call, "screen: home") || strings.Contains(call, safari)
	}) {
		t.Error("a word of the visitor became an order")
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// When a text cannot be pasted, the log says so once and does not have the text.
func TestFailedPasteIsNotInTheLog(t *testing.T) {
	t.Setenv("STAND_IN_LETTERS", "no")
	t.Setenv("STAND_IN_PASTE", "fails")
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	w.send(`{"t":"text","text":"Grüße"}`, `{"t":"key","key":"tab"}`, `{"t":"text","text":"Öl"}`, `{"t":"key","key":"enter"}`)
	w.has("screen: press 43 0", "screen: press 40 0")
	if err := w.end(); err != nil {
		t.Error(err)
	}
	if said := w.log.String(); strings.Contains(said, "Grüße") || strings.Contains(said, "Öl") || strings.Count(said, "what is typed goes in from outside") != 1 {
		t.Errorf("the log: %s", said)
	}
}

func TestAppStops(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	w.demo.mu.Lock()
	pid := w.demo.pid
	w.demo.mu.Unlock()
	must(t, syscall.Kill(pid, syscall.SIGKILL))
	w.until("the app has stopped", isState(appStopped))
	w.send(`{"t":"restart"}`)
	w.until("the app runs again", isState(running))
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// states are those among what the relay has heard.
func states(all []got) (said []string) {
	for _, g := range all {
		if s, ok := g.message["state"].(string); ok {
			said = append(said, s)
		}
	}
	return said
}

const again = `{"t":"restart"}`

// Who waits for the app presses "Start the app again" more than once. That is one restart, and all else that he does gets to the
// new app in its order. When he has heard how it went, the next press is a new one.
func TestManyPressesAreOneRestart(t *testing.T) {
	const anew = "xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop"
	before := toEnd
	toEnd = 500 * time.Millisecond // all presses come before the first restart is over
	defer func() { toEnd = before }()
	w := newWorld(t)
	w.connected()
	w.until("the visitor has the phone", isState(running))
	n := len(w.calls())
	w.send(again, `{"t":"text","text":"abc"}`, again, `{"t":"key","key":"tab"}`, again, again, `{"t":"text","text":"d"}`, again)
	if said := states(w.until("it runs", isState(running))); !slices.Equal(said, []string{launching, running}) {
		t.Errorf("five presses: %q", said)
	}
	w.has(anew, anew, "letters: abc", "key 43", "letters: d")
	w.send(again, `{"t":"key","key":"escape"}`)
	if said := states(w.until("it runs once more", isState(running))); !slices.Equal(said, []string{launching, running}) {
		t.Errorf("the press after that: %q", said)
	}
	w.has("key 41")
	did := slices.DeleteFunc(w.calls()[n:], func(call string) bool {
		return call != anew && !strings.HasPrefix(call, "letters: ") && !strings.HasPrefix(call, "key ")
	})
	if !slices.Equal(did, []string{anew, "letters: abc", "key 43", "letters: d", anew, "key 41"}) {
		t.Errorf("what was done: %q", did)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

func TestScreenStartsAgain(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("a picture", isKeyFrame)
	w.send(`{"t":"rotate","to":"landscape"}`)
	w.until("the wide picture", isHello(1744, "avc1.42e028"))
	w.demo.mu.Lock()
	process := w.demo.screen.(*screen).cmd.Process
	w.demo.mu.Unlock()
	must(t, process.Kill())
	w.has("screen SEVENTEEN", "screen: turn landscape", "screen SEVENTEEN", "screen: connect", "screen: turn landscape", "screen: show")
	w.until("hello of the new one", isHello(1744, "avc1.42e028"))
	if g := w.next(); !isKeyFrame(g) {
		t.Errorf("no key frame after it: %v", g.message)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

func TestScreenAlwaysEnds(t *testing.T) {
	t.Setenv("STAND_IN_SCREEN", "ends")
	w := newWorld(t)
	w.connected()
	go func() {
		for w.conn != nil {
			if _, _, err := w.conn.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	if err := w.wait(); err == nil || !strings.Contains(err.Error(), "the screen program has ended") {
		t.Errorf("%v", err)
	}
}

// A mistake in the screen program is known before the phone starts.
func TestCompilerFindsAMistake(t *testing.T) {
	long := strings.Repeat("| a line of the program\n", 50)
	said := "demo/screen.swift:3:1: warning: this is old\n" + long + "demo/screen.swift:330:74: error: the first mistake\n" + long +
		"    `- error: the first mistake\ndemo/screen.swift:400:1: error: the second mistake\n" + long
	t.Setenv("STAND_IN_COMPILER", said)
	w := newWorld(t)
	err := w.wait()
	if err == nil || slices.ContainsFunc(w.calls(), func(call string) bool { return strings.Contains(call, "simctl boot") }) {
		t.Fatalf("the phone was started, or there is no error: %v", err)
	}
	if want := "demo/screen.swift:330:74: error: the first mistake (errors: 2)"; !strings.HasSuffix(err.Error(), want) {
		t.Errorf("%v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(w.demo.reports, "compile.txt")); err != nil || strings.TrimSpace(string(raw)) != strings.TrimSpace(said) {
		t.Errorf("the report has %d of %d bytes: %v", len(raw), len(said), err)
	}
}

func TestConnectAgain(t *testing.T) {
	w := newWorld(t)
	w.connected()
	w.until("running", isState(running))
	// Else the first key frame of all may come only with the second connection, and nothing is seen.
	w.until("a picture between key frames", func(g got) bool { return g.picture != nil && !isKeyFrame(g) })
	go func(c *websocket.Conn) { _ = c.Close(websocket.StatusServiceRestart, "") }(w.conn)
	w.connected()
	if g := w.next(); !isHello(800, "avc1.42e028")(g) {
		t.Fatalf("the second connection does not begin with hello: %v", g.message)
	}
	if g := w.next(); !isState(running)(g) {
		t.Fatalf("then comes no state: %v", g.message)
	}
	w.until("a picture", func(g got) bool {
		if g.picture != nil && !isKeyFrame(g) {
			t.Fatal("the first picture is no key frame")
		}
		return isKeyFrame(g)
	})
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

func TestTheRelaySaysNo(t *testing.T) {
	for status, wrong := range map[int]bool{http.StatusConflict: true, http.StatusUnauthorized: true, http.StatusGone: false} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			w := newWorld(t)
			w.connected()
			w.next()
			w.relay.say(status)
			_ = w.conn.CloseNow()
			if err := w.wait(); (err != nil) != wrong {
				t.Errorf("%d: %v", status, err)
			}
		})
	}
	for code, wrong := range map[websocket.StatusCode]bool{4400: true, 4401: true, 4409: true, 1000: false} {
		t.Run(strconv.Itoa(int(code)), func(t *testing.T) {
			w := newWorld(t)
			w.connected()
			go func() { _ = w.conn.Close(code, "") }()
			if err := w.wait(); (err != nil) != wrong {
				t.Errorf("%d: %v", code, err)
			}
		})
	}
}

// What a stranger has built wrong ends the demo with an error that says it, before the phone starts.
func TestWrongApp(t *testing.T) {
	for app, want := range map[string]error{"for a real one": errRealIPhone, "no program": errBroken, "no end": errBroken, "text": errBroken,
		"broken": errBroken, "Intel": errIntel, "outside": errBroken, "link": errBroken, "two": errNoApp} {
		t.Run(app, func(t *testing.T) {
			t.Setenv("STAND_IN_APP", app)
			if app == "for a real one" {
				t.Setenv("STAND_IN_PLATFORM", "iPhoneOS")
			}
			w := newWorld(t)
			outside := filepath.Join(w.demo.work, "outside") // two folders above the app
			must(t, os.WriteFile(outside, tiny(0x0100000c), 0o600))
			if err := w.wait(); !errors.Is(err, want) {
				t.Errorf("%v", err)
			}
			if slices.ContainsFunc(w.calls(), func(call string) bool { return strings.Contains(call, "simctl boot") }) {
				t.Error("the phone was started")
			}
			if raw, _ := os.ReadFile(outside); !bytes.Equal(raw, tiny(0x0100000c)) {
				t.Error("a program outside of the app was changed")
			}
		})
	}
}

// Before the visitor sees the phone nothing of what he does reaches it.
func TestNoTouchBeforeThePhoneIsThere(t *testing.T) {
	t.Setenv("STAND_IN_BOOT", "300ms")
	w := newWorld(t)
	w.connected()
	w.send(`{"t":"touch","phase":"down","x":0.125,"y":0.5,"id":0}`)
	w.until("a picture", isKeyFrame)
	w.send(`{"t":"touch","phase":"down","x":0.375,"y":0.5,"id":0}`)
	w.has("screen: touch down 0 0.37500 0.50000")
	if slices.ContainsFunc(w.calls(), func(call string) bool { return strings.Contains(call, "0.12500") }) {
		t.Error("a touch from before went into the phone")
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// The program ends by itself when nobody ends the demo, and leaves nothing of it on the disk.
func TestEndsByItself(t *testing.T) {
	standInsFor(t)
	relay := newRelay(t)
	before := grace
	grace = 0
	t.Cleanup(func() { grace = before })
	folder := t.TempDir()
	t.Chdir(folder)
	must(t, os.Mkdir("tmp", 0o700))
	must(t, os.WriteFile("app.zip", []byte("zip"), 0o600))
	for name, value := range map[string]string{"DEMO_URL": "ws" + strings.TrimPrefix(relay.URL, "http"), "DEMO_DEVICE_KEY": key,
		"DEMO_APP": filepath.Join(folder, "app.zip"), "DEMO_SECONDS": "1", "TMPDIR": filepath.Join(folder, "tmp"), "LC_ALL": ""} {
		t.Setenv(name, value)
	}
	if err := start(); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
	if left, err := os.ReadDir("tmp"); err != nil || len(left) > 0 {
		t.Errorf("it leaves %v: %v", left, err)
	}
}

// Two years of nanoseconds still fit into a duration. When they do not, the phone ends in the moment in which it starts.
func TestNoTimeLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), until(63072000))
	defer cancel()
	if end, _ := ctx.Deadline(); time.Until(end) < 729*24*time.Hour || ctx.Err() != nil {
		t.Errorf("it ends in %s: %v", time.Until(end), ctx.Err())
	}
}

func TestEnvironment(t *testing.T) {
	app := filepath.Join(t.TempDir(), "app.zip")
	must(t, os.WriteFile(app, []byte("zip"), 0o600))
	good := map[string]string{"DEMO_URL": "wss://build.example.org/v1/demos/1/device", "DEMO_DEVICE_KEY": key, "DEMO_APP": app, "DEMO_SECONDS": "600"}
	none := filepath.Join(filepath.Dir(app), "apps.json")
	must(t, os.WriteFile(none, []byte("[]"), 0o600))
	for name, change := range map[string][]string{
		"good": {"", ""}, "on this machine": {"DEMO_URL", "ws://127.0.0.1:1/x"}, "bad: not encrypted": {"DEMO_URL", "ws://build.example.org/x"},
		"bad: a name that looks like this machine": {"DEMO_URL", "ws://127.0.0.1.example.org/x"}, "bad: no address": {"DEMO_URL", ""},
		"bad: no key": {"DEMO_DEVICE_KEY", ""}, "bad: no app": {"DEMO_APP", "/no/app.zip"}, "bad: no time": {"DEMO_SECONDS", "soon"},
		"a phone without a time limit": {"DEMO_SECONDS", "63072000"}, "bad: no app, and a word for a whole phone": {"DEMO_APP", "/no/app.zip", "DEMO_HOME", "1"},
		"a whole phone without any app": {"DEMO_APP", "/no/app.zip", "DEMO_HOME", "1", "DEMO_APPS", none},
	} {
		t.Run(name, func(t *testing.T) {
			for i := 2; i < len(change); i += 2 {
				t.Setenv(change[i], change[i+1])
			}
			for k, v := range good {
				if k == change[0] {
					v = change[1]
				}
				t.Setenv(k, v)
			}
			s, seconds, err := fromEnvironment()
			if (err != nil) != strings.HasPrefix(name, "bad") {
				t.Fatal(err)
			}
			if err != nil && strings.Contains(err.Error(), key) {
				t.Error("the error has the key")
			}
			want := 600
			if change[0] == "DEMO_SECONDS" {
				want = 2 * 365 * 24 * 60 * 60
			}
			if err == nil && (s.key != key || seconds != want) {
				t.Errorf("%+v, %d", s, seconds)
			}
			if err == nil && os.Getenv("LC_ALL") != "en_US.UTF-8" {
				t.Error("no language, so pbcopy takes an ü for two letters")
			}
			if os.Getenv("DEMO_DEVICE_KEY") != "" {
				t.Error("the key is still in the environment")
			}
		})
	}
}

// iOS can start an app and not show it: the glass stays black. Nobody says that the app runs before it is seen, and what helps is
// done for the visitor. When nothing helps he gets the sentence that says what he can do.
func TestAppThatIsNotSeen(t *testing.T) {
	const front, anew = "xcrun simctl launch SEVENTEEN com.example.shop", "xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop"
	before := toAppear
	toAppear = 300 * time.Millisecond
	defer func() { toAppear = before }()
	for name, c := range map[string]struct {
		dark   string // after which starts of the app nothing is on the glass
		first  string // the state with which the visitor gets the phone
		starts []string
		last   string // the state after his restart
	}{
		"it is started once more":      {"2", running, []string{anew, anew, anew}, running},
		"it is brought to the front":   {"2 3", running, []string{anew, anew, anew, front}, running},
		"nothing helps":                {"2 3 4", running, []string{anew, anew, anew, front}, appStopped},
		"at the first start":           {"1", running, []string{anew, front, anew}, running},
		"at the first start, no help":  {"1 2", appStopped, []string{anew, front, anew}, running},
		"it is seen as it always is":   {"", running, []string{anew, anew}, running},
		"after a restart that is good": {"3", running, []string{anew, anew}, running},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("STAND_IN_DARK", c.dark)
			w := newWorld(t)
			w.connected()
			w.until("the visitor has the phone", func(g got) bool { return isState(running)(g) || isState(appStopped)(g) })
			w.demo.mu.Lock()
			first := w.demo.state
			w.demo.mu.Unlock()
			if first != c.first {
				t.Errorf("he has it with the state %q", first)
			}
			w.until("a picture", isKeyFrame)
			w.send(`{"t":"restart"}`, finger("down", 0.5, 0.5), finger("up", 0.5, 0.5))
			w.until("it starts again", isState(launching))
			// What the relay hears is what the visitor sees: he is not told that it runs while the glass is black.
			w.until("how it went", func(g got) bool {
				if !isState(running)(g) && !isState(appStopped)(g) {
					return false
				}
				if _, err := os.Stat(filepath.Join(w.folder, "nothing on the glass")); (err == nil) != isState(appStopped)(g) {
					t.Errorf("black: %t, and he hears %v", err == nil, g.message)
				}
				if !isState(c.last)(g) {
					t.Errorf("he hears %v", g.message)
				}
				return true
			})
			w.send(`{"t":"key","key":"tab"}`)
			var starts []string
			heard := func() (all []string) {
				starts = nil
				for _, call := range w.calls() {
					if call == front || call == anew {
						starts = append(starts, call)
					}
					if strings.HasPrefix(call, "screen: touch down") {
						all = append(all, call)
					}
				}
				return all
			}
			if c.last == running {
				w.has("key 43")
				if len(heard()) != 1 {
					t.Errorf("the finger that waited: %q", heard())
				}
			} else {
				time.Sleep(200 * time.Millisecond)
				if len(heard()) != 0 {
					t.Errorf("a finger went to an app that is not seen: %q", heard())
				}
				must(t, os.Remove(filepath.Join(w.folder, "nothing on the glass")))
				w.until("it is there after all", isState(running))
				w.send(finger("down", 0.5, 0.5))
				w.has("screen: touch down 0 0.50000 0.50000")
			}
			if !slices.Equal(starts, c.starts) {
				t.Errorf("the starts: %q", starts)
			}
			if err := w.end(); err != nil {
				t.Error(err)
			}
		})
	}
}

// When he starts the app again out of a page that iOS has laid over it, the glass is not black for a moment: the app ends first, and
// it starts when iOS has cleared up after that.
func TestRestartOutOfAPageOverTheApp(t *testing.T) {
	const end, anew = "xcrun simctl terminate SEVENTEEN com.example.shop", "xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop"
	before := toEnd
	toEnd = clearsUp + 100*time.Millisecond
	defer func() { toEnd = before }()
	w := newWorld(t)
	w.connected()
	w.until("the visitor has the phone", isState(running))
	must(t, os.WriteFile(filepath.Join(w.folder, "a page over the app"), nil, 0o600))
	n := len(w.calls())
	w.send(`{"t":"restart"}`)
	w.until("it starts again", isState(launching))
	w.until("it runs", isState(running))
	var did []string
	for _, call := range w.calls()[n:] {
		if strings.HasPrefix(call, "xcrun simctl terminate ") || strings.HasPrefix(call, "xcrun simctl launch ") {
			did = append(did, call)
		}
	}
	if !slices.Equal(did, []string{end, anew}) {
		t.Errorf("what was done: %q", did)
	}
	if _, err := os.Stat(filepath.Join(w.folder, "nothing on the glass")); err == nil {
		t.Error("he hears that it runs, and the glass is black")
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// The first thing on a black glass is iOS opening the app: no touch gets to the app yet, so nobody says that it runs, and nobody
// starts it once more because of that.
func TestAppIsOpened(t *testing.T) {
	const front, anew = "xcrun simctl launch SEVENTEEN com.example.shop", "xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop"
	before, beforeThat := toAppear, toOpen
	toAppear, toOpen = 300*time.Millisecond, 900*time.Millisecond
	defer func() { toAppear, toOpen = before, beforeThat }()
	t.Setenv("STAND_IN_DARK", "1")
	w := newWorld(t)
	black := filepath.Join(w.folder, "nothing on the glass")
	lit := make(chan time.Time, 1)
	go func() {
		for was, end := false, time.Now().Add(20*time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			_, err := os.Stat(black)
			if was && err != nil {
				break
			}
			was = was || err == nil
		}
		lit <- time.Now()
	}()
	w.connected()
	w.until("it runs", func(g got) bool {
		if isState(appStopped)(g) {
			t.Error("he hears that the app has stopped while iOS opens it")
		}
		return isState(running)(g)
	})
	if took := time.Since(<-lit); took < toOpen-100*time.Millisecond {
		t.Errorf("he hears that it runs %v after the first thing on the glass", took)
	}
	starts := slices.DeleteFunc(w.calls(), func(call string) bool { return call != front && call != anew })
	if !slices.Equal(starts, []string{anew, front}) {
		t.Errorf("the starts: %q", starts)
	}
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

// A game can say "press start" on a black glass, half a second yes and half a second no, without the bar of iOS. It is there, and it
// is not started again for that.
func TestAppThatBlinksOnBlack(t *testing.T) {
	const anew = "xcrun simctl launch --terminate-running-process SEVENTEEN com.example.shop"
	before := toOpen
	toOpen = 600 * time.Millisecond
	defer func() { toOpen = before }()
	w := newWorld(t)
	w.connected()
	w.until("it runs", isState(running))
	black, done, blinks := filepath.Join(w.folder, "nothing on the glass"), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(blinks)
		for n := 0; ; n++ {
			select {
			case <-done:
				return
			case <-time.After(250 * time.Millisecond):
			}
			if n%2 == 0 {
				_ = os.WriteFile(black, nil, 0o600)
			} else {
				_ = os.Remove(black)
			}
		}
	}()
	time.Sleep(600 * time.Millisecond)
	n := len(w.calls())
	w.send(`{"t":"restart"}`)
	w.until("it starts again", isState(launching))
	w.until("it runs", func(g got) bool {
		if isState(appStopped)(g) {
			t.Error("he hears that the app has stopped")
		}
		return isState(running)(g) || isState(appStopped)(g)
	})
	starts := slices.DeleteFunc(w.calls()[n:], func(call string) bool { return !strings.HasPrefix(call, "xcrun simctl launch ") })
	if !slices.Equal(starts, []string{anew}) {
		t.Errorf("the starts: %q", starts)
	}
	close(done)
	<-blinks
	if err := w.end(); err != nil {
		t.Error(err)
	}
}

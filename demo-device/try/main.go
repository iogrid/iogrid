// try <app.zip of the probe> <folder for the results> <command of the device...>
//
// Stands for the relay and for a visitor, on the same Mac as the device, and measures what the
// visitor would see: how long the start takes, how long a touch takes until the picture has changed,
// how many pictures a second come, whether text arrives and whether a touch hits its place after a
// turn. The app is the small one in probe/, which writes down what has arrived in it, and starts afresh
// for each test. Everything is in results.json; the exit code is 1 when something did not do what it
// should. Where an answer is missing for 5 s, look/ says what the app and the phone did then. With
// TRY=start only the first seconds, touches, text and the ways out of the app are tried, with TRY=own the app is our own, which
// says nothing itself. film.txt has the times for film.h264, memory.txt what our programs need.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	relay "github.com/iogrid/iogrid/demo-device/internal/line/madeup"
	browser "github.com/iogrid/iogrid/demo-device/internal/visitor"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

const probeID = "io.iogrid.probe"

type picture struct {
	at     time.Time
	kind   byte
	key    bool
	micros uint64
	size   int
}

type said struct {
	at time.Time
	m  map[string]any
}

type visitor struct {
	folder  string
	reports string // of the device
	from    time.Time
	conns   chan *websocket.Conn
	conn    *websocket.Conn
	film    *os.File
	times   *os.File // of the pictures in it
	heard   string   // the file of the probe
	looks   int
	upright bool             // the app names upright positions only
	rate    atomic.Int64     // of the line to the relay, in bytes a second; 0 = as quick as it is
	him     *browser.Visitor // when he has the direct way
	touched int              // so often since then

	mu       sync.Mutex
	pictures []picture
	messages []said
	pause    bool
	dark     bool  // it is not filmed any more
	lost     error // the connection

	results map[string]any
	wrong   []string
}

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: try <app.zip> <folder for the results> <command of the device...>")
		os.Exit(2)
	}
	v := &visitor{folder: os.Args[2], reports: "build", upright: os.Getenv("TRY") == "upright", from: time.Now(), conns: make(chan *websocket.Conn, 1), results: map[string]any{}}
	err := v.run(os.Args[1], os.Args[3:])
	if err != nil {
		v.wrong = append(v.wrong, err.Error())
	}
	v.save()
	if len(v.wrong) > 0 {
		fmt.Fprintf(os.Stderr, "try: WRONG: %s\n", strings.Join(v.wrong, "\ntry: WRONG: "))
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "try: everything did what it should")
}

// save writes what is known. It is called after each part: somebody may end this program.
func (v *visitor) save() {
	v.results["wrong"] = v.wrong
	raw, _ := json.MarshalIndent(v.results, "", " ")
	if err := os.WriteFile(filepath.Join(v.folder, "results.json"), append(raw, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func (v *visitor) run(app string, command []string) error {
	if err := os.MkdirAll(v.folder, 0o755); err != nil {
		return err
	}
	film, err := os.Create(filepath.Join(v.folder, "film.h264"))
	if err != nil {
		return err
	}
	defer func() { _ = film.Close() }()
	v.film = film
	times, err := os.Create(filepath.Join(v.folder, "film.txt"))
	if err != nil {
		return err
	}
	defer func() { _ = times.Close() }()
	v.times = times

	// A small memory for what arrives, as if the visitor were far away: then a stop of him is felt.
	listen := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var set error
		err := c.Control(func(fd uintptr) { set = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 64<<10) })
		return errors.Join(err, set)
	}}
	l, err := listen.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	const key = "a-key-for-this-machine-only"
	go func() {
		_ = http.Serve(slowLine{l, &v.rate}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+key {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}})
			if err != nil {
				return
			}
			conn.SetReadLimit(wire.MaxPicture)
			v.conns <- conn
			<-r.Context().Done()
		}))
	}()

	device := exec.Command(command[0], command[1:]...)
	device.Env = append(os.Environ(), "DEMO_ID=try", "DEMO_URL=ws://"+l.Addr().String()+"/device", "DEMO_DEVICE_KEY="+key, "DEMO_APP="+app, "DEMO_SECONDS=3300") // all parts need more than 26 minutes
	device.Stdout, device.Stderr = os.Stderr, os.Stderr
	v.from = time.Now()
	fmt.Fprintf(os.Stderr, "try: begins at %s\n", v.from.Format(time.TimeOnly))
	if err := device.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- device.Wait() }()
	defer func() { _ = device.Process.Kill() }()
	select {
	case v.conn = <-v.conns:
	case err := <-ended:
		return fmt.Errorf("the device has ended before it connected: %w", err)
	case <-time.After(20 * time.Second):
		return errors.New("the device does not connect within 20 s")
	}
	go v.read()
	go relay.Asks(v.conn)
	go v.memory()

	started := make(chan bool, 1)
	go func() {
		started <- v.until(20*time.Minute, func() bool { return len(v.pictures) > 0 && v.state() == "running" })
	}()
	select {
	case ok := <-started:
		if !ok {
			return errors.New("no phone after 20 minutes")
		}
	case err := <-ended:
		return fmt.Errorf("the device has ended before the phone was there: %w", err)
	}
	v.start()
	v.save()
	type part struct {
		name string
		do   func() (any, error)
	}
	if os.Getenv("TRY") == "own" {
		answer, err := v.ownApp()
		if err != nil {
			v.wrong = append(v.wrong, "our own app: "+err.Error())
		}
		v.results["own_app"] = answer
		return v.over(ended)
	}
	parts := []part{{"first_seconds", v.firstSeconds}, {"ways_out", v.waysOut}, {"place", v.place}, {"upper_edge", v.upperEdge}, {"touch", v.touches}, {"keys", v.keys}, {"letters", v.letters}}
	if os.Getenv("TRY") != "start" {
		parts = append(parts, []part{{"zones", v.zones}, {"edges", v.edges}, {"honest", v.honest}, {"drawers", v.drawers}, {"sides", v.sides}, {"restarts", v.restarts}, {"dark_page", v.darkPage}, {"turns_in_code", v.turnsInCode}, {"question", v.question}, {"net", v.net}, {"two_hands", v.twoHands}, {"over_the_app", v.overTheApp}, {"home_screen", v.homeScreen}, {"sheets", v.sheets}, {"hidden_links", v.hiddenLinks}, {"busy", v.busy}, {"web", v.web}, {"two_fingers", v.twoFingers}, {"turn", v.turns},
			{"moving", v.moving}, {"direct", v.direct}, {"slow_visitor", v.slow}, {"encoder", v.encoder}, {"jpeg", v.jpeg},
			{"start_again", v.again}, {"app_ends", v.appEnds}, {"ten_minutes", v.tenMinutes}, {"slow_line", v.slowLine}}...)
	}
	parts = append(parts, part{"glass", v.glassStays}) // only by name
	if only := strings.Fields(os.Getenv("PARTS")); len(only) == 0 {
		parts = parts[:len(parts)-1]
	} else {
		parts = slices.DeleteFunc(parts, func(p part) bool { return !slices.Contains(only, p.name) })
		slices.SortFunc(parts, func(a, b part) int { return slices.Index(only, a.name) - slices.Index(only, b.name) })
	}
	frozen := map[string][]float64{}
	for _, part := range parts {
		from := time.Now()
		var answer any
		var err error
		if part.name != "first_seconds" {
			err = v.fresh()
		}
		if err == nil {
			answer, err = part.do()
		}
		if err != nil {
			v.wrong = append(v.wrong, part.name+": "+err.Error())
		}
		if list := v.frozen(from); len(list) > 0 {
			frozen[part.name] = list
			v.results["the_app_was_frozen_ms"] = frozen
			fmt.Fprintf(os.Stderr, "try: %s: the app was frozen: %v ms\n", part.name, list)
		}
		v.results[part.name] = answer
		raw, _ := json.Marshal(answer)
		fmt.Fprintf(os.Stderr, "try: %s, %.0f s: %s\n", part.name, time.Since(from).Seconds(), raw)
		if part.name == "touch" || part.name == "moving" || part.name == "direct" {
			fmt.Fprintf(os.Stderr, "VERDICT: LOOK: numbers, %s: %s\n", part.name, raw)
		}
		v.save()
		v.mu.Lock()
		lost := v.lost
		v.mu.Unlock()
		if lost != nil {
			return fmt.Errorf("the connection is gone after %s, and the rest was not tried: %w", part.name, lost)
		}
	}

	return v.over(ended)
}

// over ends the demo as the relay does.
func (v *visitor) over(ended <-chan error) error {
	from := time.Now()
	_ = v.conn.Close(websocket.StatusNormalClosure, "")
	select {
	case err := <-ended:
		v.results["end_ms"] = ms(time.Since(from))
		if err != nil {
			return fmt.Errorf("at the end of the demo: %w", err)
		}
	case <-time.After(20 * time.Second):
		return errors.New("the device does not end when the demo is over")
	}
	return nil
}

func ms(d time.Duration) float64 { return math.Round(float64(d.Microseconds())/100) / 10 }

func (v *visitor) read() {
	for {
		v.mu.Lock()
		pause := v.pause
		v.mu.Unlock()
		if pause {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		kind, raw, err := v.conn.Read(context.Background())
		if err != nil {
			v.mu.Lock()
			v.lost = err
			v.mu.Unlock()
			return
		}
		at := time.Now()
		v.mu.Lock()
		if kind == websocket.MessageBinary && len(raw) > 16 {
			v.pictures = append(v.pictures, picture{at, raw[0], raw[1] == 1, binary.BigEndian.Uint64(raw[8:]), len(raw) - 16})
			if raw[0] == wire.H264 && !v.dark {
				_, _ = v.film.Write(raw[16:])
				_, _ = fmt.Fprintln(v.times, at.Sub(v.from).Milliseconds(), len(raw)-16, raw[1])
			}
		} else {
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			v.messages = append(v.messages, said{at, m})
		}
		v.mu.Unlock()
	}
}

// until looks every few milliseconds; ok is called with the lock.
func (v *visitor) until(most time.Duration, ok func() bool) bool {
	for end := time.Now().Add(most); ; time.Sleep(2 * time.Millisecond) {
		v.mu.Lock()
		yes := ok()
		v.mu.Unlock()
		if yes || time.Now().After(end) {
			return yes
		}
	}
}

func (v *visitor) state() string {
	for _, s := range slices.Backward(v.messages) {
		if s.m["t"] == "state" {
			return s.m["state"].(string)
		}
	}
	return ""
}

// hello after a moment; with the lock.
func (v *visitor) hello(after time.Time, width float64, codec string) bool {
	return slices.ContainsFunc(v.messages, func(s said) bool {
		c, _ := s.m["codec"].(string)
		return s.m["t"] == "hello" && s.at.After(after) && s.m["width"] == width && strings.HasPrefix(c, codec)
	})
}

func (v *visitor) first(after time.Time, ok func(picture) bool) *picture {
	i := slices.IndexFunc(v.pictures, func(p picture) bool { return p.at.After(after) && ok(p) })
	if i < 0 {
		return nil
	}
	return &v.pictures[i]
}

func (v *visitor) send(format string, args ...any) time.Time {
	at := time.Now()
	_ = v.conn.Write(context.Background(), websocket.MessageText, fmt.Appendf(nil, format, args...))
	return at
}

func (v *visitor) touch(phase string, id int, x, y float64) time.Time {
	number := ""
	if v.him != nil { // both ways, with the same number
		v.touched++
		number = fmt.Sprintf(`,"n":%d`, v.touched)
	}
	m := fmt.Sprintf(`{"t":"touch","phase":%q,"x":%.5f,"y":%.5f,"id":%d%s}`, phase, x, y, id, number)
	at := time.Now()
	if v.him != nil {
		_ = v.him.Hand(m)
	}
	v.send("%s", m)
	return at
}

func (v *visitor) tap(x, y float64) time.Time {
	at := v.touch("down", 0, x, y)
	time.Sleep(60 * time.Millisecond)
	v.touch("up", 0, x, y)
	return at
}

// still waits until no picture has come for a while: longer than the device takes to make the last
// one sharper.
func (v *visitor) still() bool {
	return v.until(10*time.Second, func() bool {
		n := len(v.pictures)
		return n == 0 || time.Since(v.pictures[n-1].at) > 900*time.Millisecond
	})
}

// What the probe has heard.

type event struct {
	At   float64         `json:"at"` // milliseconds since 1970
	What string          `json:"what"`
	V    json.RawMessage `json:"v"`
}

func (e event) time() time.Time { return time.UnixMicro(int64(e.At * 1000)) }

func (v *visitor) find() error {
	out, err := exec.Command("xcrun", "simctl", "get_app_container", "booted", probeID, "data").Output()
	v.heard = filepath.Join(strings.TrimSpace(string(out)), "Documents", "heard.jsonl")
	return err
}

func (v *visitor) events(after time.Time, what string) (list []event) {
	raw, _ := os.ReadFile(v.heard)
	for line := range bytes.Lines(raw) {
		var e event
		if json.Unmarshal(line, &e) == nil && e.What == what && e.time().After(after) {
			list = append(list, e)
		}
	}
	return list
}

// frozen says how long the main thread of the probe did not answer, each time.
func (v *visitor) frozen(after time.Time) (list []float64) {
	for _, e := range v.events(after, "free") {
		var long float64
		_ = json.Unmarshal(e.V, &long)
		list = append(list, math.Round(long))
	}
	if begun := v.events(after, "frozen"); len(begun) > len(list) {
		list = append(list, ms(time.Since(begun[len(begun)-1].time()))) // and still is
	}
	return list
}

// fresh starts the probe from its beginning, as the visitor does.
func (v *visitor) fresh() error {
	at := v.send(`{"t":"restart"}`)
	if !v.until(time.Minute, v.seen(at, "launching")) || !v.until(time.Minute, v.seen(at, "running")) {
		return errors.New("the app does not start again")
	}
	if err := v.find(); err != nil {
		return err
	}
	if _, ok := v.waits(at, "drawn"); !ok {
		return errors.New("the app shows nothing after its start")
	}
	return nil
}

// seen: a state that came after a moment; with the lock.
func (v *visitor) seen(after time.Time, state string) func() bool {
	return func() bool {
		return slices.ContainsFunc(v.messages, func(s said) bool { return s.at.After(after) && s.m["state"] == state })
	}
}

// waits is hears for what has to come. After 5 s without it somebody looks why, and it may still come.
func (v *visitor) waits(after time.Time, what string) (event, bool) {
	if e, ok := v.hears(after, what, 5*time.Second); ok {
		return e, true
	}
	v.look(what)
	return v.hears(after, what, 20*time.Second)
}

func (v *visitor) hears(after time.Time, what string, most time.Duration) (event, bool) {
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if list := v.events(after, what); len(list) > 0 {
			return list[0], true
		}
	}
	return event{}, false
}

func (v *visitor) last(what string, into any) {
	if list := v.events(time.Time{}, what); len(list) > 0 {
		_ = json.Unmarshal(list[len(list)-1].V, into)
	}
}

// The parts.

func (v *visitor) start() {
	v.mu.Lock()
	times := map[string]any{}
	for _, s := range v.messages {
		name := fmt.Sprint(s.m["t"])
		if name == "state" {
			name = fmt.Sprint(s.m["state"])
		}
		if times[name] == nil {
			times[name] = v.second(s.at)
		}
	}
	times["picture"] = v.second(v.pictures[0].at)
	if !v.pictures[0].key {
		v.wrong = append(v.wrong, "the first picture is no key frame")
	}
	v.mu.Unlock()
	v.results["start_seconds"] = times
	if os.Getenv("TRY") == "own" {
		fmt.Fprintf(os.Stderr, "try: start: %v\n", times)
		return
	}
	if err := v.find(); err != nil {
		v.wrong = append(v.wrong, "the probe is not in the phone: "+err.Error())
	}
	if e, ok := v.waits(time.Time{}, "drawn"); ok {
		times["the_app_has_drawn"] = v.second(e.time())
	}
	var keychain struct{ Add, Read int }
	var same struct{ Same bool }
	v.last("keychain", &keychain)
	v.last("keychain", &same)
	v.results["keychain"] = map[string]any{"add": keychain.Add, "read": keychain.Read, "same": same.Same}
	if !same.Same {
		v.wrong = append(v.wrong, "the keychain does not work")
	}
	fmt.Fprintf(os.Stderr, "try: start: %v, keychain: %v\n", times, same.Same)
}

func (v *visitor) second(at time.Time) float64 { return math.Round(at.Sub(v.from).Seconds()*10) / 10 }

// firstSeconds: the visitor touches at once when he has the phone, twice a second, for a quarter of a minute.
// How much slower is it in the beginning?
func (v *visitor) firstSeconds() (any, error) {
	type five struct{ toApp, toPicture []float64 }
	parts := make([]five, 3)
	from := time.Now()
	lost := 0
	answer := map[string]any{}
	for {
		since := time.Since(from)
		if since >= 15*time.Second {
			break
		}
		part := &parts[int(since.Seconds())/5]
		at := v.tap(0.5, 0.6)
		e, ok := v.hears(at, "down", 3*time.Second)
		if !ok {
			lost++
			continue
		}
		if answer["first_touch_heard"] == nil {
			answer["first_touch_heard"] = v.second(e.time())
		}
		part.toApp = append(part.toApp, ms(e.time().Sub(at)))
		var p *picture
		v.until(3*time.Second, func() bool { p = v.first(e.time(), func(picture) bool { return true }); return p != nil })
		if p != nil {
			part.toPicture = append(part.toPicture, ms(p.at.Sub(at)))
		}
		time.Sleep(500*time.Millisecond - min(time.Since(at), 500*time.Millisecond))
	}
	for i, part := range parts {
		answer[fmt.Sprintf("from_%02d_s", i*5)] = map[string]any{"touch_to_app_ms": of(part.toApp), "touch_to_picture_ms": of(part.toPicture)}
	}
	answer["lost"] = lost
	if lost > 0 {
		return answer, fmt.Errorf("%d touches were lost", lost)
	}
	return answer, nil
}

type spread struct {
	N   int     `json:"n"`
	Min float64 `json:"min"`
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	Max float64 `json:"max"`
}

func of(list []float64) spread {
	if len(list) == 0 {
		return spread{}
	}
	slices.Sort(list)
	at := func(part float64) float64 { return list[min(len(list)-1, int(math.Ceil(part*float64(len(list))))-1)] }
	return spread{len(list), list[0], at(0.5), at(0.95), list[len(list)-1]}
}

// touches: the pad changes its colour when a finger comes down. Before each touch nothing moves, so
// the next picture is the answer.
func (v *visitor) touches() (any, error) {
	const tries = 20
	var toApp, toPicture []float64
	for i := range tries {
		if !v.still() {
			return nil, errors.New("the page is never still")
		}
		time.Sleep(time.Duration(i*7%33) * time.Millisecond) // not in step with the screen
		x, y := 0.2+0.6*float64(i%5)/4, 0.35+0.5*float64(i%7)/6
		at := v.touch("down", 0, x, y)
		var p *picture
		v.until(3*time.Second, func() bool { p = v.first(at, func(picture) bool { return true }); return p != nil })
		if p != nil {
			toPicture = append(toPicture, ms(p.at.Sub(at)))
		}
		if e, ok := v.hears(at, "down", time.Second); ok {
			toApp = append(toApp, ms(e.time().Sub(at)))
		}
		v.touch("up", 0, x, y)
	}
	answer := map[string]any{"tries": tries, "touch_to_app_ms": of(toApp), "touch_to_picture_ms": of(toPicture)}
	switch s := of(toPicture); {
	case s.N < tries:
		return answer, fmt.Errorf("%d of %d touches changed nothing", tries-s.N, tries)
	case s.P50 > 150 || s.P95 > 300:
		return answer, errors.New("slower than 150 ms in the middle or 300 ms at 95 of 100")
	}
	return answer, nil
}

// begin taps on the field and waits for the keyboard.
func (v *visitor) begin(answers map[string]any) error {
	var place [2]float64
	v.last("field", &place)
	at := v.tap(place[0], place[1])
	e, ok := v.waits(at, "focus")
	if !ok {
		return errors.New("a tap on the field does not begin the typing")
	}
	answers["focus_ms"] = ms(e.time().Sub(at))
	if e, ok = v.waits(at, "keyboard"); !ok {
		return errors.New("no keyboard")
	}
	answers["keyboard_ms"], answers["keyboard_height"] = ms(e.time().Sub(at)), e.V
	return nil
}

// enter gives one text after the other to the app and compares what it has then in its field. A text
// that does not arrive at all ends it: more of them would only show the same.
func (v *visitor) enter(answers map[string]any, texts ...string) (wrong error) {
	for _, text := range texts {
		var before, all string
		v.last("text", &before)
		at := v.send(`{"t":"text","text":%s}`, quote(text))
		took := time.Duration(0)
		looked := false
		for end := at.Add(20 * time.Second); time.Now().Before(end) && all != before+text; time.Sleep(20 * time.Millisecond) {
			if list := v.events(at, "text"); len(list) > 0 {
				_ = json.Unmarshal(list[len(list)-1].V, &all)
				took = list[len(list)-1].time().Sub(at)
			}
			if !looked && time.Since(at) > 5*time.Second {
				looked = true
				v.look("text")
			}
		}
		arrived := strings.TrimPrefix(all, before)
		answers[strings.TrimSpace(text)] = map[string]any{"right": arrived == text, "ms": ms(took)}
		if arrived != text {
			wrong = errors.Join(wrong, fmt.Errorf("%q arrived as %q", text, arrived))
		}
		if arrived == "" {
			return wrong
		}
	}
	return wrong
}

// slowly is a word of somebody who types: each letter for itself, and they have to stay in their order.
func (v *visitor) slowly(answers map[string]any, between time.Duration, words ...string) (wrong error) {
	for _, word := range words {
		var before, all string
		v.last("text", &before)
		at := time.Now()
		for _, r := range word {
			v.send(`{"t":"text","text":%s}`, quote(string(r)))
			time.Sleep(between)
		}
		ok := false
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && !ok; time.Sleep(20 * time.Millisecond) {
			v.last("text", &all)
			ok = all == before+word
		}
		answers["letter by letter: "+strings.TrimSpace(word)] = map[string]any{"right": ok, "ms": ms(time.Since(at))}
		if !ok {
			wrong = errors.Join(wrong, fmt.Errorf("letter by letter: %q arrived as %q", word, strings.TrimPrefix(all, before)))
		}
	}
	return wrong
}

// glass notes how high the keyboard of glass is after something. A phone with a keyboard at a cable takes it away while somebody
// types on that, so this is no fault. What is typed has to be right with it and without it.
func (v *visitor) glass(answers map[string]any, after string) {
	time.Sleep(700 * time.Millisecond) // it moves
	var height float64
	v.last("keyboard", &height)
	answers["glass after "+after] = height
}

// press sends a key and what is typed after it. The first thing that the app hears then has to be right.
func (v *visitor) press(key, text, what, want string) error {
	at := v.send(`{"t":"key","key":%q}`, key)
	if text != "" {
		v.send(`{"t":"text","text":%s}`, quote(text))
	}
	if e, heard := v.waits(at, what); !heard || !strings.HasSuffix(string(e.V), want) {
		return fmt.Errorf("the key %q does not do what it should: %q", key, e.V)
	}
	return nil
}

func (v *visitor) keys() (any, error) {
	answers := map[string]any{}
	if err := v.begin(answers); err != nil {
		return answers, err
	}
	v.glass(answers, "a tap")
	v.shot("keyboard")
	err := v.enter(answers, "Hello iPhone 17", " a-b_c@d.e, f! g? (h) #1", " THE quick brown fox 0123456789")
	if err == nil {
		err = v.slowly(answers, 90*time.Millisecond, " one at a time")
	}
	if err != nil {
		return answers, err
	}
	v.glass(answers, "letters")
	v.shot("typed")
	for _, k := range []struct{ key, text, what, want string }{
		{"delete", "", "text", ` tim"`},
		{"arrow-left", "X", "text", ` tiXm"`},
		{"arrow-right", "Y", "text", ` tiXmY"`},
		{"enter", "", "enter", "true"},
	} {
		if err := v.press(k.key, k.text, k.what, k.want); err != nil {
			return answers, err
		}
		v.glass(answers, k.key)
	}
	err = v.enter(answers, " and on")
	v.glass(answers, "letters again")
	var place [2]float64
	v.last("field", &place)
	v.tap(place[0], place[1])
	v.glass(answers, "another tap")
	return answers, err
}

// busy: all processors have something else to do, as in the minute after a start. Somebody types on, quickly, and corrects
// himself. Nothing may overtake.
func (v *visitor) busy() (any, error) {
	answers := map[string]any{}
	if err := v.begin(answers); err != nil {
		return answers, err
	}
	ctx, stop := context.WithCancel(context.Background())
	var all sync.WaitGroup
	for range 2 * runtime.NumCPU() {
		all.Go(func() { _ = exec.CommandContext(ctx, "yes").Run() }) // its output goes nowhere
	}
	defer func() { stop(); all.Wait() }()
	want, got := "", ""
	at := time.Now()
	for range 4 {
		for _, r := range "zwölf Straßen, -- it's 你好🙂 " {
			v.send(`{"t":"text","text":%s}`, quote(string(r)))
			want += string(r)
			if r == 'ö' || r == 's' {
				time.Sleep(25 * time.Millisecond) // what waits is joined, and then nothing could change places
				v.send(`{"t":"text","text":"x"}`)
				v.send(`{"t":"key","key":"delete"}`)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && got != want; time.Sleep(20 * time.Millisecond) {
		v.last("text", &got)
	}
	answers["letters"], answers["ms"] = utf8.RuneCountInString(want), ms(time.Since(at))
	if got != want {
		return answers, fmt.Errorf("%q arrived as %q", want, got)
	}
	// A long text at once, and something behind it. Once, whole, and in this order.
	long := ""
	for n := range 40 {
		long += fmt.Sprintf("%03dß ", n)
	}
	at = time.Now()
	v.send(`{"t":"text","text":%s}`, quote(long))
	v.send(`{"t":"key","key":"delete"}`)
	v.send(`{"t":"text","text":"."}`)
	want += strings.TrimSuffix(long, " ") + "."
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end) && got != want; time.Sleep(20 * time.Millisecond) {
		v.last("text", &got)
	}
	answers["200_letters_ms"] = ms(time.Since(at))
	v.verdict(got == want, "a text of 200 letters on a busy machine: %.0f ms", ms(time.Since(at)))
	if got != want {
		return answers, fmt.Errorf("%q arrived as %q", want, got)
	}
	return answers, nil
}

// web: a page of the web in the app, with letters and keys.
func (v *visitor) web() (any, error) {
	answers := map[string]any{}
	at := v.tap(0.95, 0.95)
	e, ok := v.waits(at, "web")
	if !ok {
		return answers, errors.New("the page does not open")
	}
	var place [2]float64
	_ = json.Unmarshal(e.V, &place)
	time.Sleep(500 * time.Millisecond) // it is loaded, and now it is drawn
	at = v.tap(place[0], place[1])
	if _, ok := v.waits(at, "web_focus"); !ok {
		return answers, errors.New("a tap on its field does not begin the typing")
	}
	time.Sleep(time.Second)
	v.send(`{"t":"text","text":%s}`, quote(`Grüße "1" -- Aa`))
	for _, r := range " straße 你好🙂x" {
		v.send(`{"t":"text","text":%s}`, quote(string(r)))
		time.Sleep(60 * time.Millisecond)
	}
	v.send(`{"t":"key","key":"delete"}`)
	v.send(`{"t":"key","key":"enter"}`)
	v.send(`{"t":"text","text":"!"}`)
	want, got := "Grüße \"1\" -- Aa straße 你好🙂\n!", ""
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && got != want; time.Sleep(20 * time.Millisecond) {
		v.last("web_text", &got)
	}
	var keys []string
	for _, e := range v.events(at, "web_key") {
		keys = append(keys, string(e.V))
	}
	answers["the_page_heard_the_keys"] = strings.Join(keys, " ")
	v.glass(answers, "letters")
	v.shot("web")
	if got != want {
		return answers, fmt.Errorf("%q arrived as %q", want, got)
	}
	return answers, nil
}

// ownApp goes through the app of this repository (mobile/ios) as a visitor who does not sign in: past the page to sign in, to a
// field for text, back with a finger from the edge, to the settings and over a link out of the app. It says nothing itself, so
// the pictures have to be looked at.
func (v *visitor) ownApp() (any, error) {
	answers := map[string]any{}
	step := func(name string, do func()) (changed bool) {
		at := time.Now()
		do()
		changed = v.until(5*time.Second, func() bool { return v.first(at, func(picture) bool { return true }) != nil })
		time.Sleep(2500 * time.Millisecond)
		v.shot(name)
		return changed
	}
	var wrong error
	step("0-begin", func() { time.Sleep(6 * time.Second) })
	for _, tap := range []struct {
		name string
		x, y float64
	}{{"1-skip", 0.92, 0.096}, {"2-skip-for-now", 0.5, 0.914}, {"3-continue", 0.5, 0.912}, {"4-region", 0.5, 0.675}} {
		// A card stands above the region while no home is online.
		if tap.name == "4-region" && !v.orange("3-continue", 0.449) {
			tap.y = 0.5
		}
		if !step(tap.name, func() { v.tap(tap.x, tap.y) }) {
			wrong = errors.Join(wrong, fmt.Errorf("after the tap %q nothing changes", tap.name))
		}
	}
	from := time.Now()
	for range 3 {
		v.swipe(0.5, 0.8, 0.5, 0.35, 0)
		v.swipe(0.5, 0.35, 0.5, 0.8, 0)
	}
	answers["a list that he moves"] = v.flow(from, time.Now())
	v.shot("4-region-moved")
	if !step("5-search", func() { v.tap(0.5, 0.148) }) {
		wrong = errors.Join(wrong, errors.New("after the tap into the search nothing changes"))
	}
	step("6-typed", func() {
		for _, r := range "Straße 你好 Ab" {
			v.send(`{"t":"text","text":%s}`, quote(string(r)))
			time.Sleep(90 * time.Millisecond)
		}
	})
	step("7-deleted", func() {
		for range 6 {
			v.send(`{"t":"key","key":"delete"}`)
			time.Sleep(90 * time.Millisecond)
		}
	})
	back := step("8-back-from-the-edge", func() { v.swipe(0.002, 0.6, 0.85, 0.6, 0) })
	settings := step("9-settings", func() { v.tap(0.933, 0.1) })
	// Two links stand one below the other there, and this is where they meet.
	v.tap(0.4, 0.725)
	time.Sleep(1500 * time.Millisecond)
	v.shot("10-link-out")
	out := v.isSign("10-link-out")
	time.Sleep(5 * time.Second)
	v.shot("11-in-the-app-again")
	again := !v.isSign("11-in-the-app-again")
	v.verdict(back && settings && out && again, "our own app: back from the edge: %v, its settings: %v, a link leads to the sign: %v, and then to the app again: %v (LOOK: pictures own/*.png)", back, settings, out, again)
	if !back || !settings || !out || !again {
		wrong = errors.Join(wrong, errors.New("not all of the way through our own app"))
	}
	at := v.send(`{"t":"restart"}`)
	runs := v.until(40*time.Second, func() bool { return v.seen(at, "running")() })
	answers["start_again_ms"] = ms(time.Since(at))
	time.Sleep(3 * time.Second)
	v.shot("12-started-again")
	v.verdict(runs, "our own app starts again: %v, after %.1f s (picture own/12-started-again.png)", runs, answers["start_again_ms"].(float64)/1000)
	v.mu.Lock()
	defer v.mu.Unlock()
	answers["pictures"] = len(v.pictures)
	if s := v.state(); s != "running" {
		wrong = errors.Join(wrong, fmt.Errorf("at the end it is %q", s))
	}
	return answers, wrong
}

// orange: whether the line of that colour crosses the middle of a picture near this height.
func (v *visitor) orange(name string, y float64) bool {
	f, err := os.Open(filepath.Join(v.folder, name+".png"))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	picture, err := png.Decode(f)
	if err != nil {
		return false
	}
	size := picture.Bounds().Size()
	for at := int((y - 0.01) * float64(size.Y)); at < int((y+0.01)*float64(size.Y)); at++ {
		if r, g, b, _ := picture.At(size.X/2, at).RGBA(); r>>8 > 200 && g>>8 > 100 && g>>8 < 200 && b>>8 < 90 {
			return true
		}
	}
	return false
}

// letters without a key. The first text of an app that has just started is one of them.
func (v *visitor) letters() (any, error) {
	answers := map[string]any{}
	if err := v.begin(answers); err != nil {
		return answers, err
	}
	err := v.enter(answers, "Grüße aus Köln: Straße, Öl", ` "it's" -- 1`, " مرحبا بالعالم، كيف الحال؟", " 你好 🙂", " and keys again")
	if err == nil {
		err = errors.Join(v.slowly(answers, 90*time.Millisecond, " straße für zwölf", " déjà vu", " مرحبا بك", " 你好吗", " a🙂b", ` it's "so" --`),
			v.slowly(answers, 0, " Übergrößenträger"))
	}
	v.glass(answers, "letters")
	v.shot("letters")
	return answers, err
}

func quote(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func (v *visitor) twoFingers() (any, error) {
	v.still()
	at := v.touch("down", 0, 0.4, 0.42)
	time.Sleep(30 * time.Millisecond)
	v.touch("down", 1, 0.6, 0.42)
	for i := range 10 {
		time.Sleep(16 * time.Millisecond)
		d := 0.02 * float64(i+1)
		v.touch("move", 0, 0.4-d, 0.42)
		v.touch("move", 1, 0.6+d, 0.42)
	}
	time.Sleep(30 * time.Millisecond)
	v.touch("up", 0, 0.2, 0.42)
	v.touch("up", 1, 0.8, 0.42)
	time.Sleep(500 * time.Millisecond)
	most := [][2]float64{}
	for _, e := range slices.Concat(v.events(at, "down"), v.events(at, "move")) {
		var places [][2]float64
		_ = json.Unmarshal(e.V, &places)
		if len(places) >= len(most) {
			most = places
		}
	}
	answer := map[string]any{"at_the_end": most}
	if len(most) != 2 || math.Abs(most[0][0]-most[1][0]) < 0.5 {
		return answer, errors.New("two fingers do not arrive as two that move apart")
	}
	return answer, nil
}

// places taps at a few places and compares them with what the app has felt.
func (v *visitor) places() (float64, error) {
	worst := 0.0
	for _, p := range [][2]float64{{0.25, 0.45}, {0.7, 0.5}, {0.6, 0.9}} {
		at := v.tap(p[0], p[1])
		e, ok := v.hears(at, "down", 2*time.Second)
		var got [][2]float64
		if ok {
			_ = json.Unmarshal(e.V, &got)
		}
		if len(got) != 1 {
			return worst, fmt.Errorf("the touch at %v did not arrive", p)
		}
		worst = max(worst, math.Abs(got[0][0]-p[0]), math.Abs(got[0][1]-p[1]))
	}
	if worst > 0.02 {
		return worst, fmt.Errorf("a touch is %.0f %% beside its place", worst*100)
	}
	return worst, nil
}

func (v *visitor) turns() (any, error) {
	answers := map[string]any{}
	var wrong error
	for _, to := range []string{"landscape", "portrait"} {
		width := 1744.0
		if to == "portrait" {
			width = 800
		}
		at := v.send(`{"t":"rotate","to":%q}`, to)
		if !v.until(5*time.Second, func() bool {
			return v.hello(at, width, "avc1.") && v.first(at, func(p picture) bool { return p.key }) != nil
		}) {
			wrong = errors.Join(wrong, fmt.Errorf("%s: no hello with the new size and no key frame", to))
		}
		e, ok := v.hears(at, "size", 5*time.Second)
		if !ok {
			wrong = errors.Join(wrong, fmt.Errorf("%s: the app was not turned", to))
		}
		time.Sleep(1500 * time.Millisecond)
		beside, err := v.places()
		if err != nil {
			wrong = errors.Join(wrong, fmt.Errorf("%s: %w", to, err))
		}
		answers[to] = map[string]any{"app_ms": ms(e.time().Sub(at)), "size_of_the_app": e.V, "beside": beside}
		v.shot(to)
	}
	return answers, wrong
}

// shot asks Apple for a picture, to be compared with the film by eye.
func (v *visitor) shot(name string) {
	_ = exec.Command("xcrun", "simctl", "io", "booted", "screenshot", filepath.Join(v.folder, name+".png")).Run()
}

// scroll makes the page of the probe move by itself.
func (v *visitor) scroll() error {
	at := v.tap(0.05, 0.95)
	if _, ok := v.waits(at, "fps"); !ok {
		return errors.New("the page does not move")
	}
	return nil
}

func (v *visitor) moving() (any, error) {
	if err := v.scroll(); err != nil {
		return nil, err
	}
	time.Sleep(time.Second)
	from := time.Now()
	time.Sleep(10 * time.Second)
	answer := v.flow(from, time.Now())
	if n := answer["a_second"].(float64); n < 28 {
		return answer, fmt.Errorf("only %.1f pictures a second", n)
	}
	return answer, nil
}

// flow says how the pictures came between two moments.
func (v *visitor) flow(from, to time.Time) map[string]any {
	v.mu.Lock()
	defer v.mu.Unlock()
	var gaps, late []float64
	var before *picture
	n, bytes, keys := 0, 0, 0
	begin := v.pictures[0].at.Add(-time.Duration(v.pictures[0].micros) * time.Microsecond)
	for i := range v.pictures {
		p := &v.pictures[i]
		if p.at.Before(from) || p.at.After(to) {
			continue
		}
		if before != nil {
			gaps = append(gaps, ms(p.at.Sub(before.at)))
		}
		if p.key {
			keys++
		}
		late = append(late, ms(p.at.Sub(begin.Add(time.Duration(p.micros)*time.Microsecond))))
		before = p
		n++
		bytes += p.size
	}
	long := to.Sub(from).Seconds()
	return map[string]any{"a_second": math.Round(float64(n)/long*10) / 10, "kbit_a_second": int(float64(bytes) * 8 / 1000 / long), "key_frames": keys,
		"gap_ms": of(gaps), "older_than_the_first_was_ms": of(late)}
}

// slow: the visitor takes nothing for three seconds while the page moves. After that he must not see
// the past, but a key frame and what is now.
func (v *visitor) slow() (any, error) {
	if err := v.scroll(); err != nil {
		return nil, err
	}
	stop := func(pause bool) { v.mu.Lock(); v.pause = pause; v.mu.Unlock() }
	stop(true)
	time.Sleep(3 * time.Second)
	at := time.Now()
	stop(false)
	time.Sleep(2 * time.Second)
	v.mu.Lock()
	key := v.first(at, func(p picture) bool { return p.key })
	old := 0
	for _, p := range v.pictures {
		if p.at.After(at) && (key == nil || p.at.Before(key.at)) {
			old++ // they waited on their way, where nobody can drop them
		}
	}
	v.mu.Unlock()
	answer := v.flow(at.Add(time.Second), time.Now())
	if key == nil {
		return answer, errors.New("no key frame after a visitor who was slow")
	}
	answer["key_frame_after_ms"], answer["old_pictures_before_it"] = ms(key.at.Sub(at)), old
	if late := answer["older_than_the_first_was_ms"].(spread); late.P50 > 300 {
		return answer, errors.New("the visitor stays behind")
	}
	return answer, nil
}

func (v *visitor) jpeg() (any, error) {
	if err := v.scroll(); err != nil {
		return nil, err
	}
	at := v.send(`{"t":"codec","want":"jpeg"}`)
	if !v.until(3*time.Second, func() bool {
		return slices.ContainsFunc(v.messages, func(s said) bool { return s.at.After(at) && s.m["codec"] == "jpeg" })
	}) {
		return nil, errors.New("no hello with jpeg")
	}
	time.Sleep(300 * time.Millisecond)
	from := time.Now()
	time.Sleep(4 * time.Second)
	answer := v.flow(from, time.Now())
	at = v.send(`{"t":"codec","want":"h264"}`)
	if !v.until(3*time.Second, func() bool {
		return v.hello(at, 800, "avc1.") && v.first(at, func(p picture) bool { return p.key && p.kind == wire.H264 }) != nil
	}) {
		return answer, errors.New("no way back to H.264")
	}
	if n := answer["kbit_a_second"].(int); n > 2<<20*8/1000 || answer["a_second"].(float64) < 5 {
		return answer, errors.New("too many bytes for the relay, or too few pictures")
	}
	return answer, nil
}

func (v *visitor) again() (any, error) {
	at := time.Now()
	if err := v.fresh(); err != nil {
		return nil, err
	}
	took := ms(time.Since(at))
	_, err := v.places()
	return map[string]any{"start_again_ms": took}, err
}

func (v *visitor) appEnds() (any, error) {
	at := time.Now()
	if err := exec.Command("xcrun", "simctl", "terminate", "booted", probeID).Run(); err != nil {
		return nil, err
	}
	if !v.until(5*time.Second, func() bool { return v.state() == "app_stopped" }) {
		return nil, errors.New("the visitor does not hear that the app has ended")
	}
	took := ms(time.Since(at))
	// The home screen is there now, and it is not for him.
	time.Sleep(time.Second)
	v.shot("ended")
	from := time.Now()
	v.tap(dockSafari[0], dockSafari[1])
	time.Sleep(2 * time.Second)
	v.mu.Lock()
	moved := v.first(from, func(picture) bool { return true }) != nil
	v.mu.Unlock()
	v.shot("ended-and-touched")
	v.verdict(!moved, "the app has ended, and he touches the dock: nothing moves (pictures ended.png, ended-and-touched.png)")
	v.send(`{"t":"restart"}`)
	if !v.until(time.Minute, func() bool { return v.state() == "running" }) {
		return nil, errors.New("the app does not start again")
	}
	if moved {
		return nil, errors.New("he touched the home screen")
	}
	return map[string]any{"heard_after_ms": took}, nil
}

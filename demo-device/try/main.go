// try <app.zip of the probe> <folder for the results> <command of the device...>
//
// Stands for the relay and for a visitor, on the same Mac as the device, and measures what the
// visitor would see: how long the start takes, how long a touch takes until the picture has changed,
// how many pictures a second come, whether text arrives and whether a touch hits its place after a
// turn. The app is the small one in probe/, which writes down what has arrived in it. Everything is
// in results.json; the exit code is 1 when something did not do what it should. With TRY=start it ends
// when the visitor has the phone.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"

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
	folder string
	from   time.Time
	conns  chan *websocket.Conn
	conn   *websocket.Conn
	film   *os.File
	heard  string // the file of the probe

	mu       sync.Mutex
	pictures []picture
	messages []said
	pause    bool

	results map[string]any
	wrong   []string
}

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: try <app.zip> <folder for the results> <command of the device...>")
		os.Exit(2)
	}
	v := &visitor{folder: os.Args[2], from: time.Now(), conns: make(chan *websocket.Conn, 1), results: map[string]any{}}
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
		_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	device.Env = append(os.Environ(), "DEMO_ID=try", "DEMO_URL=ws://"+l.Addr().String()+"/device", "DEMO_DEVICE_KEY="+key, "DEMO_APP="+app, "DEMO_SECONDS=1500")
	device.Stdout, device.Stderr = os.Stderr, os.Stderr
	v.from = time.Now()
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
	parts := []part{
		{"touch", v.touches}, {"text", v.texts}, {"two_fingers", v.twoFingers}, {"turn", v.turns}, {"moving", v.moving},
		{"slow_visitor", v.slow}, {"jpeg", v.jpeg}, {"home_and_again", v.again}, {"app_ends", v.appEnds},
	}
	if os.Getenv("TRY") == "start" {
		parts = []part{{"touch", v.touches}}
	}
	for _, part := range parts {
		from := time.Now()
		answer, err := part.do()
		if err != nil {
			v.wrong = append(v.wrong, part.name+": "+err.Error())
		}
		v.results[part.name] = answer
		raw, _ := json.Marshal(answer)
		fmt.Fprintf(os.Stderr, "try: %s, %.0f s: %s\n", part.name, time.Since(from).Seconds(), raw)
		v.save()
	}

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
			return
		}
		at := time.Now()
		v.mu.Lock()
		if kind == websocket.MessageBinary && len(raw) > 16 {
			v.pictures = append(v.pictures, picture{at, raw[0], raw[1] == 1, binary.BigEndian.Uint64(raw[8:]), len(raw) - 16})
			if raw[0] == wire.H264 {
				_, _ = v.film.Write(raw[16:])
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
	return v.send(`{"t":"touch","phase":%q,"x":%.5f,"y":%.5f,"id":%d}`, phase, x, y, id)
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
			times[name] = math.Round(s.at.Sub(v.from).Seconds()*10) / 10
		}
	}
	times["picture"] = math.Round(v.pictures[0].at.Sub(v.from).Seconds()*10) / 10
	if !v.pictures[0].key {
		v.wrong = append(v.wrong, "the first picture is no key frame")
	}
	v.mu.Unlock()
	v.results["start_seconds"] = times
	if err := v.find(); err != nil {
		v.wrong = append(v.wrong, "the probe is not in the phone: "+err.Error())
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
	const tries = 40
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

func (v *visitor) texts() (any, error) {
	var place [2]float64
	v.last("field", &place)
	at := v.tap(place[0], place[1])
	if _, ok := v.hears(at, "focus", 5*time.Second); !ok {
		return nil, errors.New("a tap on the field does not begin the typing")
	}
	answers := map[string]any{}
	if e, ok := v.hears(at, "keyboard", 5*time.Second); ok {
		answers["height_of_the_keyboard"] = e.V
	}
	time.Sleep(time.Second)
	var wrong error
	have := 0
	for _, text := range []string{"Hello iPhone 17", ` a-b_c@d.e, f! g? (h) "i" #1`, " Grüße aus Köln: Straße, Öl", " مرحبا بالعالم، كيف الحال؟", " 你好 🙂", " and keys again"} {
		at := v.send(`{"t":"text","text":%s}`, quote(text))
		arrived := ""
		took := time.Duration(0)
		for end := time.Now().Add(8 * time.Second); time.Now().Before(end) && arrived != text; time.Sleep(20 * time.Millisecond) {
			if list := v.events(at, "text"); len(list) > 0 {
				var all string
				_ = json.Unmarshal(list[len(list)-1].V, &all)
				arrived = string([]rune(all)[min(have, len([]rune(all))):])
				took = list[len(list)-1].time().Sub(at)
			}
		}
		answers[strings.TrimSpace(text)] = map[string]any{"right": arrived == text, "ms": ms(took)}
		if arrived != text {
			wrong = errors.Join(wrong, fmt.Errorf("%q arrived as %q", text, arrived))
		}
		have += len([]rune(arrived))
	}
	// Many short ones, as from somebody who types: they have to stay in their order.
	at = time.Now()
	word := " straße für zwölf"
	for _, r := range word {
		v.send(`{"t":"text","text":%s}`, quote(string(r)))
		time.Sleep(90 * time.Millisecond)
	}
	ok := false
	var all string
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && !ok; time.Sleep(50 * time.Millisecond) {
		v.last("text", &all)
		ok = strings.HasSuffix(all, word)
	}
	answers["letter_by_letter"] = map[string]any{"right": ok, "ms": ms(time.Since(at))}
	if !ok {
		wrong = errors.Join(wrong, fmt.Errorf("letter by letter: %q", all))
	}
	// Delete, one letter.
	at = v.send(`{"t":"key","key":"delete"}`)
	if e, heard := v.hears(at, "text", 2*time.Second); !heard || strings.HasSuffix(string(e.V), `f"`) {
		wrong = errors.Join(wrong, errors.New("delete does not delete"))
	}
	return answers, wrong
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

func (v *visitor) moving() (any, error) {
	// All that is in the field goes: Cmd+A does not exist in the contract, so letter by letter.
	var all string
	v.last("text", &all)
	for range []rune(all) {
		v.send(`{"t":"key","key":"delete"}`)
		time.Sleep(5 * time.Millisecond)
	}
	var place [2]float64
	v.last("field", &place)
	v.tap(place[0], place[1])
	time.Sleep(500 * time.Millisecond)
	at := v.send(`{"t":"text","text":"moving"}`)
	if _, ok := v.hears(at, "fps", 5*time.Second); !ok {
		return nil, errors.New("the page does not move")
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
	stop := func(pause bool) { v.mu.Lock(); v.pause = pause; v.mu.Unlock() }
	stop(true)
	time.Sleep(3 * time.Second)
	at := time.Now()
	stop(false)
	time.Sleep(2 * time.Second)
	v.mu.Lock()
	key := v.first(at, func(p picture) bool { return p.key })
	v.mu.Unlock()
	answer := v.flow(at.Add(time.Second), time.Now())
	if key == nil {
		return answer, errors.New("no key frame after a visitor who was slow")
	}
	answer["key_frame_after_ms"] = ms(key.at.Sub(at))
	if late := answer["older_than_the_first_was_ms"].(spread); late.P50 > 300 {
		return answer, errors.New("the visitor stays behind")
	}
	return answer, nil
}

func (v *visitor) jpeg() (any, error) {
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
	at := v.send(`{"t":"button","name":"home"}`)
	time.Sleep(2 * time.Second)
	v.shot("home")
	v.mu.Lock()
	changed := v.first(at, func(picture) bool { return true }) != nil
	v.mu.Unlock()
	at = v.send(`{"t":"restart"}`)
	seen := func(state string) func() bool {
		return func() bool {
			return slices.ContainsFunc(v.messages, func(s said) bool { return s.at.After(at) && s.m["state"] == state })
		}
	}
	if !v.until(5*time.Second, seen("launching")) || !v.until(time.Minute, seen("running")) {
		return nil, errors.New("the app does not start again")
	}
	took := ms(time.Since(at))
	// A new start of the probe begins a new file, perhaps at a new place.
	time.Sleep(2 * time.Second)
	if err := v.find(); err != nil {
		return nil, err
	}
	_, err := v.places()
	if !changed {
		err = errors.Join(err, errors.New("home changes nothing"))
	}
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
	v.send(`{"t":"restart"}`)
	if !v.until(time.Minute, func() bool { return v.state() == "running" }) {
		return nil, errors.New("the app does not start again")
	}
	return map[string]any{"heard_after_ms": took}, nil
}

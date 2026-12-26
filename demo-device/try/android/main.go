//go:build linux

// try <probe.apk> <folder for the results> <command of the device...>
//
// Stands for the relay and for a visitor, on the same machine as the device, and measures what the visitor would see. The app is the
// small one in probe/, which writes down what has arrived in it. Everything is in results.json; pictures and films lie beside it. A line
// that begins with WRONG is something that did not do what it should, and then the exit code is 1.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/film"
	relay "github.com/iogrid/iogrid/demo-device/internal/line/madeup"
	browser "github.com/iogrid/iogrid/demo-device/internal/visitor"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

const probe = "org.iogrid.probe"

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: try <probe.apk> <folder> <command...>")
		os.Exit(2)
	}
	v := &visitor{folder: os.Args[2], results: map[string]any{}, conns: make(chan *websocket.Conn, 4), linked: map[int]string{}}
	err := v.run(os.Args[1], os.Args[3:])
	if err != nil {
		v.verdict(false, "%v", err)
	}
	v.results["wrong"] = v.wrong
	raw, _ := json.MarshalIndent(v.results, "", "  ")
	if err := os.WriteFile(filepath.Join(v.folder, "results.json"), raw, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	if len(v.wrong) > 0 {
		os.Exit(1)
	}
}

type picture struct {
	at        time.Time
	kind      byte
	key       bool
	size      int
	whichForm int
}

type visitor struct {
	folder  string
	results map[string]any
	wrong   []string
	conns   chan *websocket.Conn
	conn    *websocket.Conn
	from    time.Time

	mu       sync.Mutex
	pictures []picture
	last     []byte // the last JPEG
	hello    map[string]any
	forms    int
	states   []string
	changed  []time.Time // when each state came
	film     *film.Writer
	lost     error
	him      *browser.Visitor // when he tries the direct way
	outer    int              // how many addresses of the open internet the machine has named to him
	refused  error            // what he cannot take
	linked   map[int]string   // what became of his links
}

func (v *visitor) verdict(right bool, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if right {
		fmt.Println("right:", line)
		return
	}
	fmt.Println("WRONG:", line)
	v.wrong = append(v.wrong, line)
}

func (v *visitor) measured(name string, value any) {
	fmt.Printf("measured: %s: %v\n", name, value)
	v.results[name] = value
}

func (v *visitor) run(app string, command []string) error {
	const key = "key-of-the-trial"
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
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
	device.Stdout, device.Stderr = os.Stdout, os.Stdout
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
		return fmt.Errorf("the device has ended before it connected: %v", err)
	case <-time.After(20 * time.Second):
		return errors.New("the device does not connect")
	}
	go v.read()
	go relay.Asks(v.conn)
	v.send(`{"t":"viewer","joined":true}`) // what it does not know it leaves alone

	there := make(chan bool, 1)
	go func() {
		there <- v.until(10*time.Minute, func() bool { return len(v.pictures) > 0 && v.state() == "running" })
	}()
	select {
	case ok := <-there:
		if !ok {
			return errors.New("no phone after ten minutes")
		}
	case err := <-ended:
		return fmt.Errorf("the device has ended before the phone was there: %v", err)
	}
	v.start()
	only := strings.Fields(os.Getenv("PARTS"))
	for _, part := range []struct {
		name string
		do   func() error
	}{{"fingers", v.fingers}, {"moving", v.moving}, {"the direct way", v.direct}, {"keyboard", v.keyboard}, {"the glass", v.glass}, {"ways out", v.waysOut}, {"places", v.places},
		{"turns", v.turns}, {"a page", v.web}, {"link", v.link}, {"the end of the app", v.crash}} {
		if len(only) > 0 && !slices.Contains(only, part.name) {
			continue
		}
		fmt.Printf("--- %s, second %.0f\n", part.name, time.Since(v.from).Seconds())
		if err := part.do(); err != nil {
			v.verdict(false, "%s: %v", part.name, err)
			v.shot("wrong-" + strings.ReplaceAll(part.name, " ", "-"))
		}
		v.mu.Lock()
		lost := v.lost
		v.mu.Unlock()
		if lost != nil {
			return fmt.Errorf("the connection is gone after %s, and the rest was not tried: %w", part.name, lost)
		}
		_, _ = shell("am force-stop " + probe) // the device says app_stopped, and starts it again when asked
		v.send(`{"t":"restart"}`)
		if !v.until(20*time.Second, func() bool { return v.state() == "running" }) {
			v.verdict(false, "the app does not start again after %s", part.name)
		}
		time.Sleep(time.Second)
	}

	from := time.Now()
	_ = v.conn.Close(websocket.StatusNormalClosure, "")
	select {
	case err := <-ended:
		v.measured("end_ms", ms(time.Since(from)))
		v.verdict(err == nil, "the device ends when the demo is over: %v", err)
	case <-time.After(30 * time.Second):
		return errors.New("the device does not end when the demo is over")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.film != nil {
		_ = v.film.Close(time.Since(v.from))
	}
	left, _ := exec.Command("docker", "ps", "--all", "--quiet", "--filter", "name=iogrid-phone").Output()
	v.verdict(len(bytes.TrimSpace(left)) == 0, "no phone is left")
	return nil
}

func ms(d time.Duration) float64 { return math.Round(float64(d.Microseconds())/100) / 10 }

func (v *visitor) state() string {
	if len(v.states) == 0 {
		return ""
	}
	return v.states[len(v.states)-1]
}

func (v *visitor) read() {
	for {
		kind, raw, err := v.conn.Read(context.Background())
		at := time.Now()
		v.mu.Lock()
		if err != nil {
			v.lost = err
			v.mu.Unlock()
			return
		}
		if kind == websocket.MessageBinary && len(raw) > 16 {
			v.pictures = append(v.pictures, picture{at, raw[0], raw[1] == 1, len(raw) - 16, v.forms})
			if raw[0] == wire.JPEG {
				v.last = raw[16:]
			} else if v.film != nil {
				if err := v.film.Add(raw[16:], raw[1] == 1, time.Duration(binary.BigEndian.Uint64(raw[8:]))*time.Microsecond); err != nil {
					fmt.Println("the film:", err)
				}
			}
		} else {
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			if v.him != nil {
				v.refused = errors.Join(v.refused, v.him.Take(raw))
			}
			switch m["t"] {
			case "candidate":
				text, _ := m["ip"].(string)
				if ip, err := netip.ParseAddr(text); err == nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
					v.outer++
				}
			case "link":
				id, _ := m["id"].(float64)
				v.linked[int(id)], _ = m["is"].(string)
			case "state":
				state, _ := m["state"].(string)
				v.states, v.changed = append(v.states, state), append(v.changed, at)
				fmt.Printf("state: %s, second %.1f\n", state, at.Sub(v.from).Seconds())
			case "hello":
				v.hello = m
				v.forms++
				fmt.Printf("hello: %s\n", raw)
				if v.film != nil {
					_ = v.film.Close(at.Sub(v.from))
					v.film = nil
				}
				wide, _ := m["width"].(float64)
				high, _ := m["height"].(float64)
				if m["codec"] != "jpeg" {
					v.film, _ = film.Create(filepath.Join(v.folder, fmt.Sprintf("visitor-%02d.mp4", v.forms)), int(wide), int(high))
				}
			}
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

func (v *visitor) send(format string, args ...any) time.Time {
	at := time.Now()
	if err := v.conn.Write(context.Background(), websocket.MessageText, fmt.Appendf(nil, format, args...)); err != nil {
		fmt.Println("send:", err)
	}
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

func (v *visitor) swipe(x, y, toX, toY float64) {
	v.touch("down", 0, x, y)
	const steps = 15
	for i := range steps {
		time.Sleep(16 * time.Millisecond)
		part := float64(i+1) / steps
		v.touch("move", 0, x+(toX-x)*part, y+(toY-y)*part)
	}
	v.touch("up", 0, toX, toY)
}

// codec asks for the other kind of pictures and waits for the first one. In JPEG this program can see what is on them.
func (v *visitor) codec(want string) error {
	kind := byte(wire.H264)
	if want == "jpeg" {
		kind = wire.JPEG
	}
	v.mu.Lock()
	n := len(v.pictures)
	v.mu.Unlock()
	v.send(`{"t":"codec","want":%q}`, want)
	if !v.until(5*time.Second, func() bool {
		return slices.ContainsFunc(v.pictures[n:], func(p picture) bool { return p.kind == kind })
	}) {
		return fmt.Errorf("no pictures in %s", want)
	}
	return nil
}

func (v *visitor) colour(x, y float64) string {
	v.mu.Lock()
	raw := v.last
	v.mu.Unlock()
	p, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return "no picture"
	}
	return colour(p, x, y)
}

func colour(p image.Image, x, y float64) string {
	size := p.Bounds().Size()
	r, g, b, _ := p.At(int(x*float64(size.X)), int(y*float64(size.Y))).RGBA()
	switch r, g, b := r>>8, g>>8, b>>8; {
	case r > 230 && g > 230 && b > 230:
		return "white"
	case r < 40 && g > 135 && g < 185 && b > 40 && b < 105:
		return "green"
	case r > 160 && g < 80 && b < 80:
		return "red"
	default:
		return fmt.Sprintf("%d %d %d", r, g, b)
	}
}

func (v *visitor) becomes(want string, x, y float64, most time.Duration) bool {
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if v.colour(x, y) == want {
			return true
		}
	}
	return false
}

// quiet waits until nothing moves on the glass.
func (v *visitor) quiet() {
	v.until(5*time.Second, func() bool {
		return len(v.pictures) > 0 && time.Since(v.pictures[len(v.pictures)-1].at) > 900*time.Millisecond
	})
}

func program(most time.Duration, name string, args ...string) (string, error) {
	ctx, stop := context.WithTimeout(context.Background(), most)
	defer stop()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w: %.300s", name, err, out)
	}
	return string(out), nil
}

func shell(line string) (string, error) {
	return program(20*time.Second, "adb", "-s", "127.0.0.1:5555", "shell", line)
}

// asks lets the probe do something.
func asks(way string, more ...string) error {
	line := "am start -n " + probe + "/.Main --es way " + way
	for i := 0; i+1 < len(more); i += 2 {
		line += " --es " + more[i] + " " + more[i+1]
	}
	said, err := shell(line)
	if strings.Contains(said, "Error") {
		return fmt.Errorf("am start: %.300s", said)
	}
	return err
}

type event struct {
	at   time.Time
	what string
	more string
}

func events(after time.Time) (list []event) {
	said, err := program(10*time.Second, "adb", "-s", "127.0.0.1:5555", "logcat", "-d", "-v", "raw", "-s", "PROBE:I")
	if err != nil {
		fmt.Println("the log of the probe:", err)
	}
	for line := range strings.Lines(said) {
		when, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		number, err := strconv.ParseInt(when, 10, 64)
		if at := time.UnixMilli(number); err == nil && !at.Before(after.Truncate(time.Millisecond)) {
			what, more, _ := strings.Cut(rest, " ")
			list = append(list, event{at, what, more})
		}
	}
	return list
}

// hears waits until the probe has said such a thing.
func hears(after time.Time, most time.Duration, ok func(event) bool) (event, bool) {
	for end := time.Now().Add(most); ; time.Sleep(30 * time.Millisecond) {
		list := events(after)
		if i := slices.IndexFunc(list, ok); i >= 0 {
			return list[i], true
		}
		if time.Now().After(end) {
			return event{}, false
		}
	}
}

func is(what string) func(event) bool { return func(e event) bool { return e.what == what } }

// shot keeps what is on the glass now, from Android itself.
func (v *visitor) shot(name string) {
	ctx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()
	raw, err := exec.CommandContext(ctx, "adb", "-s", "127.0.0.1:5555", "exec-out", "screencap", "-p").Output()
	if err != nil || len(raw) < 100 {
		fmt.Println("no picture", name, err)
		return
	}
	_ = os.WriteFile(filepath.Join(v.folder, name+".png"), raw, 0o644)
}

func (v *visitor) start() {
	v.mu.Lock()
	first := v.pictures[0].at
	states := map[string]float64{}
	for i, state := range v.states {
		if _, ok := states[state]; !ok {
			states[state] = ms(v.changed[i].Sub(v.from)) / 1000
		}
	}
	hello := v.hello
	v.mu.Unlock()
	v.measured("seconds_to_each_state", states)
	v.measured("seconds_to_the_first_picture", ms(first.Sub(v.from))/1000)
	v.verdict(hello["platform"] == "android" && hello["codec"] != "jpeg", "the phone says that it is an Android one, in H.264: %v", hello)
	v.quiet()
	v.shot("app")
}

// number gives the middle and the slowest of many.
func number(list []float64) map[string]float64 {
	if len(list) == 0 {
		return nil
	}
	slices.Sort(list)
	return map[string]float64{"n": float64(len(list)), "middle": list[len(list)/2], "slowest": list[len(list)-1]}
}

// fingers: each touch arrives at its place, and the visitor sees what it does.
func (v *visitor) fingers() error {
	var toApp, toGlass, off []float64
	for i := range 20 {
		v.quiet()
		x, y := 0.2+0.03*float64(i), 0.4+0.02*float64(i)
		at := v.touch("down", 0, x, y)
		seen := v.until(5*time.Second, func() bool { return v.pictures[len(v.pictures)-1].at.After(at) })
		v.mu.Lock()
		glass := v.pictures[len(v.pictures)-1].at
		v.mu.Unlock()
		v.touch("up", 0, x, y)
		e, ok := hears(at, 5*time.Second, is("down"))
		if !ok || !seen {
			return fmt.Errorf("touch %d: it arrived: %v, a picture came: %v", i, ok, seen)
		}
		var id int
		var gotX, gotY float64
		if _, err := fmt.Sscan(e.more, &id, &gotX, &gotY); err != nil {
			return err
		}
		off = append(off, math.Max(math.Abs(gotX-x)*720, math.Abs(gotY-y)*1280))
		toApp, toGlass = append(toApp, ms(e.at.Sub(at))), append(toGlass, ms(glass.Sub(at)))
	}
	v.measured("touch_to_app_ms", number(toApp))
	v.measured("touch_to_picture_ms", number(toGlass))
	v.verdict(slices.Max(off) < 3, "touches hit their place, off by at most %.1f points", slices.Max(off))

	from := time.Now()
	v.touch("down", 0, 0.3, 0.5)
	v.touch("down", 1, 0.7, 0.5)
	for i := range 10 {
		v.touch("move", 0, 0.3-0.02*float64(i), 0.5)
		v.touch("move", 1, 0.7+0.02*float64(i), 0.5)
		time.Sleep(16 * time.Millisecond)
	}
	v.touch("up", 1, 0.88, 0.5)
	v.touch("up", 0, 0.12, 0.5)
	_, ok := hears(from, 5*time.Second, func(e event) bool { return e.what == "move" && strings.HasPrefix(e.more, "1 0.8") })
	v.verdict(ok, "two fingers arrive")

	if err := v.codec("jpeg"); err != nil {
		return err
	}
	v.verdict(v.becomes("green", 0.5, 0.6, 5*time.Second), "the app is on the picture, its colour is right (%s)", v.colour(0.5, 0.6))
	at := v.touch("down", 0, 0.5, 0.6)
	white := v.becomes("red", 0.5, 0.6, 5*time.Second)
	v.measured("touch_to_jpeg_ms", ms(time.Since(at)))
	v.touch("up", 0, 0.5, 0.6)
	v.verdict(white, "the finger is on the picture where it is on the glass")
	return v.codec("h264")
}

func load() (busy, all float64) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	for i, word := range strings.Fields(strings.SplitN(string(raw), "\n", 2)[0])[1:] {
		n, _ := strconv.ParseFloat(word, 64)
		all += n
		if i != 3 && i != 4 {
			busy += n
		}
	}
	return busy, all
}

func (v *visitor) moving() error {
	if err := asks("moves"); err != nil {
		return err
	}
	time.Sleep(3 * time.Second)
	for _, kbps := range []int{2500, 800} {
		v.send(`{"t":"quality","kbps":%d}`, kbps)
		time.Sleep(time.Second)
		v.mu.Lock()
		n := len(v.pictures)
		v.mu.Unlock()
		busy, all := load()
		from := time.Now()
		time.Sleep(8 * time.Second)
		seconds := time.Since(from).Seconds()
		busy2, all2 := load()
		v.mu.Lock()
		size, longest := 0, 0.0
		list := v.pictures[n:]
		for i, p := range list {
			size += p.size
			if i > 0 {
				longest = max(longest, ms(p.at.Sub(list[i-1].at)))
			}
		}
		count := len(list)
		v.mu.Unlock()
		v.measured(fmt.Sprintf("moving_at_%d", kbps), map[string]any{"pictures_a_second": math.Round(float64(count)/seconds*10) / 10,
			"kbps": math.Round(float64(size) * 8 / 1000 / seconds), "longest_pause_ms": longest, "processors_busy": math.Round((busy2-busy)/max(1, all2-all)*100) / 100})
		v.verdict(float64(count)/seconds > 12, "at %d kbit/s it moves", kbps)
	}
	var draws []string
	for _, e := range events(time.Now().Add(-20 * time.Second)) {
		if e.what == "draws" {
			draws = append(draws, e.more)
		}
	}
	v.measured("the_app_draws_a_second", strings.Join(draws, " "))
	v.shot("moving")
	return nil
}

// servers are those that build-gateway names when nobody has set others.
var servers = []string{"stun.cloudflare.com:3478", "stun.l.google.com:19302"}

// direct: the picture comes straight from the machine, and through the relay again when the visitor is silent. Both ends are in this
// machine, so it says what our programs need for it, and whether the machine learns its outer address; nothing about two homes.
func (v *visitor) direct() error {
	from := time.Now()
	him, err := browser.Meet(1, servers, func(m []byte) { v.send("%s", m) })
	if err != nil {
		return err
	}
	defer him.Close()
	v.mu.Lock()
	v.him, v.outer, v.refused = him, 0, nil
	v.mu.Unlock()
	defer func() { v.mu.Lock(); v.him = nil; v.mu.Unlock() }()
	var first browser.Picture
	select {
	case first = <-him.Pictures:
	case <-time.After(15 * time.Second):
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.refused == nil && v.outer > 0 {
			fmt.Println("NOT TRIED: the direct way. " + browser.NotHere)
			return nil
		}
		return errors.Join(errors.New("no picture comes directly within 15 s"), v.refused)
	}
	him.Sees()
	v.measured("direct_until_the_first_picture_ms", ms(first.At.Sub(from)))
	v.verdict(first.Key, "the direct way begins with a key frame")
	clear := func() {
		for len(him.Pictures) > 0 {
			<-him.Pictures
		}
	}
	var took []float64
	for i := range 20 {
		time.Sleep(1200 * time.Millisecond) // until nothing moves
		clear()
		at, x := time.Now(), 0.2+0.03*float64(i)
		_ = him.Hand(fmt.Sprintf(`{"t":"touch","phase":"down","x":%.5f,"y":0.6,"id":0,"n":%d}`, x, 2*i+1))
		select {
		case p := <-him.Pictures:
			took = append(took, ms(p.At.Sub(at)))
		case <-time.After(3 * time.Second):
		}
		_ = him.Hand(fmt.Sprintf(`{"t":"touch","phase":"up","x":%.5f,"y":0.6,"id":0,"n":%d}`, x, 2*i+2))
	}
	v.measured("direct_touch_to_picture_ms", number(took))
	v.verdict(len(took) == 20, "each touch over the direct way brings a picture")

	if err := asks("moves"); err != nil {
		return err
	}
	time.Sleep(2 * time.Second)
	clear()
	n, size := 0, 0
	v.mu.Lock()
	before := len(v.pictures)
	v.mu.Unlock()
	for end := time.After(8 * time.Second); end != nil; {
		select {
		case p := <-him.Pictures:
			n++
			size += len(p.Data)
		case <-end:
			end = nil
		}
	}
	v.mu.Lock()
	relayed, outer := len(v.pictures)-before, v.outer
	v.mu.Unlock()
	v.measured("direct_moving", map[string]any{"pictures_a_second": float64(n) / 8, "kbps": size / 1000})
	v.verdict(n > 12*8, "it moves on the direct way")
	v.verdict(relayed == 0, "the relay gets none meanwhile: %d", relayed)
	v.verdict(outer > 0, "the machine knows its outer address")

	at := time.Now()
	him.Quiet()
	back := v.until(5*time.Second, func() bool { return len(v.pictures) > before })
	v.measured("back_on_the_relay_ms", ms(time.Since(at)))
	v.mu.Lock()
	key := back && v.pictures[before].key
	v.mu.Unlock()
	v.verdict(key, "when he is silent the pictures come through the relay again, from a key frame on")
	return nil
}

// field taps into the field for a text.
func (v *visitor) field() error {
	list := events(v.from)
	var x, y float64
	for _, e := range list {
		if e.what == "field" {
			_, _ = fmt.Sscan(e.more, &x, &y)
		}
	}
	if x == 0 {
		return errors.New("the probe does not say where its field is")
	}
	v.tap(x, y)
	time.Sleep(1500 * time.Millisecond)
	return nil
}

func (v *visitor) keyboard() error {
	if err := v.field(); err != nil {
		return err
	}
	v.shot("keyboard")
	whole := ""
	for _, text := range []string{"iogrid ", "Hello, World! 100 % & more; ", "Grüße ", "مرحبا ", "日本 ", strings.Repeat("long text ", 40)} {
		whole += text
		raw, _ := json.Marshal(text)
		at := v.send(`{"t":"text","text":%s}`, raw)
		e, ok := hears(at, 6*time.Second, func(e event) bool { return e.what == "text" && strings.TrimSpace(e.more) == strings.TrimSpace(whole) })
		got := ms(e.at.Sub(at))
		if !ok {
			last := ""
			for _, e := range events(at) {
				if e.what == "text" {
					last = e.more
				}
			}
			whole = last + " "
			v.verdict(false, "%.20q arrives as it is, the field has %.80q", text, last)
			continue
		}
		v.verdict(true, "%.20q arrives as it is, in %.0f ms", text, got)
	}
	at := v.send(`{"t":"key","key":"delete"}`)
	_, ok := hears(at, 5*time.Second, is("text"))
	v.verdict(ok, "delete arrives")
	at = v.send(`{"t":"text","text":"a\nb"}`)
	_, ok = hears(at, 5*time.Second, func(e event) bool { return e.what == "text" && strings.HasSuffix(e.more, "a<enter>b") })
	v.verdict(ok, "the end of a line arrives")
	v.shot("written")
	return nil
}

// inFront says what of Android has the glass. Our mirror is a display of its own, where nothing has it.
func inFront() string {
	said, _ := shell("dumpsys window | grep mCurrentFocus=")
	front := ""
	for line := range strings.Lines(said) {
		if front = strings.TrimSpace(line); !strings.HasSuffix(front, "=null") {
			break
		}
	}
	return front
}

// glass: nothing of Android comes from its edges, and home does nothing.
func (v *visitor) glass() error {
	for _, one := range []struct {
		name           string
		x, y, toX, toY float64
	}{{"from the upper edge", 0.5, 0.001, 0.5, 0.7}, {"from the upper edge, right", 0.95, 0.001, 0.95, 0.7}, {"from the lower edge", 0.5, 0.999, 0.5, 0.3}, {"from the left edge", 0.001, 0.5, 0.6, 0.5}, {"from the right edge", 0.999, 0.5, 0.4, 0.5}} {
		at := time.Now()
		v.swipe(one.x, one.y, one.toX, one.toY)
		time.Sleep(1200 * time.Millisecond)
		_, away := hears(at, 0, is("away"))
		front := inFront()
		v.shot("pull-" + strings.ReplaceAll(strings.ReplaceAll(one.name, " ", "-"), ",", ""))
		v.verdict(strings.Contains(front, probe), "a pull %s leaves the app on the glass (it was away: %v): %s", one.name, away, front)
		time.Sleep(time.Second)
	}
	at := v.send(`{"t":"button","name":"home"}`)
	_, away := hears(at, 1500*time.Millisecond, is("away"))
	v.verdict(!away, "home does nothing")
	at = v.send(`{"t":"button","name":"back"}`) // closes the keyboard, which is open since the typing, and the app hears nothing of it
	time.Sleep(time.Second)
	v.send(`{"t":"button","name":"back"}`)
	_, key := hears(at, 3*time.Second, func(e event) bool { return e.what == "key" && e.more == "4" })
	v.verdict(key, "back arrives in the app")
	time.Sleep(3 * time.Second)
	v.verdict(strings.Contains(inFront(), probe), "after back the visitor is in the app: %s", inFront())
	return nil
}

func (v *visitor) waysOut() error {
	for _, one := range []struct {
		way  string
		stay bool // what comes belongs to the app, and he may use it
	}{{"link", false}, {"settings", false}, {"dial", false}, {"store", false}, {"home", false}, {"share", true}, {"file", true}, {"ask", true}} {
		at := time.Now()
		if err := asks(one.way); err != nil {
			return err
		}
		time.Sleep(1500 * time.Millisecond)
		front := inFront()
		v.shot("way-" + one.way)
		if one.stay {
			fmt.Printf("look at way-%s.png: %s\n", one.way, front)
			v.send(`{"t":"button","name":"back"}`)
		} else {
			v.verdict(strings.Contains(front, "org.iogrid."), "%s leads to nothing of Android: %s", one.way, front)
		}
		back := false
		for end := time.Now().Add(12 * time.Second); !back && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
			back = strings.Contains(inFront(), probe)
		}
		v.verdict(back, "after %s the visitor is in the app again", one.way)
		_, anew := hears(at, 0, is("begins"))
		v.verdict(!anew, "after %s the app goes on as it was", one.way)
		time.Sleep(time.Second)
	}
	return nil
}

// places: what the app itself reaches of this machine. The device has tried the same before the app was there.
func (v *visitor) places() error {
	gateway, err := shell("ip route show table all | grep -m1 -o 'default via [0-9.]*'")
	if err != nil {
		return err
	}
	words := strings.Fields(gateway)
	if len(words) != 3 {
		return fmt.Errorf("the way out of the phone: %q", gateway)
	}
	own, err := shell("ip -o -4 addr show eth0 | grep -o 'inet [0-9.]*'")
	if err != nil {
		return err
	}
	shut := []string{"127.0.0.1:5555", "[::1]:5555", strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(own), "inet ")) + ":5555", words[2] + ":22", words[2] + ":5555", words[2] + ":2375"}
	at := time.Now()
	if err := asks("net", "places", strings.Join(append(shut, "1.1.1.1:443"), ",")); err != nil {
		return err
	}
	if _, ok := hears(at, 30*time.Second, func(e event) bool { return strings.HasSuffix(e.more, "1.1.1.1:443") }); !ok {
		return errors.New("the probe does not say what it reaches")
	}
	for _, e := range events(at) {
		if e.what == "open" || e.what == "shut" {
			v.verdict((e.what == "open") == (e.more == "1.1.1.1:443"), "the app finds %s %s", e.more, e.what)
		}
	}
	return nil
}

func (v *visitor) turns() error {
	form := func(wide bool) func() bool {
		return func() bool {
			w, _ := v.hello["width"].(float64)
			h, _ := v.hello["height"].(float64)
			return w > h == wide && v.pictures[len(v.pictures)-1].whichForm == v.forms
		}
	}
	for _, to := range []string{"landscape", "portrait"} {
		at := v.send(`{"t":"rotate","to":%q}`, to)
		ok := v.until(6*time.Second, form(to == "landscape"))
		v.verdict(ok, "the phone turns to %s, %.0f ms", to, ms(time.Since(at)))
		v.quiet()
		v.shot(to)
		at = v.tap(0.7, 0.8)
		e, ok := hears(at, 5*time.Second, is("down"))
		v.verdict(ok && strings.HasPrefix(e.more, "0 0.7") && strings.Contains(e.more, " 0.8") || ok && strings.HasPrefix(e.more, "0 0.69"), "a touch hits its place in %s: %s", to, e.more)
	}
	if err := asks("wide"); err != nil {
		return err
	}
	v.verdict(v.until(6*time.Second, form(true)), "the app turns itself")
	v.shot("turned-by-the-app")
	if err := asks("upright"); err != nil {
		return err
	}
	v.verdict(v.until(6*time.Second, form(false)), "and back")
	return nil
}

func (v *visitor) web() error {
	at := time.Now()
	if err := asks("web"); err != nil {
		return err
	}
	e, ok := hears(at, 20*time.Second, is("web"))
	v.verdict(ok, "a page inside the app: %s", e.more)
	v.quiet()
	v.shot("web")
	return nil
}

func (v *visitor) crash() error {
	at := time.Now()
	_ = asks("crash")
	v.verdict(v.until(8*time.Second, func() bool { return v.state() == "app_stopped" }), "the visitor hears that the app has stopped, %.0f ms", ms(time.Since(at)))
	v.shot("crashed")
	at = v.send(`{"t":"restart"}`)
	v.verdict(v.until(20*time.Second, func() bool { return v.state() == "running" }), "and starts it again, %.0f ms", ms(time.Since(at)))
	return nil
}

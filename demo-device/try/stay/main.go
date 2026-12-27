// stay <folder with the apps> <folder for the results> <command of the device...>
//
// Opens and closes a phone that stays, again and again, on the machine of an order: it is the relay, the visitor and the service that
// keeps the data, all on this machine, and between two openings it takes away all that the phone had here, as a new machine would.
// The app is a small one that says at each start what it finds again. Each case is a line that begins with GOOD or BAD.
//
// With SHORT=1 it opens the phone three times only: used and closed, used and ended by somebody, and the next version of the app.
//
// The last state goes into the results as phone.data. When that file is brought along to another machine, on another Mac, the first
// opening there is with it.
package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/iogrid/iogrid/demo-device/internal/keep"
	"github.com/iogrid/iogrid/demo-device/internal/keep/madeup"
	relay "github.com/iogrid/iogrid/demo-device/internal/line/madeup"
	"github.com/iogrid/iogrid/demo-device/internal/wire"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "list" { // as root
		fmt.Print(list(keep.Android(os.Args[2])))
		return
	}
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: stay <folder with the apps> <folder for the results> <command...>")
		os.Exit(2)
	}
	t := &trial{apps: os.Args[1], results: os.Args[2], command: os.Args[3:], begun: time.Now()}
	kind := cmp.Or(os.Getenv("STAY_PHONE"), runtime.GOOS)
	if phones[kind] == nil {
		fmt.Fprintf(os.Stderr, "stay: there is no phone for a machine with %s\n", kind)
		os.Exit(2)
	}
	t.phone = phones[kind](t)
	t.fresh()
	run := t.run
	if os.Getenv("WHOLE") != "" {
		run = func() error { return t.runWhole(t.phone.(ofOwner)) }
	}
	if err := run(); err != nil {
		t.verdict(false, "%v", err)
	}
	fmt.Printf("%d cases are GOOD, %d are BAD\n", t.good, t.bad)
	if t.bad > 0 {
		os.Exit(1)
	}
}

// phone is what an Android phone and an iPhone have each in their own way.
type phone interface {
	app(name string) string                 // the file of one of the apps: keeper, keeper-2, keeper-unsigned
	prepare() error                         // looks at the machine before anything has run
	gone() error                            // takes away all that a phone has left here, so that the machine is as new
	says() string                           // what the app has said since it was opened, and nothing of an earlier phone
	off() bool                              // no phone runs here
	both() (was, is []keep.Part, err error) // the data of the phone that has just ended, and what comes out of its last package
	wants(touches string) map[string]string // what this app has to find beside what both kinds have
	settles(touch int)                      // says when the setting that the app has made at this touch is on the disk
}

// phones has what is there for a machine with this system.
var phones = map[string]func(*trial) phone{"darwin": newIPhone}

type trial struct {
	phone
	apps, results string
	command       []string
	begun         time.Time
	service       *madeup.Service
	good, bad     int
	list          string   // the apps of a whole phone
	env           []string // more for the device
}

// looks is for who reads the results of a bad case. Only an iPhone has more to say.
func (t *trial) looks(name string) {
	if p, ok := t.phone.(interface{ looks(string) }); ok {
		p.looks(name)
	}
}

func (t *trial) say(format string, args ...any) {
	fmt.Printf("%4.0f s  %s\n", time.Since(t.begun).Seconds(), fmt.Sprintf(format, args...))
}

func (t *trial) verdict(good bool, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	if good {
		t.good++
		fmt.Println("GOOD", line)
		return
	}
	t.bad++
	fmt.Println("BAD ", line)
}

// fresh is a phone that was never saved.
func (t *trial) fresh() {
	if t.service != nil {
		t.service.Close()
	}
	t.service = madeup.New()
	t.service.Every = 15
}

// visit is one opening: the program of the device, and the visitor who has the phone in his browser.
type visit struct {
	*trial
	device *exec.Cmd
	ended  chan error
	conn   atomic.Pointer[websocket.Conn] // the newest one: a device whose line broke connects again
	page   atomic.Pointer[websocket.Conn] // who else gets what the device sends (agent.go)
	from   time.Time
	has    int // so many touches the app has had, on all its phones

	late     atomic.Int32
	mu       sync.Mutex
	states   []string
	keys     []string // that the page shall show
	hello    []byte
	lines    []string // of the device
	pictures []time.Time
	puts     []string // what the device has put into the settings of, at the end
}

func (v *visit) buttons() []string { v.mu.Lock(); defer v.mu.Unlock(); return v.keys }
func (v *visit) heard() []string   { v.mu.Lock(); defer v.mu.Unlock(); return v.lines }

const relayKey = "key-of-the-trial"

// open starts the program with an app and waits until the relay has it.
func (t *trial) open(app string) (*visit, error) {
	address, key := t.service.Open()
	return t.openAt(app, address, key)
}

func (t *trial) openAt(app, address, key string) (*visit, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	conns := make(chan *websocket.Conn, 4)
	go func() {
		_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+relayKey {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}})
			if err != nil {
				return
			}
			conn.SetReadLimit(wire.MaxPicture)
			conns <- conn
			<-r.Context().Done()
		}))
	}()
	v := &visit{trial: t, device: exec.Command(t.command[0], t.command[1:]...), ended: make(chan error, 1), from: time.Now()}
	v.device.Env = append(os.Environ(), "DEMO_ID=try", "DEMO_URL=ws://"+l.Addr().String()+"/device", "DEMO_DEVICE_KEY="+relayKey, "DEMO_APP="+app,
		"DEMO_SECONDS=1500", "PHONE_DATA_URL="+address, "PHONE_KEY="+key)
	if t.list != "" {
		v.device.Env = append(v.device.Env, "DEMO_HOME=1", "DEMO_APPS="+t.list)
	}
	v.device.Env = append(v.device.Env, t.env...)
	out, in, err := os.Pipe() // a file, so nobody waits for the programs that the device has started
	if err != nil {
		return nil, err
	}
	v.device.Stdout, v.device.Stderr = in, in
	if err := v.device.Start(); err != nil {
		return nil, err
	}
	_ = in.Close()
	go v.hear(out)
	go func() { v.ended <- v.device.Wait(); _ = l.Close() }()
	select {
	case conn := <-conns:
		v.conn.Store(conn) // so that the visitor can say something at once
		go v.lives(conn, conns)
	case err := <-v.ended:
		return nil, fmt.Errorf("the device has ended before it connected: %v", err)
	case <-time.After(30 * time.Second):
		return nil, errors.New("the device does not connect")
	}
	return v, nil
}

// lives has the line to the device, and the next one when it breaks.
func (v *visit) lives(conn *websocket.Conn, next <-chan *websocket.Conn) {
	for ; ; conn = <-next {
		v.conn.Store(conn)
		go relay.Asks(conn)
		err := v.read(conn)
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			return
		}
		v.say("the line to the device is gone: %v", err)
	}
}

// tooLate is what the device says when a save may lack settings. An app that finds them all the same was lucky.
const tooLate = "may not be in this save"

// hear passes on what the device says.
func (v *visit) hear(out *os.File) {
	for lines := bufio.NewScanner(out); lines.Scan(); {
		fmt.Println(lines.Text())
		v.mu.Lock()
		v.lines = append(v.lines, lines.Text())
		v.mu.Unlock()
		if strings.Contains(lines.Text(), tooLate) {
			v.late.Add(1)
		}
		if _, of, is := strings.Cut(lines.Text(), "iOS had not written the last settings of "); is {
			name, _, _ := strings.Cut(of, " ")
			v.mu.Lock()
			v.puts = append(v.puts, name)
			v.mu.Unlock()
		}
	}
	_ = out.Close()
}

func (v *visit) putIn() []string { v.mu.Lock(); defer v.mu.Unlock(); return slices.Clone(v.puts) }

// inTime is said of a visit that is over.
func (v *visit) inTime() {
	time.Sleep(200 * time.Millisecond) // for the last lines
	if n := v.late.Load(); n > 0 {
		v.verdict(false, "what an app writes when it leaves the glass is missing in %d saves", n)
	}
}

func (v *visit) read(conn *websocket.Conn) error {
	for {
		kind, raw, err := conn.Read(context.Background())
		if err != nil {
			return err
		}
		v.mu.Lock()
		if kind == websocket.MessageBinary {
			v.pictures = append(v.pictures, time.Now())
		} else {
			var m struct {
				T, State string
				Buttons  []string
			}
			switch _ = json.Unmarshal(raw, &m); m.T {
			case "state":
				v.states = append(v.states, m.State)
			case "hello":
				v.keys, v.hello = m.Buttons, raw
			}
		}
		v.mu.Unlock()
		if page := v.page.Load(); page != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = page.Write(ctx, kind, raw) // it may be gone: a program comes and goes
			cancel()
		}
	}
}

// ready waits for the app and its first picture. The time to them is what an owner waits for after his click, in this machine.
func (v *visit) ready() error {
	for end := time.Now().Add(10 * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		v.mu.Lock()
		there := len(v.pictures) > 0 && slices.Contains(v.states, "running")
		v.mu.Unlock()
		if there {
			v.say("the phone is there %.1f s after the start of the program", time.Since(v.from).Seconds())
			return nil
		}
		select {
		case err := <-v.ended:
			v.ended <- err
			return fmt.Errorf("the device has ended before the phone was there: %v", err)
		default:
		}
	}
	return errors.New("no phone after ten minutes")
}

// tap touches the glass n times, each time in another place, and waits until the app has them. On a busy Mac that takes more than a moment,
// and nobody closes his phone before he has seen what his touch has done.
func (v *visit) tap(n int) {
	for i := range n {
		for _, phase := range []string{"down", "up"} {
			m := fmt.Appendf(nil, `{"t":"touch","phase":%q,"x":%.2f,"y":0.6,"id":0}`, phase, 0.2+0.6*float64(i%10)/10)
			if err := v.conn.Load().Write(context.Background(), websocket.MessageText, m); err != nil {
				v.say("a touch does not arrive: %v", err)
			}
			time.Sleep(60 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
	}
	v.has += n
	from := time.Now()
	for !strings.Contains(v.says()+"\n", fmt.Sprintf("touch %d\n", v.has)) {
		if time.Since(from) > 30*time.Second {
			v.verdict(false, "the app has not got touch %d", v.has)
			v.looks("a-touch-is-lost")
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	if long := time.Since(from).Seconds(); long > 0.5 {
		v.say("the app had the touch only %.1f s after that", long)
	}
	v.settles(v.has)
}

// gap is the longest time between two pictures since then.
func (v *visit) gap(since time.Time) (longest time.Duration) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := 1; i < len(v.pictures); i++ {
		if v.pictures[i].After(since) {
			longest = max(longest, v.pictures[i].Sub(v.pictures[i-1]))
		}
	}
	return longest
}

// over waits for the end of the program, as long as the service would.
func (v *visit) over(since time.Time) error {
	select {
	case err := <-v.ended:
		v.say("the program has ended %.1f s after that: %v; its last word: %s", time.Since(since).Seconds(), err, v.service.Done())
		v.inTime()
		return err
	case <-time.After(time.Duration(v.service.Ends) * time.Second):
		_ = v.device.Process.Kill()
		return errors.New("the program does not end")
	}
}

// close is the end of a visit as the relay says it.
func (v *visit) close() error {
	from := time.Now()
	go func() { _ = v.conn.Load().Close(websocket.StatusNormalClosure, "") }()
	return v.over(from)
}

// vanish is a Mac that goes away in the middle of it.
func (v *visit) vanish() {
	_ = v.device.Process.Kill()
	<-v.ended
	v.inTime()
}

func (v *visit) term() error {
	from := time.Now()
	if err := v.device.Process.Signal(syscall.SIGTERM); err != nil {
		return err
	}
	return v.over(from)
}

// saves waits for the next version.
func (v *visit) saves(most time.Duration) bool {
	before := len(v.service.Versions())
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if len(v.service.Versions()) > before {
			return true
		}
	}
	return false
}

// used waits for a save while somebody looks at the phone. before is how long he waited for a new picture without one.
func (v *visit) used(before time.Duration) {
	from := time.Now()
	saved := v.saves(2 * time.Minute) // an iPhone rests before it, for up to a minute
	v.verdict(saved, "it is saved while it is used, %.0f s after the last touch", time.Since(from).Seconds())
	time.Sleep(2 * time.Second)
	during := v.gap(from)
	v.verdict(during < 2*time.Second, "the picture goes on during a save: at most %.2f s without a new one, before that %.2f s", during.Seconds(), before.Seconds())
}

// newest puts the last state into the results.
func (t *trial) newest(name string) error {
	all := t.service.Versions()
	if len(all) == 0 {
		return errors.New("nothing was saved")
	}
	raw := all[len(all)-1].Package
	t.say("the package has %.2f MB", float64(len(raw))/1e6)
	return os.WriteFile(filepath.Join(t.results, name), raw, 0o644)
}

// brought gives the package of another machine to the service, when there is one.
func (t *trial) brought(name string) (bool, error) {
	raw, err := os.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	p, err := keep.Open(name)
	if err != nil {
		return false, err
	}
	defer func() { _ = p.Close() }()
	t.service.Keep(madeup.Version{Recipe: p.Recipe, System: p.System, Package: raw})
	return true, nil
}

var word = regexp.MustCompile(`(\S+?)=(\S+)`)

// found reads what the app says about what it has found: name=value, one after the other.
func found(said string) map[string]string {
	all := map[string]string{}
	for line := range strings.Lines(said) {
		if _, what, ok := strings.Cut(line, "found "); ok {
			all = map[string]string{}
			for _, m := range word.FindAllStringSubmatch(what, -1) {
				all[m[1]] = m[2]
			}
		}
	}
	return all
}

// finds compares it with what there should be, and says all of it.
func (v *visit) finds(name string, want map[string]string) map[string]string {
	var is map[string]string
	for end := time.Now().Add(10 * time.Second); len(is) == 0 && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		is = found(v.says())
	}
	var wrong []string
	for what, value := range want {
		if is[what] != value {
			wrong = append(wrong, fmt.Sprintf("%s is %q and not %q", what, is[what], value))
		}
	}
	slices.Sort(wrong)
	v.has, _ = strconv.Atoi(is["touches"])
	v.say("the app has found %v", is)
	v.verdict(len(wrong) == 0 && len(is) > 0, "%s%s", name, strings.Join(append([]string{""}, wrong...), "; "))
	return is
}

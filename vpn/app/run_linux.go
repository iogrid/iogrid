package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/iogrid/iogrid/vpn/computer"
	"github.com/vishvananda/netlink"
)

// A service that does not answer for so long is just starting, or an update puts a new one there. That is no trouble yet.
const soon = 15 * time.Second

const (
	ownName   = "org.iogrid.vpn" // who has it on the bus of this person is the one that runs
	ownPath   = dbus.ObjectPath("/org/iogrid/vpn")
	programs  = "org.freedesktop.Application"
	mostLast  = 5 // places in the menu
	signIn    = computer.Problem("sign_in")
	signInWeb = "http://captive.apple.com/hotspot-detect.html" // a network that wants a sign-in answers it with its own page
)

// agent is the program of one person: the sign beside the clock with its menu, and the way to the panel.
type agent struct {
	c      Computer
	door   *door
	tray   *tray // nil without a bus
	show   func(address string) error
	tell   func(title, words string)
	memory string // the file with the last places
	poke   chan struct{}
	stop   context.CancelFunc

	mu      sync.Mutex
	asked   int              // so many questions have been asked
	heard   int              // the one whose answer is the newest
	status  *computer.Status // nil: none yet, a refusal, or no service
	why     computer.Problem // there is none
	isOn    bool             // as far as we know: a service that does not answer may still have it on
	silent  time.Time        // since when nobody answers
	last    []string         // places
	waiting int              // the order from the menu whose end nobody has seen yet
}

// Run shows the sign and the panel until the person quits or signs out. With onlySign the panel stays closed at first.
func Run(onlySign bool) error {
	if os.Getuid() == 0 {
		return errors.New("start it as yourself, not as root")
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errors.New("there is no screen here. In a terminal: iogrid-vpn on, and iogrid-vpn off")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	this := This()
	this.Earn = earning()
	a := newAgent(this, filepath.Join(homeOr("XDG_STATE_HOME", ".local/state"), "iogrid-vpn", "places"))
	a.stop, a.show = stop, browseAlone

	bus, err := session()
	if err != nil {
		// No bus and no sign: the panel alone, until nobody looks.
		if onlySign {
			return nil
		}
		a.door.closed = stop
		if err := a.open(""); err != nil {
			return err
		}
		<-ctx.Done()
		return nil
	}
	defer func() { _ = bus.Close() }()
	isFirst, err := a.begin(bus, onlySign)
	if err != nil || !isFirst {
		return err
	}
	if !onlySign {
		go func() { _ = a.open("") }()
	}
	go a.watchCards(ctx.Done())
	go a.run(ctx)
	minute := time.NewTicker(time.Minute)
	defer minute.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-bus.Context().Done(): // the person has signed out
			return nil
		case <-minute.C:
			switch isNew, isGone := replaced(self); {
			case isGone:
				return nil
			case isNew && !a.door.isOpen() && !this.Earn.IsBusy():
				_ = bus.Close()
				return syscall.Exec(self, []string{self, "--sign"}, os.Environ()) //nolint:gosec // this program itself, after an update
			}
		}
	}
}

func newAgent(c Computer, memory string) *agent {
	a := &agent{c: c, memory: memory, last: recall(memory), poke: make(chan struct{}, 1), stop: func() {},
		show: func(string) error { return nil }, tell: func(_, words string) { log.Print(words) }}
	// What the page hears, the sign knows at once.
	a.door = newDoor(Panel(Computer{Here: c.Here, Earn: c.Earn, Ask: func(ctx context.Context, line []byte) ([]byte, error) {
		n := a.number()
		answer, err := c.Ask(ctx, line)
		if s := statusIn(answer); err == nil && s != nil {
			a.take(n, s, "")
		}
		return answer, err
	}}))
	if c.Earn != nil {
		c.Earn.Browse = a.lead
	}
	return a
}

// lead shows an address that has a secret in it.
func (a *agent) lead(address string) error {
	way, err := a.door.leadTo(address)
	if err != nil {
		return err
	}
	return browse(way)
}

func session() (*dbus.Conn, error) {
	bus, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		return nil, err
	}
	if err := errors.Join(bus.Auth(nil), bus.Hello()); err != nil {
		_ = bus.Close()
		return nil, err
	}
	return bus, nil
}

// begin takes the name of the program. Where another one has it already, that one shows the panel, and false comes back.
func (a *agent) begin(bus *dbus.Conn, onlySign bool) (isFirst bool, err error) {
	t, err := newTray(bus)
	if err != nil {
		return false, err
	}
	t.opened, t.looks, t.changed = func() { _ = a.open("") }, a.look, a.look
	a.tray = t
	a.tell = func(title, words string) {
		const notes = "org.freedesktop.Notifications"
		_ = bus.Object(notes, "/org/freedesktop/Notifications").Call(notes+".Notify", 0,
			"ioGrid VPN", uint32(0), "iogrid-vpn", title, words, []string{}, map[string]dbus.Variant{}, int32(-1)).Err
	}
	if err := bus.Export(program{a}, ownPath, programs); err != nil {
		return false, err
	}
	reply, err := bus.RequestName(ownName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return false, err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		if onlySign {
			return false, nil
		}
		return false, bus.Object(ownName, ownPath).Call(programs+".Activate", 0, map[string]dbus.Variant{}).Err
	}
	a.draw()
	return true, t.follow()
}

// program is what a second start says to the first.
type program struct{ a *agent }

func (p program) Activate(map[string]dbus.Variant) *dbus.Error {
	go func() { _ = p.a.open("") }()
	return nil
}

func (a *agent) open(page string) error {
	address, err := a.door.address()
	if err == nil {
		err = a.show(address + page)
	}
	if err != nil {
		a.tell("The panel did not open", "No browser has started. In a terminal: iogrid-vpn on, and iogrid-vpn off")
	}
	return err
}

// replaced says whether another program lies now where this one came from, or none any more.
func replaced(self string) (isNew, isGone bool) {
	now, err := os.Stat(self)
	if errors.Is(err, os.ErrNotExist) {
		time.Sleep(20 * time.Second) // in the middle of an update
		now, err = os.Stat(self)
	}
	if err != nil {
		return false, errors.Is(err, os.ErrNotExist)
	}
	mine, err := os.Stat("/proc/self/exe")
	return err == nil && !os.SameFile(now, mine), false
}

// MARK: what the service says

// run looks as often as it has to. Nobody tells this program when something changes.
func (a *agent) run(ctx context.Context) {
	for ctx.Err() == nil {
		if a.tray.isThere() {
			n := a.number()
			s, why := a.say(ctx, `{"do":"status"}`)
			a.take(n, s, why)
		}
		select {
		case <-ctx.Done():
		case <-a.poke:
		case <-time.After(a.pause()):
		}
	}
}

func (a *agent) look() {
	select {
	case a.poke <- struct{}{}:
	default:
	}
}

// pause is the time until the next look. While the VPN is off it hardly ever asks: watchCards says when it goes on.
func (a *agent) pause() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case !a.tray.isThere():
		return time.Hour
	case a.status == nil && time.Since(a.silent) < soon:
		return 2 * time.Second
	case a.status == nil:
		return 20 * time.Second
	case a.status.State == computer.Connecting:
		return 500 * time.Millisecond
	case a.status.State == computer.On:
		return 3 * time.Second
	}
	return 5 * time.Minute
}

// watchCards notices when somebody switches the VPN in another way, as with the command.
func (a *agent) watchCards(done <-chan struct{}) {
	cards := make(chan netlink.LinkUpdate, 16)
	if err := netlink.LinkSubscribe(cards, done); err != nil {
		log.Print("the network cards: ", err)
		return
	}
	for c := range cards {
		if strings.HasPrefix(c.Attrs().Name, "iogrid-vpn") {
			a.look()
		}
	}
}

func (a *agent) number() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked++
	return a.asked
}

// say hands one line to the service. Either a status comes back, or why there is none.
func (a *agent) say(ctx context.Context, line string) (*computer.Status, computer.Problem) {
	answer, err := a.c.Ask(ctx, []byte(line))
	if err != nil {
		return nil, Silent
	}
	if s := statusIn(answer); s != nil {
		return s, ""
	}
	var no trouble
	if json.Unmarshal(answer, &no) != nil || no.Error == "" {
		return nil, computer.Broken
	}
	return nil, no.Error
}

// statusIn is the status in an answer, or nil when it is another one.
func statusIn(answer []byte) *computer.Status {
	var s computer.Status
	if json.Unmarshal(answer, &s) != nil || s.State == "" {
		return nil
	}
	return &s
}

// take keeps the answer to question n, but not when a later one has been answered already.
func (a *agent) take(n int, s *computer.Status, why computer.Problem) {
	a.mu.Lock()
	if n < a.heard {
		a.mu.Unlock()
		return
	}
	if s == nil && a.status != nil || a.heard == 0 {
		a.silent = time.Now()
	}
	a.heard, a.status, a.why = n, s, why
	isGoing := s != nil && s.State == computer.Connecting
	if s != nil || why == computer.NotAllowed { // whoever answers so has somebody else at the screen
		a.isOn = isGoing || s != nil && s.State == computer.On
	}
	if s != nil && a.isOn && s.Place != "" {
		a.remember(s.Place)
	}
	title, said := headline(s, why), ""
	if a.waiting != 0 && n >= a.waiting && s != nil && (!isGoing || s.Reason != "") {
		a.waiting = 0
		if s.Reason != "" {
			said = words(s.Reason)
		}
	}
	a.mu.Unlock()
	a.draw()
	if said != "" {
		a.tell(title, said)
	}
}

// order comes from the menu, where nobody sees what becomes of it. So the person is told when it does not work.
func (a *agent) order(what, place string) {
	line, _ := json.Marshal(struct { // two short words always go into it
		Do    string `json:"do"`
		Place string `json:"place,omitempty"`
	}{what, place})
	n := a.number()
	a.mu.Lock()
	a.waiting = n
	a.mu.Unlock()
	s, why := a.say(context.Background(), string(line))
	if s != nil {
		a.take(n, s, "")
	} else {
		a.mu.Lock()
		a.waiting = 0
		a.mu.Unlock()
		a.tell("ioGrid VPN", words(why))
	}
	a.look()
}

// quit ends the program. Without its sign hardly anybody would find the switch, so the VPN goes off with it, and the sign
// stays when that fails.
func (a *agent) quit() {
	for _, pause := range []time.Duration{time.Second, 2 * time.Second, 0} { // the service may just be starting again
		a.mu.Lock()
		isOn := a.isOn
		a.mu.Unlock()
		if !isOn {
			a.stop()
			return
		}
		if s, _ := a.say(context.Background(), `{"do":"off"}`); s != nil {
			a.stop()
			return
		}
		time.Sleep(pause)
	}
	a.tell("The VPN did not go off", "It does not answer, and may still be on. Try again in a minute, or in a terminal: iogrid-vpn off")
}

// MARK: the sign and its menu

func (a *agent) draw() {
	if a.tray == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tray.show(SignOf(a.status), a.menu())
}

func (a *agent) menu() []entry {
	s, why := a.status, a.why
	if s != nil {
		why = s.Reason
	}
	if why == Silent && time.Since(a.silent) < soon {
		why = ""
	}
	isOn := a.isOn && s != nil
	all := []entry{{id: "state", words: headline(s, why)}}
	if why != "" && s != nil {
		first, _, _ := strings.Cut(words(why), ". ")
		all = append(all, entry{id: "why", words: first})
	}
	if why == signIn {
		all = append(all, entry{id: "sign-in", words: "Open its page", do: func() { _ = browse(signInWeb) }})
	}
	switch {
	case isOn:
		all = append(all, entry{id: "off", words: "Switch off", do: func() { a.order("off", "") }})
	case s != nil:
		all = append(all, entry{id: "on", words: "Switch on", do: func() { a.order("on", "") }})
	default:
		all = append(all, entry{id: "on", words: "Switch on"})
	}
	all = append(all, entry{id: "line 1"})
	for _, p := range a.last {
		e := entry{id: "place " + p, words: computer.Name(p), isPlace: true, isMarked: isOn && s.Place == p}
		if s != nil {
			e.do = func() { a.order("on", p) }
		}
		all = append(all, e)
	}
	all = append(all,
		entry{id: "places", words: "Choose a place…", do: func() { _ = a.open("#places") }},
		entry{id: "line 2"},
		entry{id: "panel", words: "Show ioGrid VPN", do: func() { _ = a.open("") }},
		entry{id: "earn", words: "Earn with this computer", do: func() { _ = a.open("#earn") }})
	if a.isOn {
		return append(all, entry{id: "off and quit", words: "Switch off and quit", do: a.quit})
	}
	return append(all, entry{id: "quit", words: "Quit", do: a.quit})
}

// headline is the first line of the menu, in the words of the panel.
func headline(s *computer.Status, why computer.Problem) string {
	switch {
	case s == nil && why == "":
		return "One moment"
	case s == nil:
		first, _, _ := strings.Cut(words(why), ". ")
		return first
	case s.State == computer.On:
		return "You are in " + computer.Name(s.Place)
	case s.State == computer.Connecting && s.Since != "":
		return "Connecting again. Until then nothing leaves your computer"
	case s.State == computer.Connecting && s.Reason != "":
		return "Not protected now"
	case s.State == computer.Connecting:
		return "Going to " + computer.Name(s.Place)
	}
	return "The VPN is off"
}

func words(why computer.Problem) string {
	if why == Silent {
		return "The VPN does not run. It starts again by itself. If it stays so, restart the computer."
	}
	return why.Error()
}

// MARK: the last places, for the menu. They stay in the home folder of this person.

var placeID = regexp.MustCompile(`^[a-z]{2}-[a-z0-9-]{1,60}$`)

func recall(file string) (last []string) {
	text, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	for _, p := range strings.Fields(string(text)) {
		if placeID.MatchString(p) && len(last) < mostLast {
			last = append(last, p)
		}
	}
	return last
}

func (a *agent) remember(place string) {
	if !placeID.MatchString(place) || len(a.last) > 0 && a.last[0] == place {
		return
	}
	a.last = append([]string{place}, slices.DeleteFunc(slices.Clone(a.last), func(p string) bool { return p == place })...)
	a.last = a.last[:min(len(a.last), mostLast)]
	err := os.MkdirAll(filepath.Dir(a.memory), 0o700)
	if err == nil {
		err = os.WriteFile(a.memory, []byte(strings.Join(a.last, "\n")+"\n"), 0o600)
	}
	if err != nil {
		log.Print("the last places: ", err)
	}
}

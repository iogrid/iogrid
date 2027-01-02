//go:build linux || windows

package app

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
)

// A service that does not answer for so long is just starting, or an update puts a new one there. That is no trouble yet.
const soon = 15 * time.Second

const (
	mostLast  = 5 // places in the menu
	earnPage  = "https://iogrid.org/providers"
	signIn    = computer.Problem("sign_in")
	signInWeb = "http://captive.apple.com/hotspot-detect.html" // a network that wants a sign-in answers it with its own page
	inUse     = "Somebody else uses the VPN of this computer now"
)

// agent is the program of one person: the sign beside the clock with its menu, and the way to the panel.
type agent struct {
	c      Computer
	door   *door
	tray   *tray                      // nil where no sign can be
	window func(page string) bool     // shows the panel in a window of its own; nil or false: this computer has none
	show   func(address string) error // shows it in the browser
	tell   func(title, words string)
	memory string // the file with the last places
	poke   chan struct{}
	stop   context.CancelFunc

	mu      sync.Mutex
	asked   int              // so many questions have been asked
	heard   int              // the one whose answer is the newest
	status  *computer.Status // nil: none yet, a refusal, or no service
	why     computer.Problem // there is none
	isOn    bool             // for this person, as far as we know: a service that does not answer may still have it on
	silent  time.Time        // since when nobody answers
	last    []string         // places
	waiting int              // the order from the menu whose end nobody has seen yet
	others  others           // what ioGrid's own program does here
}

// entry is a line of the menu. One without words is a line between two parts.
type entry struct {
	id       string
	words    string
	do       func() // nil: only to read
	isMarked bool   // a place: the one that is in use
	isPlace  bool
}

func newAgent(c Computer, memory string) *agent {
	a := &agent{c: c, memory: memory, last: recall(memory), others: newOthers(filepath.Join(filepath.Dir(memory), "others")),
		poke: make(chan struct{}, 1), stop: func() {},
		show: func(string) error { return nil }, tell: func(_, words string) { log.Print(words) }}
	page := c
	page.Ask = func(ctx context.Context, line []byte) ([]byte, error) {
		a.settle(ctx, line)
		n := a.number()
		answer, err := c.Ask(ctx, line)
		if s := statusIn(answer); err == nil && s != nil {
			a.take(n, s, "") // what the page hears, the sign knows at once
		}
		return answer, err
	}
	a.door = newDoor(Panel(page))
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

// earn opens what the link in the panel opens: the website, where no part can be added.
func (a *agent) earn() {
	if a.c.Earn == nil {
		_ = browse(earnPage)
		return
	}
	_ = a.open("#earn")
}

func (a *agent) open(page string) error {
	if a.window != nil && a.window(page) {
		return nil
	}
	address, err := a.door.address()
	if err == nil {
		err = a.show(address + page)
	}
	if err != nil {
		a.tell("The panel did not open", "No browser has started. In a terminal: iogrid-vpn on, and iogrid-vpn off")
	}
	return err
}

// MARK: what the service says

// run looks as often as it has to. Nobody tells this program when something changes.
func (a *agent) run(ctx context.Context) {
	for ctx.Err() == nil {
		if a.tray.isThere() {
			a.ask(ctx)
		}
		select {
		case <-ctx.Done():
		case <-a.poke:
		case <-time.After(a.pause()):
		}
	}
}

func (a *agent) ask(ctx context.Context) {
	n := a.number()
	s, why := a.say(ctx, `{"do":"status"}`)
	a.take(n, s, why)
}

func (a *agent) look() {
	select {
	case a.poke <- struct{}{}:
	default:
	}
}

// pause is the time until the next look. While the VPN is off it hardly ever asks: the network cards say when it goes on.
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
	if s != nil && s.Other == computer.Sits { // an administrator hears it so, everybody else is refused
		s, why = nil, computer.NotAllowed
	}
	a.mu.Lock()
	if n < a.heard {
		a.mu.Unlock()
		return
	}
	if s == nil && a.status != nil || a.heard == 0 {
		a.silent = time.Now()
	}
	wasOn := a.status != nil && a.status.State == computer.On && !isUsed(a.status)
	a.heard, a.status, a.why = n, s, why
	isGoing := s != nil && s.State == computer.Connecting
	if s != nil || why == computer.NotAllowed { // whoever answers so has somebody else at the screen
		a.isOn = !isUsed(s) && (isGoing || s != nil && s.State == computer.On)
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
	switch { // nobody has touched the switch, and perhaps no window is open
	case wasOn && isUsed(s):
		said = "Yours has gone off."
	case wasOn && s != nil && s.State == computer.Failed && slices.Contains(ofAccount, s.Reason):
		said = words(s.Reason)
	}
	a.mu.Unlock()
	if s != nil && a.c.Account != nil {
		a.c.Account.Follow(*s)
	}
	a.draw()
	if said != "" {
		a.tell(title, said)
	}
}

// ofAccount is why the VPN ends by itself when nothing is wrong with the computer.
var ofAccount = []computer.Problem{computer.BalanceEmpty, computer.SignedOut, computer.AccountFrozen, computer.MonthEnded}

// isUsed: somebody else of this computer pays for its VPN now. What the status says is of theirs.
func isUsed(s *computer.Status) bool { return s != nil && s.Other == computer.Uses }

// settle gets a key for whoever is signed in, before the VPN goes on and has none. Why it fails is in the state of the
// account, and the service says that it has no key.
func (a *agent) settle(ctx context.Context, line []byte) {
	var o struct{ Do string }
	if a.c.Account == nil || json.Unmarshal(line, &o) != nil || o.Do != "on" {
		return
	}
	a.mu.Lock()
	isMissing := a.status == nil || !a.status.SignedIn && a.status.PaidUntil == ""
	a.mu.Unlock()
	if isMissing {
		_ = a.c.Account.Settle(ctx)
	}
}

// order comes from the menu, where nobody sees what becomes of it. So the person is told when it does not work.
func (a *agent) order(what, place string) {
	line, _ := json.Marshal(struct { // two short words always go into it
		Do    string `json:"do"`
		Place string `json:"place,omitempty"`
	}{what, place})
	a.settle(context.Background(), line)
	n := a.number()
	a.mu.Lock()
	a.waiting = n
	a.mu.Unlock()
	s, why := a.say(context.Background(), string(line))
	if s != nil {
		a.take(n, s, "")
		if what == "on" && isUsed(s) {
			_ = a.open("") // there they can take it
		}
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
	if s != nil && !isUsed(s) {
		why = s.Reason
	}
	if why == Silent && time.Since(a.silent) < soon {
		why = ""
	}
	isOn, hasToSignIn := a.isOn && s != nil, a.c.hasToSignIn(s)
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
	case hasToSignIn:
		all = append(all, entry{id: "on", words: "Sign in", do: func() { _ = a.open("") }})
	case isUsed(s):
		all = append(all, entry{id: "on", words: "Use it yourself", do: func() { _ = a.open("") }})
	case s != nil:
		all = append(all, entry{id: "on", words: "Switch on", do: func() { a.order("on", "") }})
	default:
		all = append(all, entry{id: "on", words: "Switch on"})
	}
	all = append(all, entry{id: "line 1"})
	for _, p := range a.last {
		e := entry{id: "place " + p, words: computer.Name(p), isPlace: true, isMarked: isOn && s.Place == p}
		if hasToSignIn || isUsed(s) {
			e.do = func() { _ = a.open("") }
		} else if s != nil {
			e.do = func() { a.order("on", p) }
		}
		all = append(all, e)
	}
	all = append(all,
		entry{id: "places", words: "Choose a place…", do: func() { _ = a.open("#places") }},
		entry{id: "line 2"})
	all = append(all, a.others.entries()...)
	all = append(all,
		entry{id: "panel", words: "Show ioGrid VPN", do: func() { _ = a.open("") }},
		entry{id: "earn", words: "Earn with this computer", do: a.earn})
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
	case isUsed(s):
		return inUse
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

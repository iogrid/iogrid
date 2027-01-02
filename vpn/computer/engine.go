// Package computer is the VPN for a whole computer, through a computer of the ioGrid network: everything that leaves the
// one comes out at the other. It is a service of the system. Whoever sits at the computer switches it on and off over a
// socket (socket.go); what differs between macOS, Windows and Linux stands behind system (system.go).
package computer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"sync"
	"time"
)

// Status is what the service says about itself: docs/contracts/vpn-computer-v1.md.
type Status struct {
	State       State   `json:"state"`
	Place       string  `json:"place"`
	Since       string  `json:"since"`
	Reason      Problem `json:"reason"`
	Used        uint64  `json:"used_bytes"`
	Free        uint64  `json:"free_bytes"`
	PaidUntil   string  `json:"paid_until"`
	Devices     int     `json:"devices"`
	MonthReason Problem `json:"month_reason"`
	Version     string  `json:"version"`
	// Closed: without the VPN nothing gets out here, as in a container.
	Closed bool `json:"closed"`
	// These are about the account of the person who asks, where there has to be one (account.go).
	SignedIn  bool   `json:"signed_in"`
	Device    string `json:"device"`
	Available string `json:"available"` // thousand-millionths of a GRID
	Price     string `json:"price_per_gb"`
	// WasOn: the VPN was on when a version came that asks for an account, and nobody has signed in since.
	WasOn bool `json:"was_on"`
	// Other is somebody else of this computer, whose VPN it is now. "": nobody stands in the way of the person who asks.
	Other Other `json:"other"`
}

// State is what the VPN is doing.
type State string

const (
	Off        State = "off"
	Connecting State = "connecting" // also while it finds another computer: then nothing passes beside the tunnel
	On         State = "on"
	Failed     State = "failed" // off, and there is a reason
)

// Engine holds the VPN. One loop compares what is wanted with what there is, and does the next step; nothing else
// changes the system. So there is one order of things, also when somebody changes their mind in the middle.
type Engine struct {
	sys  system
	ours *server
	gate *gate
	log  *log.Logger
	poke chan struct{}
	// isContainer: container.go says what is different there.
	isContainer bool
	// asksForAccount: account.go says what is different there.
	asksForAccount bool

	mu     sync.Mutex
	memory *memory
	wish   wish
	status Status
	asked  time.Time          // when our server was last asked for what is used
	stop   context.CancelFunc // ends what the loop does for the wish before
	// These are for an account: the balance, the connection that is on, and why our server has ended that one for good.
	purse   purse
	session string
	over    Problem
	paidAt  time.Time // when our server last said that a month is paid on the number (number.go)

	asking sync.Mutex // one question about what this computer has at a time. Before mu, and it may take long
	joined time.Time  // when our server was last asked with the codes; needs asking
	// shown are the devices of months that were full, and the code of each: the person chooses one to take off. Needs asking.
	shown map[string]string

	// These are for the loop alone.
	way       *way
	card      card
	isEnded   bool // our server has ended the way, because it has given another one
	isNew     bool // this computer may have come into another network
	disguised bool // what has worked last
	n         int  // the wish that these are about
	pause     time.Duration
	next      time.Time // not before that it tries again
	isAtPage  bool      // the last time this network wanted a sign-in first
	isStuck   bool      // the network could not be put back

	// What is below is about new versions of this program (update.go, handover.go).
	updates   *updates        // nil on a system that has none yet
	comes     chan *successor // for the loop
	mine      os.FileInfo     // the file that this program was started from
	before    *handover       // that this run is a part of
	isOpen    bool            // this version has come, and something may still be left to do
	shutUntil time.Time       // until then it does not let go: it was on under the version before
	isBare    bool            // it was on under the version before, and the firewall has not taken the rules that keep it shut
}

// wish is what the person wants. Each has a number, so that a late answer to an earlier one is not taken for this one's.
type wish struct {
	isOn  bool
	place string
	n     int
	// isKept: it has been on, or it waits for the network. From then on only the person ends it, and no failure.
	isKept bool
}

// New is the VPN of this computer. The folder keeps what it has to know after its next start.
func New(server, folder, version string, out *log.Logger) (*Engine, error) {
	s, err := thisSystem(folder)
	if err != nil {
		return nil, err
	}
	e, err := newEngine(s, newUpdates(folder), server, folder, version, out)
	if err == nil {
		e.askForAccount(runtime.GOOS != "darwin") // the app on a Mac shows nobody a month
	}
	return e, err
}

func newEngine(s system, u *updates, server, folder, version string, out *log.Logger) (*Engine, error) {
	self, _ := os.Executable()
	mine, _ := os.Stat(self)
	var before *handover
	isOpen, isBare := false, false
	if u != nil {
		before, isOpen = u.begin(version, s.boot(), self)
	}
	// What an earlier run has left behind comes first, before anything else can go wrong.
	tidy := s.release
	if before != nil && before.On {
		tidy = func() error { return s.(renewed).stay(before.Rules) }
	}
	if err := tidy(); err != nil {
		out.Print("cleaning up after the run before: ", err)
		if before != nil {
			isBare, before.On = before.On, false // everything is open now
		}
	}
	m, err := remember(memoryOf(folder))
	if err != nil {
		return nil, err
	}
	if m.aside != "" {
		out.Print("the file with the number of this computer could not be read. It has a new number now, and the file is kept: ", m.aside)
	}
	return &Engine{sys: s, ours: newServer(server, dialer(s)), gate: newGate(s, dialer(s)), log: out, poke: make(chan struct{}, 1), memory: m, shown: map[string]string{},
		updates: u, comes: make(chan *successor), mine: mine, before: before, isOpen: isOpen, isBare: isBare,
		status: Status{Version: version, State: Off, Place: m.Place, MonthReason: m.MonthReason}, stop: func() {}}, nil
}

// Run does everything until ctx ends. Then the network is as it was without the VPN.
func (e *Engine) Run(ctx context.Context) {
	e.resume()
	if e.updates != nil {
		go e.keepUp(ctx)
	}
	changes := e.sys.changes(ctx)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		e.step(ctx)
		e.mu.Lock()
		switch { // also where nobody looks
		case e.mayBePaid() && !e.isInTime():
			e.lookAfter(ctx, time.Minute)
		case !e.wish.isOn:
		case e.mayBePaid():
			e.lookAfter(ctx, time.Hour)
		case e.asksForAccount:
			e.lookAfter(ctx, time.Minute)
		case e.memory.Month != "":
			e.lookAfter(ctx, time.Hour) // the next month may be paid by now
		}
		e.mu.Unlock()
		var gone <-chan struct{}
		if e.way != nil {
			gone = e.way.wg.Wait()
		}
		looked := wall()
		select {
		case <-ctx.Done():
		case <-gone:
		case <-e.poke:
		case <-changes:
		case <-tick.C:
		case n := <-e.comes:
			n.said <- e.handOver(n)
		}
		if wall().Sub(looked) > nap {
			e.pause, e.next = 0, time.Time{} // the computer has slept, and somebody sits down at it now
		}
	}
	e.down()
	e.mu.Lock()
	defer e.mu.Unlock()
	// This was no accident: after an update it goes on.
	e.memory.Resumed = time.Time{}
	e.keep()
}

// resume goes on where the service was when it ended without being asked. Not twice in a short time: then something is
// wrong, and the person has their own internet rather than one that comes and goes.
func (e *Engine) resume() {
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.memory
	switch {
	case !m.On:
		return
	case e.asksForAccount && m.Account == nil && !e.mayBePaid():
		m.On, m.WasOn = false, true // it was on with the number, under a version that asked for nothing else
	case e.isContainer:
		e.want(true, m.Place)
	case m.Boot != e.sys.boot():
		m.On = false
	case e.before != nil:
		// Another version of this program, and the same run of the service.
		if b := e.before; b.On {
			e.status.Since, e.disguised = b.Since, b.Disguised
			e.shutUntil = time.Now().Add(shutFor - min(max(wall().Sub(b.At), 0), shutFor))
		}
		e.want(true, m.Place)
		e.wish.isKept = true
		if e.isBare {
			e.status.Reason = NoWayBeside // until it is on again, and the person sees it
		}
	case wall().Sub(m.Resumed) < 10*time.Minute:
		m.On, e.status.State, e.status.Reason = false, Failed, Interrupted
	default:
		m.Resumed = wall()
		e.want(true, m.Place)
		e.wish.isKept = true
	}
	e.keep()
}

// on switches the VPN on, or to another place. Without a place it takes the one of last time, or the nearest.
func (e *Engine) on(asks, place string) Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	if place == "" {
		place = e.memory.Place
	}
	if e.other(asks) == Uses {
		return e.says(asks) // whoever wants to take it over signs in
	}
	if e.asksForAccount && e.signedIn(asks) == nil && !e.mayBePaid() {
		e.goOff()
		e.keep()
		e.status.State, e.status.Reason = Failed, SignedOut
		return e.says(asks)
	}
	who := e.sits()
	// Somebody asks once more while the computer is on its own connection: it still is, and the next try begins now.
	if isBare := e.wish.isOn && e.status.Since == "" && e.status.Reason != ""; !isBare {
		if e.status.Reason = ""; e.wish.isOn && e.wish.place == place && e.memory.For == who {
			return e.says(asks) // it is there, or on its way
		}
	}
	e.want(true, place)
	e.memory.On, e.memory.Place, e.memory.Boot, e.memory.For, e.memory.Resumed = true, place, e.sys.boot(), who, time.Time{}
	e.keep()
	return e.says(asks)
}

func (e *Engine) off(asks string) Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.goOff()
	e.keep()
	return e.says(asks)
}

// goOff needs mu.
func (e *Engine) goOff() {
	if e.status.Reason = ""; e.wish.isOn {
		e.want(false, e.wish.place)
	} else {
		e.status.State = Off
	}
	e.memory.On = false
}

// want needs mu.
func (e *Engine) want(isOn bool, place string) {
	e.wish = wish{isOn: isOn, place: place, n: e.wish.n + 1, isKept: isOn && (e.isContainer || e.wish.isOn && e.wish.isKept)}
	if isOn {
		e.status.State, e.status.Place = Connecting, place
	}
	e.over = ""
	e.stop()
	e.wake()
}

// wake lets the loop look at once.
func (e *Engine) wake() {
	select {
	case e.poke <- struct{}{}:
	default:
	}
}

func (e *Engine) sits() string {
	if s, ok := e.sys.(sitter); ok {
		return s.sits()
	}
	return ""
}

// isForAnother: the one who sits here now has not asked for it, and would not know through whose computer everything goes,
// or it would be paid by somebody else.
func (e *Engine) isForAnother() bool {
	now := e.sits()
	e.mu.Lock()
	defer e.mu.Unlock()
	if now != "" && e.memory.For == "" { // nobody sat here when it was switched on
		e.memory.For = now
		e.keep()
	}
	a := e.memory.Account
	return now != "" && (e.memory.For != now || e.asksForAccount && a != nil && a.For != "" && a.For != now)
}

// keep needs mu.
func (e *Engine) keep() {
	if err := e.memory.save(); err != nil {
		e.log.Print("keeping what is wanted: ", err)
	}
}

// Status says how it is now, and asks our server for what is used if nobody has for a minute. The answer is in the next one.
func (e *Engine) Status(ctx context.Context, asks string) Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	pause := time.Minute
	if e.isContainer {
		pause = 10 * time.Minute // Docker asks all the time whether it is well
	}
	e.lookAfter(ctx, pause)
	return e.says(asks)
}

// lookAfter needs mu.
func (e *Engine) lookAfter(ctx context.Context, pause time.Duration) {
	if time.Since(e.asked) > pause {
		e.asked = time.Now()
		go e.look(ctx)
	}
}

// places asks our server where computers are on.
func (e *Engine) places(ctx context.Context) (Places, error) {
	there, err := e.ours.places(ctx)
	if err != nil {
		return Places{}, err
	}
	return list(there), nil
}

// step does what is missing for the wish.
func (e *Engine) step(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.mu.Lock()
	want := e.wish
	e.stop = cancel
	e.mu.Unlock()
	if want.n != e.n {
		e.n, e.pause, e.next = want.n, 0, time.Time{}
	}
	if want.isOn && e.way != nil && e.way.isGone() {
		// The firewall stays closed until there is another one, or none can be had.
		e.say(want, func(s *Status) { s.State = Connecting })
		e.way.wg.Close()
		e.way, e.isEnded, e.next = nil, false, time.Time{}
	}
	if !want.isOn {
		e.down()
		return
	}
	if e.isForAnother() {
		e.end(want, OtherPerson)
		return
	}
	if why := e.isOver(); why != "" {
		e.end(want, why)
		return
	}
	if e.waits(ctx, want) {
		return
	}
	isLost := true
	if e.way != nil {
		if err := e.follow(); err != nil {
			e.isNew = true
			e.say(want, func(s *Status) { s.State, s.Reason = Connecting, problem(err) })
			return
		}
		if e.isNew {
			e.isNew = false
			// One that has ended answers nobody, and says nothing about the network. seek finds out.
			if !e.isEnded && e.gate.isShut(ctx) {
				e.say(want, func(s *Status) { s.State = Connecting })
				// The page alone is not enough: where the tunnel answers all the same, nobody needs it.
				if !e.way.answers(ctx, e.disguised) && ctx.Err() == nil {
					e.letGo(want, SignIn)
					return
				}
			}
		}
		isLost = e.way.pulse.isLost(e.way.counters(), wall()) || e.isEnded
		isHere := want.place == e.way.asked
		if isHere && !isLost && wall().Before(e.way.ends) {
			e.say(want, func(s *Status) {
				if s.State != On {
					s.State, s.Reason = On, ""
				}
			})
			return
		}
		if isLost {
			e.say(want, func(s *Status) { s.State = Connecting })
		}
		if isHere && wall().Before(e.next) {
			return
		}
	}
	asking, isShut := ctx, func() bool { return false }
	if isLost {
		asking, isShut = e.gate.ask(ctx)
	}
	err := e.seek(ctx, asking, want.place)
	switch {
	case err == nil:
		e.arrived(want)
	case ctx.Err() != nil:
		// Another wish, or the end.
	default:
		e.log.Print("not there: ", fault(err))
		switch why := problem(err); {
		case why.endsAll():
			e.end(want, why)
		case isNetwork(why) && isShut():
			e.letGo(want, SignIn)
		case e.way != nil:
			e.failed(want, why)
		case want.isKept:
			e.letGo(want, why)
		default:
			e.end(want, why)
		}
	}
}

// say changes the status, unless there is another wish by now.
func (e *Engine) say(w wish, change func(*Status)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wish.n == w.n {
		change(&e.status)
	}
}

// seek finds a computer at the place, and sends everything through it as soon as it has answered. Until then nothing of
// this computer has changed. Asking is for the questions to our server: it may end before the rest.
func (e *Engine) seek(ctx, asking context.Context, place string) error {
	c, err := e.sys.card()
	if err != nil {
		return errors.Join(Offline, err)
	}
	wanted := place
	if place == "" || isCountry(place) {
		there, err := e.ours.places(asking)
		if err != nil {
			return err
		}
		if isCountry(place) {
			there = in(there, place)
		}
		if place = nearest(there, e.sys.zone); place == "" {
			return NobodyThere
		}
		wanted = cmp.Or(wanted, place)
	}
	if err := e.clearNumber(asking); err != nil {
		return err
	}
	me, err := e.me()
	if err != nil {
		return err
	}
	ask, err := newSecondKey()
	if err != nil {
		return err
	}
	got, err := e.ours.session(asking, me, place, ask.question())
	e.hears(me, got.balance, err)
	if problem(err) == ShareUsed && e.isPaidAfterAll(asking) {
		got, err = e.ours.session(asking, me, place, ask.question())
	}
	if err != nil {
		return err
	}
	// With its answer our server has ended the way before.
	turn := 1
	if e.way != nil {
		e.isEnded, turn = true, e.way.turn+1
	}
	var second []byte
	if got.secondKey != "" {
		// The other end has mixed it in already, and lets nobody in without it.
		if second, err = ask.mix(got.secondKey, got.peer, me.public()); err != nil {
			return err
		}
	}
	w, err := open(e.sys, c, got, turn, me.Key, second)
	if err != nil {
		return fmt.Errorf("a tunnel: %w", err)
	}
	if err = w.shake(ctx, e.disguised); err != nil {
		w.wg.Close()
		return err
	}
	// The rules of the firewall keep out what the other end sends by itself. So a tunnel says nothing more before its
	// rules go: here the one before, whose card stays until the new one has taken over.
	if e.way != nil {
		_ = e.way.wg.Down()
	}
	if err = e.sys.take(w.routes(c)); err != nil {
		w.wg.Close()
		err = fmt.Errorf("the routes: %w", err)
		if e.way != nil {
			err = errors.Join(err, e.sys.take(e.way.routes(e.card)))
		}
		return err
	}
	w.asked = wanted
	old := e.way
	e.way, e.card, e.isEnded, e.disguised, e.pause, e.next = w, c, false, w.out.wears.Load() != nil, 0, time.Time{}
	if old != nil {
		old.wg.Close()
	}
	return nil
}

func (e *Engine) arrived(w wish) {
	e.log.Printf("on, second key: %t, in disguise: %t", e.way.isDouble, e.disguised) // not where
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.status.Since == "" {
		e.status.Since = time.Now().UTC().Format(time.RFC3339)
	}
	e.session, e.over = e.way.id, ""
	if e.wish.n != w.n {
		return // the next step begins at once
	}
	e.wish.isKept = true
	if w.place == "" {
		e.wish.place, e.memory.Place = e.way.asked, e.way.asked
		e.keep()
	}
	e.status.State, e.status.Place, e.status.Reason = On, e.way.place, ""
}

// failed: it stays in the tunnel and looks on. A place that somebody wanted and that is not there is given up for the one
// before.
func (e *Engine) failed(w wish, why Problem) {
	e.later(20 * time.Second)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wish.n != w.n {
		return
	}
	if e.status.Reason = why; w.place != e.way.asked {
		e.wish = wish{isOn: true, place: e.way.asked, n: w.n + 1, isKept: true}
		e.memory.Place, e.status.Place = e.way.asked, e.way.place
		e.keep()
		if !e.isEnded {
			e.status.State = On
		}
	}
}

// later: each time it waits twice as long as before, and never longer than most.
func (e *Engine) later(most time.Duration) {
	e.pause = min(max(2*e.pause, 5*time.Second), most)
	e.next = wall().Add(e.pause)
}

// end: it is off without having been asked for that, because the first try has failed or somebody else sits here now. It
// says so before everything is open again.
func (e *Engine) end(w wish, why Problem) {
	e.mu.Lock()
	if e.wish.n != w.n {
		e.mu.Unlock()
		return
	}
	e.wish = wish{place: w.place, n: w.n + 1}
	e.status.State, e.status.Since, e.status.Reason, e.memory.On = Failed, "", why, false
	e.keep()
	e.mu.Unlock()
	e.down()
}

// follow goes along when the computer comes into another network, and takes back what somebody else has taken away.
func (e *Engine) follow() error {
	c, err := e.sys.card()
	if err != nil {
		return errors.Join(Offline, err)
	}
	r := e.way.routes(c)
	if c == e.card && e.sys.holds(r) {
		return nil
	}
	if err := e.sys.take(r); err != nil {
		return err
	}
	if c == e.card {
		return nil
	}
	if err := e.way.move(e.sys.tie(c)); err != nil {
		return err
	}
	e.card, e.way.pulse, e.next, e.isNew = c, pulse{}, time.Time{}, true
	e.log.Print("another network")
	return nil
}

// down puts everything back. It says first that nobody is protected any more.
func (e *Engine) down() {
	e.mu.Lock()
	e.status.Since, e.session = "", ""
	if e.wish.isOn {
		e.status.State = Connecting
	} else if e.status.Reason == "" {
		e.status.State = Off
	}
	e.mu.Unlock()
	// The tunnel first and its rules after it, as in seek. In between this computer has no internet.
	isOff := e.way != nil
	if isOff {
		e.way.wg.Close()
		e.way, e.isEnded = nil, false
	}
	// Also when there is no way: the last time something may have stayed. With nothing to do it does nothing.
	err := e.sys.release()
	if err != nil {
		e.log.Print("putting the network back: ", err)
	}
	if isOff {
		e.log.Print("off")
	}
	// Somebody who has switched it off and has no internet hears that too, until it is there again.
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.wish.isOn:
	case err != nil && e.status.Reason == "":
		e.status.State, e.status.Reason = Failed, Broken
	case err == nil && e.isStuck && e.status.Reason == Broken:
		e.status.State, e.status.Reason = Off, ""
	}
	e.isStuck = err != nil
}

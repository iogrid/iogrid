package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/iogrid/iogrid/vpn/computer"
	"github.com/iogrid/iogrid/vpn/earn"
)

// Earning is what the page "Earn with this computer" needs (docs/contracts/earn-computer-v1.md). It remembers no switch: each
// answer is what iogridd says at that moment.
type Earning struct {
	Daemon earn.Daemon
	// These are the functions of the package earn.
	Here        func() earn.Problem
	Open        func(ctx context.Context) []string
	Parts       func() []string
	IsReady     func(part string) bool
	IsAwaited   func() bool
	IsRemovable func() bool
	Off         func(ctx context.Context, part string) (earn.Modules, error)
	// Change does "iogrid-vpn earn ..." for the administrator, whom the system asks for.
	Change func(words []string, tell func(earn.Step)) error
	// Browse shows an address with a secret in it, which must not get onto a command line.
	Browse func(address string) error

	mu      sync.Mutex
	work    *work // one at a time
	trouble earn.Problem
	isOpen  []string // what our service has said last; nil before its first answer
	openAt  time.Time
	isAsked bool
}

// openStays is for how long an answer of our service counts.
const openStays = 30 * time.Second

type work struct {
	Part    string `json:"part,omitempty"`
	Step    string `json:"step"`
	Percent int    `json:"percent"`
}

// asking is a step of ours before those of the installation: the question for the administrator stands on the screen.
const asking = "ask"

var errDismissed = errors.New("the person has closed the question for the administrator")

type earnings struct {
	Can       bool          `json:"can"`
	Why       earn.Problem  `json:"why"`
	There     bool          `json:"there"`
	Awaited   bool          `json:"awaited"`
	Modules   *earn.Modules `json:"modules,omitempty"`
	Offers    []string      `json:"offers"`
	Ready     []string      `json:"ready"` // those of them for which a switch is enough
	Open      []string      `json:"open"`  // the parts that are open today; null: our service is being asked
	Work      *work         `json:"work,omitempty"`
	Trouble   earn.Problem  `json:"trouble"`
	Removable bool          `json:"removable"`
}

func (e *Earning) now(ctx context.Context) earnings {
	m, err := e.Daemon.Modules(ctx)
	is := earnings{There: err == nil, Can: true, Offers: []string{}, Ready: []string{}, Open: e.open(), Removable: e.IsRemovable()}
	if is.There {
		is.Modules = &m
	} else {
		is.Awaited = errors.Is(err, earn.ErrNotThere) && e.IsAwaited()
		is.Why = e.Here()
		is.Can = is.Why == ""
	}
	if is.Can {
		is.Offers = e.Parts()
		for _, part := range is.Offers {
			if is.There && e.IsReady(part) {
				is.Ready = append(is.Ready, part)
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	is.Work, is.Trouble = e.work, e.trouble
	return is
}

// open asks our service beside the page, which never waits for it.
func (e *Earning) open() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.isAsked && time.Since(e.openAt) >= openStays {
		e.isAsked = true
		go func() {
			now := e.Open(context.Background())
			e.mu.Lock()
			defer e.mu.Unlock()
			e.isOpen, e.openAt, e.isAsked = now, time.Now(), false
		}()
	}
	return e.isOpen
}

// order is what the page may say.
type order struct {
	Part    string `json:"part"`
	On      *bool  `json:"on"`
	Connect bool   `json:"connect"`
	Remove  bool   `json:"remove"`
}

func (e *Earning) serve(w http.ResponseWriter, r *http.Request) {
	if e == nil { // no part can be added on this system yet
		say(w, struct{}{})
		return
	}
	if r.Method == http.MethodPost {
		var o order
		err := json.NewDecoder(io.LimitReader(r.Body, mostLine)).Decode(&o)
		switch {
		case err == nil && o.On != nil && slices.Contains(e.Parts(), o.Part):
			e.turn(r.Context(), o.Part, *o.On)
		case err == nil && o.Connect:
			e.done(e.connect(r.Context()))
		case err == nil && o.Remove:
			e.begin("", nil, "remove")
		default:
			say(w, trouble{computer.NotUnderstood})
			return
		}
	}
	say(w, e.now(r.Context()))
}

// turn switches at the socket where that is enough. Whatever else there is to do needs the administrator.
func (e *Earning) turn(ctx context.Context, part string, isOn bool) {
	if !isOn {
		if _, err := e.Off(ctx, part); !errors.Is(err, earn.NotAllowed) {
			e.done(err)
			return
		}
		e.begin(part, nil, part, "off")
		return
	}
	// The page says "on" only for a part that is off. One that is on needs no word of our service.
	if !slices.Contains(e.open(), part) {
		e.done(earn.Coming)
		return
	}
	if e.IsReady(part) && !e.IsBusy() {
		if now, err := e.Daemon.Switch(ctx, part, true); err == nil {
			e.done(e.connectNew(ctx, now))
			return
		}
	}
	e.begin(part, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		now, err := e.Daemon.Modules(ctx)
		return errors.Join(err, e.connectNew(ctx, now))
	}, part, "on")
}

// connectNew opens the browser for a computer that is in no account yet, when this person may say in which one.
func (e *Earning) connectNew(ctx context.Context, now earn.Modules) error {
	if now.Connected || !now.Mine {
		return nil
	}
	return e.connect(ctx)
}

func (e *Earning) connect(ctx context.Context) error {
	address, err := e.Daemon.Connect(ctx)
	if err != nil {
		return err
	}
	return e.Browse(address)
}

// begin lets the administrator do it. The page sees how far that is.
func (e *Earning) begin(part string, after func() error, words ...string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.work != nil {
		return
	}
	e.work, e.trouble = &work{Part: part, Step: asking}, ""
	go func() {
		err := e.Change(words, func(s earn.Step) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.work = &work{part, s.Step, s.Percent}
		})
		e.mu.Lock()
		e.work = nil
		e.mu.Unlock()
		if err == nil && after != nil {
			err = after()
		}
		e.done(err)
	}()
}

func (e *Earning) done(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.trouble = ""
	if err != nil && !errors.Is(err, errDismissed) {
		log.Print("earn: ", err)
		e.trouble = earn.Of(err)
	}
}

// IsBusy: something is being added or taken away.
func (e *Earning) IsBusy() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.work != nil
}

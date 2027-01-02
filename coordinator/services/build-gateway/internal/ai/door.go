package ai

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	mathrand "math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// Computer is what the door has to know of a computer before a customer's words go there.
type Computer struct {
	Owner string // he earns 85 % of what is charged
	// Checked by ioGrid, and its owner has agreed. No other computer gets a call, whatever the queue has put there.
	Checked bool
}

// Options are what the door is made of.
type Options struct {
	Logger    *slog.Logger
	Customers auth.Validator
	Directory programs.Directory
	Lines     line.Lines
	Ledger    Ledger
	Computer  func(ctx context.Context, providerID string) (Computer, error)
	// Workspace is ioGrid's own, which the programs with the models belong to.
	Workspace string
	// Programs has the programs of each model that is offered.
	Programs map[string][]string
	// OnlyOn has, for a workspace, the only computers that its calls may go to. The calls of one that is not in it go
	// to none: nobody's words reach somebody's computer because a setting was forgotten.
	OnlyOn map[string][]string
	// Tally counts how the calls end. Without one nothing is counted.
	Tally *Tally
}

// Door answers the calls.
type Door struct {
	Options
	whole     time.Duration // a test has less time
	mu        sync.Mutex
	seats     map[string]seat // by run
	bytes     int64           // of the bodies in memory (room.go)
	site      int64           // those of them with a key from the website
	shares    map[string]int64
	computers map[string]known
	longest   map[string]takes // by computer and model
	paying    map[string]paying
}

type known struct {
	Computer
	at time.Time
}

// paying is what a customer hears before his call is read: nil, or that he has nothing to pay with.
type paying struct {
	no    *failure
	until time.Time
}

// takes is how long a sound may be for a computer that takes no longer ones.
type takes struct {
	most time.Duration
	at   time.Time
}

func New(o Options) *Door {
	return &Door{Options: o, whole: whole, seats: map[string]seat{}, shares: map[string]int64{}, computers: map[string]known{}, longest: map[string]takes{}, paying: map[string]paying{}}
}

// Mount attaches the routes. Whoever sends or takes nothing for idle is not waited for.
func (d *Door) Mount(r chi.Router) {
	r = r.With(sharedserver.IdleLimit(idle))
	r.Post("/v1/ai/chat/completions", d.chat)
	r.Post("/v1/ai/audio/transcriptions", d.transcribe)
	r.Post("/v1/ai/audio/speech", d.speak)
	r.Get("/v1/ai/models", d.models)
}

const (
	maxQuestion = 8 << 20  // of a question, and of an answer
	maxSound    = 25 << 20 // of a sound to write down

	// attempts at another copy, when the first one goes away before it answers. A question changes nothing
	// anywhere, so it may be asked twice; a request to a customer's own program may not.
	attempts = 2

	idle = 30 * time.Second
)

func (d *Door) customer(r *http.Request) (auth.Identity, *failure) {
	who, err := d.Customers.Validate(auth.From(r), auth.ExtractAPIKey(r))
	if errors.Is(err, auth.ErrInvalidKey) {
		return who, noKey
	}
	if err != nil {
		d.Logger.WarnContext(r.Context(), "a key cannot be judged now, so its call is refused", "error", err.Error())
		return who, noLedger
	}
	return who, nil
}

// caller is the customer of a call for an answer. Nothing of a call is read, or kept in memory, for one whom no
// computer is named for, or who has nothing to pay with.
func (d *Door) caller(r *http.Request) (auth.Identity, *failure) {
	who, no := d.customer(r)
	if no == nil {
		no = d.nobodyFor(r.Context(), who)
	}
	if no == nil {
		no = d.pays(r.Context(), who)
	}
	return who, no
}

// pays asks for the credit of a key from the website: all of these keys share a part of the memory. A yes counts for
// 30 seconds. It says only that there is something, because nobody knows yet what the call can cost: Begin decides.
func (d *Door) pays(ctx context.Context, who auth.Identity) *failure {
	if who.Given {
		return nil
	}
	customer := who.WorkspaceID + "/" + who.UserID
	d.mu.Lock()
	had := d.paying[customer]
	d.mu.Unlock()
	if time.Now().Before(had.until) {
		return had.no
	}
	a, err := d.Ledger.Account(ctx, who.WorkspaceID)
	if err != nil {
		// Not let through: Begin asks the same billing-svc and would refuse the call then, with its body in memory.
		d.Logger.WarnContext(ctx, "the credit cannot be asked for, so a call is refused before it is read", "error", err.Error())
		return noLedger
	}
	now := paying{until: time.Now().Add(30 * time.Second)}
	if (a.Frozen || a.Available <= 0) && !d.hasOneOf(ctx, who) {
		// For a moment, so that a loop does not ask for each of its calls. Who has just paid notices nothing.
		now = paying{nothing(a), time.Now().Add(time.Second)}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	maps.DeleteFunc(d.paying, func(_ string, p paying) bool { return !time.Now().Before(p.until) })
	d.paying[customer] = now
	return now.no
}

// hasOneOf says whether one of the computers for this workspace is the customer's own: a call there is free.
func (d *Door) hasOneOf(ctx context.Context, who auth.Identity) bool {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	return slices.ContainsFunc(d.OnlyOn[strings.ToLower(who.WorkspaceID)], func(id string) bool {
		pc, err := d.computer(ctx, id)
		return err == nil && pc.Owner != "" && strings.EqualFold(pc.Owner, who.UserID)
	})
}

func (d *Door) nobodyFor(ctx context.Context, who auth.Identity) *failure {
	if len(d.OnlyOn[strings.ToLower(who.WorkspaceID)]) > 0 {
		return nil
	}
	d.Logger.ErrorContext(ctx, "a workspace gets no answers for AI: no computers are named for it", "workspace_id", who.WorkspaceID)
	return noComputers
}

func (d *Door) model(name string, kind Kind) (Model, *failure) {
	// A client asks with an empty body whether somebody is here, and takes a 404 for "nobody".
	if name == "" {
		return Model{}, bad("model is missing.")
	}
	m, ok := find(name)
	if ok && m.Kind != kind && len(d.Programs[name]) > 0 {
		return m, bad("The model " + name + " is not for this address: it is for " + string(m.Kind) + ".")
	}
	if !ok || len(d.Programs[name]) == 0 {
		return m, &failure{status: http.StatusNotFound, code: "model_not_found", message: "ioGrid has no such model."}
	}
	return m, nil
}

func unread(err error) *failure {
	if errors.Is(err, errNoRoom) {
		return full
	}
	switch status := sharedserver.BodyStatus(err); status {
	case http.StatusRequestEntityTooLarge:
		return &failure{status: status, code: "too_large", message: "The request is too large. A question may have 8 MB, a sound 25 MB."}
	case http.StatusRequestTimeout:
		return &failure{status: status, code: "too_slow", message: "The request took too long to arrive."}
	}
	return bad("The request cannot be read.")
}

// call is one call of a customer that is right in itself.
type call struct {
	who         auth.Identity
	model       Model
	units       int // the most that it can cost
	path        string
	contentType string
	body        []byte
	within      time.Duration
	atLeast     time.Duration // so long is the sound; 0: nobody knows before it is read
}

// answer is what a copy says. end has to be called, with how it ended (tally.go) and what is charged: 0 for a call that failed.
type answer struct {
	*http.Response
	begun func() // the first word or the first piece of sound is there
	end   func(how string, units int)
}

// tillItsEnd says when the last byte has been read.
type tillItsEnd struct {
	io.ReadCloser
	over func()
}

func (t *tillItsEnd) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		t.over()
	}
	return n, err
}

// refuse says no before the call has gone to a computer.
func (d *Door) refuse(w http.ResponseWriter, r *http.Request, kind Kind, no *failure) {
	d.Tally.refused(kind, no)
	no.refuse(w, r)
}

// ask sends the call to a copy, and counts how it ends. The time is the customer's: from when his call is here.
func (d *Door) ask(ctx context.Context, c call) (*answer, *failure) {
	came := time.Now()
	a, no := d.reach(ctx, c)
	if no != nil {
		if ctx.Err() != nil {
			d.Tally.count(c.model.Kind, hungUp, 0, 0)
		} else {
			d.Tally.refused(c.model.Kind, no)
		}
		return nil, no
	}
	var first time.Duration
	a.begun = func() { first = time.Since(came) }
	end := a.end
	a.end = func(how string, units int) {
		if units == 0 && ctx.Err() != nil {
			how = hungUp // whoever goes away breaks his call off himself
		}
		d.Tally.count(c.model.Kind, how, first, time.Since(came))
		end(how, units)
	}
	return a, nil
}

// reach sends the call to the copy that suits the workspace best, see seat.
func (d *Door) reach(ctx context.Context, c call) (*answer, *failure) {
	tried := map[string]bool{}
	var last *failure
	for left := attempts; left > 0; {
		run, owner, no := d.pick(ctx, c, tried)
		if no != nil {
			// One that could do it is at work, so it is worth to come again, also when another one has just broken
			// off. Or those that are left take a longer sound than the last.
			better := last != nil && (no == full || last.longest > 0 && no.longest > last.longest)
			if last != nil && !better {
				no = last
			}
			return nil, no
		}
		tried[run.ID] = true
		a, no, again := d.try(ctx, c, run, owner)
		switch {
		case no == nil:
			return a, nil
		case no.longest > 0:
			// It has not worked on it, so this is no attempt. Whoever takes no more than that is not asked.
			c.atLeast = max(c.atLeast, no.longest+1)
			if last == nil || last.longest > 0 && last.longest < no.longest {
				last = no
			}
			continue
		}
		left--
		if !again || ctx.Err() != nil {
			return nil, no
		}
		if last != full { // that one could do it, also when another one breaks off after it
			last = no
		}
	}
	return nil, last
}

func (d *Door) pick(ctx context.Context, c call, tried map[string]bool) (programs.Run, string, *failure) {
	runs, owners, no := d.fit(ctx, c, tried)
	if no != nil {
		return programs.Run{}, "", no
	}
	best, ok := d.sit(c.who.WorkspaceID, c.model.AtOnce, runs)
	if !ok {
		return best, "", full
	}
	return best, owners[best.ID], nil
}

// fit returns the copies that a call may go to, with the owner of the computer of each, in no order.
func (d *Door) fit(ctx context.Context, c call, tried map[string]bool) ([]programs.Run, map[string]string, *failure) {
	m := c.model
	if no := d.nobodyFor(ctx, c.who); no != nil {
		return nil, nil, no
	}
	runs := d.readyRuns(ctx, c.who.WorkspaceID, m)
	var left []string
	for _, run := range runs {
		if !tried[run.ID] {
			left = append(left, run.ProviderID)
		}
	}
	d.Lines.Await(ctx, left...)
	mathrand.Shuffle(len(runs), func(i, j int) { runs[i], runs[j] = runs[j], runs[i] })
	owners := map[string]string{}
	var longest time.Duration // of those for which it is too long
	for _, run := range runs {
		if tried[run.ID] || !d.Lines.Alive(run.ProviderID) {
			continue
		}
		switch pc, err := d.computer(ctx, run.ProviderID); {
		case err != nil:
			d.Logger.WarnContext(ctx, "a computer with a model gets no calls: it is not known", "provider_id", run.ProviderID, "error", err.Error())
		case !pc.Checked || pc.Owner == "":
			d.Logger.ErrorContext(ctx, "a computer with a model gets no calls: ioGrid has not checked it, or its owner has not agreed to the terms", "provider_id", run.ProviderID)
		default:
			if most := d.takes(run.ProviderID, m); most > 0 && most < c.atLeast {
				longest = max(longest, most)
				continue
			}
			owners[run.ID] = pc.Owner
		}
	}
	if len(owners) == 0 {
		if longest > 0 {
			return nil, nil, tooLong(longest)
		}
		return nil, nil, nobody
	}
	return slices.DeleteFunc(runs, func(r programs.Run) bool { return owners[r.ID] == "" }), owners, nil
}

// says keeps what a computer says about the longest sound that it takes, and returns it. A computer that takes
// as long ones as any says nothing: 0.
func (d *Door) says(provider string, m Model, h http.Header) time.Duration {
	if m.Kind != Transcript {
		return 0
	}
	n, err := strconv.ParseUint(h.Get(longestSound), 10, 12)
	most := time.Duration(n) * time.Second
	d.mu.Lock()
	defer d.mu.Unlock()
	if err != nil || most == 0 {
		delete(d.longest, provider+"/"+m.Name)
		return 0
	}
	d.longest[provider+"/"+m.Name] = takes{most, time.Now()}
	return most
}

// takes is what says has kept, for an hour: a computer may have measured itself anew.
func (d *Door) takes(provider string, m Model) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.longest[provider+"/"+m.Name]; ok && time.Since(t.at) < time.Hour {
		return t.most
	}
	return 0
}

// computer asks once a minute. While nobody answers, the last answer counts for ten.
func (d *Door) computer(ctx context.Context, id string) (Computer, error) {
	d.mu.Lock()
	had, ok := d.computers[id]
	d.mu.Unlock()
	if ok && time.Since(had.at) < time.Minute {
		return had.Computer, nil
	}
	now, err := d.Computer(ctx, id)
	if err != nil {
		if ok && time.Since(had.at) < 10*time.Minute {
			return had.Computer, nil
		}
		return Computer{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.computers[id] = known{now, time.Now()}
	return now, nil
}

// try makes the call at one copy. again: another copy may be asked.
func (d *Door) try(ctx context.Context, c call, run programs.Run, owner string) (_ *answer, no *failure, again bool) {
	id := newID()
	free, err := d.Ledger.Begin(ctx, Charge{
		Call: id, Workspace: c.who.WorkspaceID, Key: c.who.KeyName, OrderedBy: c.who.UserID,
		Run: run.ID, Provider: run.ProviderID, Owner: owner, Units: c.units,
	})
	if err != nil {
		d.leave(run.ID, c.who.WorkspaceID, false)
		if no := (*credit.Refusal)(nil); !errors.As(err, &no) {
			d.Logger.ErrorContext(ctx, "the ledger does not answer, so there is no answer either", "call", id, "error", err.Error())
			// It may have heard the question. Then this gives the credit back.
			_ = d.Ledger.End(context.WithoutCancel(ctx), id, c.who.WorkspaceID, 0)
		}
		return nil, refusedBy(err), false
	}
	began := time.Now()
	within, cancel := context.WithTimeout(ctx, c.within)
	var resp *http.Response
	var once, left sync.Once
	leave := func(failed bool) { left.Do(func() { d.leave(run.ID, c.who.WorkspaceID, failed) }) }
	finish := func(units int, how string) {
		once.Do(func() {
			cancel()
			// A customer who has gone is no fault of the copy.
			leave(ctx.Err() == nil && (resp == nil || resp.StatusCode >= http.StatusInternalServerError))
			if !free {
				d.charge(ctx, id, c.who.WorkspaceID, units)
			}
			d.Logger.InfoContext(ctx, "a call for AI", "call", id, "model", c.model.Name, "how", how, "units", units, "free", free,
				"ms", time.Since(began).Milliseconds())
		})
	}
	req, err := http.NewRequestWithContext(within, http.MethodPost, "http://localhost"+c.path, bytes.NewReader(c.body))
	if err != nil {
		finish(0, "no request")
		return nil, broken, false
	}
	req.Header.Set("Content-Type", c.contentType)
	req.Header.Set(forWhom, mark(run.ID, c.who.WorkspaceID))
	resp, err = d.Lines.Do(within, run.ProviderID, run.ID, req)
	if err != nil {
		finish(0, "gone")
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return nil, late, false
		case errors.Is(err, line.ErrBusy):
			return nil, full, true
		case errors.Is(err, line.ErrNoRun): // its model has just ended
			return nil, nobody, true
		}
		return nil, broken, true
	}
	if resp.StatusCode < 300 {
		d.says(run.ProviderID, c.model, resp.Header)
		// With its last byte the copy is free, and only then the customer has all of the answer. Later, his next
		// question could find the copy still taken by this one.
		resp.Body = &tillItsEnd{resp.Body, func() { leave(false) }}
		return &answer{Response: resp, end: func(how string, units int) {
			_ = resp.Body.Close()
			finish(units, how)
		}}, nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	said := message(resp.Body)
	finish(0, "status "+strconv.Itoa(resp.StatusCode)) // not its text, which is the computer's
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable, resp.StatusCode == http.StatusTooManyRequests:
		return nil, full, true
	case resp.StatusCode == http.StatusGatewayTimeout: // it has worked on it for as long as we wait
		return nil, late, false
	case resp.StatusCode == http.StatusBadRequest && said != "":
		if resp.Header.Get(longestSound) != "" {
			if most := d.says(run.ProviderID, c.model, resp.Header); most > 0 {
				return nil, tooLong(most), true
			}
		}
		return nil, bad(said), false
	}
	return nil, broken, true
}

// howLong gives the customer what the computer says about its own work: how long it took without the way and
// without the calls before it, and on what. It is the word of somebody's computer, so nothing else passes.
func howLong(to, from http.Header) {
	for _, name := range []string{"Iogrid-Compute-Ms", "Iogrid-First-Sound-Ms"} {
		if ms, err := strconv.ParseUint(from.Get(name), 10, 31); err == nil {
			to.Set(name, strconv.FormatUint(ms, 10))
		}
	}
	switch on := from.Get("Iogrid-Computed-On"); on {
	case "graphics", "neural-engine":
		to.Set("Iogrid-Computed-On", on)
	}
}

// message is the sentence in an error of a model. It is for the customer and goes into no log: it may repeat
// his own words.
func message(body io.Reader) string {
	raw, err := io.ReadAll(io.LimitReader(body, 64<<10))
	if err != nil {
		return ""
	}
	var said struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &said) != nil {
		return ""
	}
	var inner struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(said.Error, &inner) == nil {
		return inner.Message
	}
	var text string
	_ = json.Unmarshal(said.Error, &text)
	return text
}

// charge tells the ledger what a call has used. The customer has his answer already, so it is tried for some
// seconds; the ledger takes it once.
func (d *Door) charge(ctx context.Context, id, workspace string, units int) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()
	var err error
	for pause := 100 * time.Millisecond; ; pause *= 3 {
		err = d.Ledger.End(ctx, id, workspace, units)
		if no := (*credit.Refusal)(nil); err == nil || errors.As(err, &no) {
			break
		}
		select {
		case <-time.After(pause):
			continue
		case <-ctx.Done():
		}
		break
	}
	if err != nil {
		// The ledger gives the credit back when it hears nothing for half an hour.
		d.Logger.ErrorContext(ctx, "a call for AI could not be charged", "call", id, "units", units, "error", err.Error())
	}
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // it never returns an error
	return hex.EncodeToString(b)
}

// writer gives an answer to the customer piece by piece.
type writer struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func pieces(w http.ResponseWriter) writer { return writer{w, http.NewResponseController(w)} }

// Write sends a piece at once. An error says that the customer has gone, or takes nothing any more.
func (w writer) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err != nil {
		return n, err
	}
	if err := w.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return n, err
	}
	// The limit was for this piece. A model may be silent for longer, and HTTP/2 would end the call then.
	_ = w.rc.SetWriteDeadline(time.Time{})
	return n, nil
}

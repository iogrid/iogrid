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
	// Checked by ioGrid. No other computer gets a call, whatever the queue has put there.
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
	// OnlyOn has, for a workspace, the only computers that its calls may go to. One that is not in it uses every
	// computer that ioGrid has checked.
	OnlyOn map[string][]string
}

// Door answers the calls.
type Door struct {
	Options
	mu        sync.Mutex
	open      map[string]int // calls that a run has now
	bytes     int64          // of the bodies in memory
	computers map[string]known
}

type known struct {
	Computer
	at time.Time
}

func New(o Options) *Door {
	return &Door{Options: o, open: map[string]int{}, computers: map[string]known{}}
}

// Mount attaches the three routes. Whoever sends or takes nothing for idle is not waited for.
func (d *Door) Mount(r chi.Router) {
	r = r.With(sharedserver.IdleLimit(idle))
	r.Post("/v1/ai/chat/completions", d.chat)
	r.Post("/v1/ai/audio/transcriptions", d.transcribe)
	r.Post("/v1/ai/audio/speech", d.speak)
}

const (
	maxQuestion = 8 << 20  // of a question, and of an answer
	maxSound    = 25 << 20 // of a sound to write down
	// maxBodies is what all bodies together may take of the memory of this process.
	maxBodies = 160 << 20

	// attempts at another copy, when the first one goes away before it answers. A question changes nothing
	// anywhere, so it may be asked twice; a request to a customer's own program may not.
	attempts = 2

	idle = 30 * time.Second
)

func (d *Door) customer(r *http.Request) (auth.Identity, *failure) {
	who, err := d.Customers.Validate(r.Context(), auth.ExtractAPIKey(r))
	if errors.Is(err, auth.ErrInvalidKey) {
		return who, noKey
	}
	if err != nil {
		return who, noLedger
	}
	return who, nil
}

func (d *Door) model(name string, kind Kind) (Model, *failure) {
	m, ok := find(name)
	if ok && m.Kind != kind && len(d.Programs[name]) > 0 {
		return m, bad("The model " + name + " is not for this address: it is for " + string(m.Kind) + ".")
	}
	if !ok || len(d.Programs[name]) == 0 {
		return m, &failure{status: http.StatusNotFound, code: "model_not_found", message: "ioGrid has no such model."}
	}
	return m, nil
}

// room keeps memory for a body of this length, or of the most it may have when nobody says it.
func (d *Door) room(length, most int64) (free func(), no *failure) {
	if length < 0 || length > most {
		length = most
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.bytes+length > maxBodies {
		return nil, full
	}
	d.bytes += length
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.bytes -= length
	}, nil
}

func unread(err error) *failure {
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
}

// answer is what a copy says. end has to be called, with what is charged: 0 for a call that failed.
type answer struct {
	*http.Response
	end func(units int)
}

// ask sends the call to the copy with the fewest open ones.
func (d *Door) ask(ctx context.Context, c call) (*answer, *failure) {
	tried := map[string]bool{}
	var last *failure
	for range attempts {
		run, owner, no := d.pick(ctx, c, tried)
		if no != nil {
			if last != nil {
				no = last
			}
			return nil, no
		}
		tried[run.ID] = true
		a, no, again := d.try(ctx, c, run, owner)
		if no == nil {
			return a, nil
		}
		if last = no; !again || ctx.Err() != nil {
			return nil, no
		}
	}
	return nil, last
}

// copies are the runs of a model that the calls of a workspace may go to, as far as they are known. The computers are
// not checked yet.
func (d *Door) copies(ctx context.Context, workspace, model string) (runs []programs.Run, err error) {
	for _, program := range d.Programs[model] {
		some, wrong := d.Directory.Ready(ctx, d.Workspace, program)
		runs, err = append(runs, some...), errors.Join(err, wrong)
	}
	if only, bound := d.OnlyOn[strings.ToLower(workspace)]; bound {
		runs = slices.DeleteFunc(runs, func(r programs.Run) bool { return !slices.Contains(only, strings.ToLower(r.ProviderID)) })
	}
	return runs, err
}

// owner is the owner of the computer of a run, "" when it gets no calls.
func (d *Door) owner(ctx context.Context, run programs.Run) string {
	switch pc, err := d.computer(ctx, run.ProviderID); {
	case err != nil:
		d.Logger.WarnContext(ctx, "a computer with a model gets no calls: it is not known", "provider_id", run.ProviderID, "error", err.Error())
	case !pc.Checked || pc.Owner == "":
		d.Logger.ErrorContext(ctx, "a computer with a model gets no calls: ioGrid has not checked it", "provider_id", run.ProviderID)
	default:
		return pc.Owner
	}
	return ""
}

// Copy is a run that the calls of a customer may go to.
type Copy struct {
	programs.Run
	Owner string // of its computer
}

// IsDirect says whether the calls for a model may also go to its computers directly. A computer counts them there, and
// it can do that for answers and for speech.
func (d *Door) IsDirect(model string) bool {
	m, ok := find(model)
	return ok && (m.Kind == Chat || m.Kind == Speech) && len(d.Programs[model]) > 0
}

// Copies are the runs of a model for the calls of a workspace, by the same rules as those over the door. With an error
// some may be missing, so there are none.
func (d *Door) Copies(ctx context.Context, workspace, model string) ([]Copy, error) {
	runs, err := d.copies(ctx, workspace, model)
	if err != nil {
		return nil, err
	}
	var all []Copy
	for _, run := range runs {
		if owner := d.owner(ctx, run); owner != "" {
			all = append(all, Copy{run, owner})
		}
	}
	return all, nil
}

func (d *Door) pick(ctx context.Context, c call, tried map[string]bool) (programs.Run, string, *failure) {
	m := c.model
	runs, err := d.copies(ctx, c.who.WorkspaceID, m.Name)
	if err != nil {
		d.Logger.ErrorContext(ctx, "the copies of a model are not known", "model", m.Name, "error", err.Error())
	}
	var left []string
	for _, run := range runs {
		if !tried[run.ID] {
			left = append(left, run.ProviderID)
		}
	}
	d.Lines.Await(ctx, left...)
	mathrand.Shuffle(len(runs), func(i, j int) { runs[i], runs[j] = runs[j], runs[i] })
	owners := map[string]string{}
	for _, run := range runs {
		if tried[run.ID] || !d.Lines.Alive(run.ProviderID) {
			continue
		}
		if owner := d.owner(ctx, run); owner != "" {
			owners[run.ID] = owner
		}
	}
	if len(owners) == 0 {
		return programs.Run{}, "", nobody
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	best := programs.Run{}
	for _, run := range runs {
		if owners[run.ID] != "" && d.open[run.ID] < m.AtOnce && (best.ID == "" || d.open[run.ID] < d.open[best.ID]) {
			best = run
		}
	}
	if best.ID == "" {
		return best, "", full
	}
	d.open[best.ID]++
	return best, owners[best.ID], nil
}

func (d *Door) release(run string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.open[run]--; d.open[run] <= 0 {
		delete(d.open, run)
	}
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
		d.release(run.ID)
		if no := (*credit.Refusal)(nil); !errors.As(err, &no) {
			d.Logger.ErrorContext(ctx, "the ledger does not answer, so there is no answer either", "call", id, "error", err.Error())
			// It may have heard the question. Then this gives the credit back.
			_ = d.Ledger.End(context.WithoutCancel(ctx), id, c.who.WorkspaceID, 0)
		}
		return nil, refusedBy(err), false
	}
	began := time.Now()
	within, cancel := context.WithTimeout(ctx, c.within)
	var once sync.Once
	finish := func(units int, how string) {
		once.Do(func() {
			cancel()
			d.release(run.ID)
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
	resp, err := d.Lines.Do(within, run.ProviderID, run.ID, req)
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
		return &answer{resp, func(units int) {
			_ = resp.Body.Close()
			finish(units, "answered")
		}}, nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	said := message(resp.Body)
	finish(0, "status "+strconv.Itoa(resp.StatusCode)) // not its text, which is the computer's
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable, resp.StatusCode == http.StatusTooManyRequests:
		return nil, full, true
	case resp.StatusCode == http.StatusBadRequest && said != "":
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

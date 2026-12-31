// Package signinhelp lets an iPhone ask the Mac of its own person for help with signing in
// (docs/contracts/sign-in-help-v1.md). The Mac checks who asks, and only this iPhone can read the answer. ioGrid is
// the way between them: it repeats no question, and no log, trace or metric says which Mac was asked, or by whom.
package signinhelp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

const (
	// maxQuestion is the most that a question has, and maxAnswer an answer.
	maxQuestion = 1 << 10
	maxAnswer   = 8 << 10
	// A question has questionWithin to arrive, and then the Mac has answerWithin: 15 s in all.
	questionWithin = 3 * time.Second
	answerWithin   = 12 * time.Second

	paths    = "/v1/sign-in-help/{place}/"
	findPath = "/v1/sign-in-help/find"
	words    = "application/json"
)

// kinds is what a Mac answers to each question. An iPhone asks ioGrid for a Mac, and never one for letIn itself.
var kinds = map[string]string{"join": words, "ask": "application/octet-stream", letIn: words}

// LargerBodies is for the server's option of this name: the door counts for itself, also in a body that does not
// say its length. Nobody holds more than maxQuestion here, and nobody for longer than questionWithin.
var LargerBodies = map[string]int64{
	"POST " + paths + "join": sharedserver.OwnSize, "POST " + paths + "ask": sharedserver.OwnSize, "POST " + findPath: sharedserver.OwnSize,
}

// codes are the refusals of a Mac.
var codes = map[int]string{
	http.StatusBadRequest:      "bad_question",
	http.StatusForbidden:       "not_let_in",
	http.StatusConflict:        "clock",
	http.StatusLocked:          "off",
	http.StatusUpgradeRequired: "macos",
	http.StatusTooManyRequests: "enough",
	http.StatusBadGateway:      "mac_failed",
}

// answer is what the iPhone gets. code is what the log says about it.
type answer struct {
	status     int
	code, kind string
	body       []byte
	retryAfter string // in seconds, "" when it does not say so
}

func refusal(status int, code, message string) answer {
	body, _ := json.Marshal(map[string]any{"error": map[string]string{"code": code, "message": message}})
	return answer{status: status, code: code, kind: words, body: body}
}

// The refusals of ours.
var (
	macGone   = refusal(http.StatusServiceUnavailable, "mac_gone", "Your Mac sleeps, is off, or does not help any more. Wake it up.")
	enough    = refusal(http.StatusTooManyRequests, "enough", "That was too often. Try again in ten minutes.")
	macFailed = refusal(http.StatusBadGateway, "mac_failed", "Your Mac could not say it.")
)

func (a answer) write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", a.kind)
	w.Header().Set("Cache-Control", "no-store")
	if a.retryAfter != "" {
		w.Header().Set("Retry-After", a.retryAfter)
	}
	w.WriteHeader(a.status)
	_, _ = w.Write(a.body)
}

// Door answers the questions.
type Door struct {
	log     *slog.Logger
	lines   line.Lines
	limit   limiter
	guesses limiter // for places that nobody has: a flood of them shuts out no iPhone whose Mac is there
	unknown sharedserver.UnknownCallers
	finder  finder // for iPhones that look for a Mac by themselves
}

// New makes one. Only an iPhone that comes with one of the tickets, or with a pass, finds a Mac by itself.
func New(log *slog.Logger, lines line.Lines, tickets Tickets, passes Passes, phones Phones) *Door {
	return &Door{log: log, lines: lines, finder: finder{tickets: tickets, passes: passes, phones: phones}}
}

// Mount attaches the routes.
func (d *Door) Mount(r chi.Router) { mount(r, d.serve, d.find) }

// Off attaches them where this is not switched on: no Mac can be asked.
func Off(r chi.Router) {
	mount(r, func(w http.ResponseWriter, _ *http.Request, _ string) { macGone.write(w) },
		func(w http.ResponseWriter, _ *http.Request) { noneFree.write(w) })
}

// mount gives each question questionWithin to arrive, whatever becomes of it: the server reads what a refusal has
// left of it before it sends the refusal, and closes the connection when that comes too late. It ends this limit
// itself with the last byte. Nobody else may: without it the server waits for the rest for ever.
func mount(r chi.Router, serve func(w http.ResponseWriter, r *http.Request, what string), find http.HandlerFunc) {
	soon := func(then http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(questionWithin)) // a test's recorder has none
			then(w, r)
		}
	}
	for _, what := range []string{"join", "ask"} {
		r.Post(paths+what, soon(func(w http.ResponseWriter, r *http.Request) { serve(w, r, what) }))
	}
	r.Post(findPath, soon(find))
}

func (d *Door) serve(w http.ResponseWriter, r *http.Request, what string) {
	who := sharedserver.Caller(sharedserver.ClientIP(r.Header, r.RemoteAddr))
	if who == "" {
		d.unknown.Seen(d.log, r.RemoteAddr)
	}
	limit := &d.limit
	if !d.lines.Helps(chi.URLParam(r, "place")) {
		limit = &d.guesses
	}
	if !d.may(limit, who) {
		enough.write(w)
		return
	}
	a := d.ask(w, r, what)
	d.log.Info("a question for help with signing in", slog.String("ended", a.code))
	a.write(w)
}

// may counts one more question of this caller, and says whether it is not one too many.
func (d *Door) may(limit *limiter, who string) bool {
	ok, first := limit.allow(who)
	if first {
		d.log.Warn("so many questions for help with signing in come from one address, or in all, that some are refused in this minute")
	}
	return ok
}

// read takes the question. With a status, no is the answer to it.
func read(r *http.Request) (question []byte, no answer) {
	question, err := io.ReadAll(io.LimitReader(r.Body, maxQuestion+1))
	if err != nil {
		return nil, refusal(sharedserver.BodyStatus(err), "bad_question", "The question did not arrive.")
	}
	if len(question) > maxQuestion {
		return nil, refusal(http.StatusRequestEntityTooLarge, "bad_question", "A question has at most 1 KB.")
	}
	return question, no
}

func (d *Door) ask(w http.ResponseWriter, r *http.Request, what string) answer {
	question, no := read(r)
	if no.status != 0 {
		return no
	}

	// The question goes on when the iPhone goes away: see line.Server.Help.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), answerWithin)
	defer cancel()
	resp, err := d.lines.Help(ctx, chi.URLParam(r, "place"), what, question)
	switch {
	case errors.Is(err, line.ErrGone):
		return macGone
	case errors.Is(err, line.ErrBusy):
		return enough
	case err != nil:
		return macFailed
	}
	return passed(what, resp)
}

// passed reads the answer of a Mac to its end.
func passed(what string, resp *http.Response) answer {
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil || len(body) > maxAnswer {
		return macFailed
	}
	return passes(what, resp, body)
}

// passes takes from a Mac what the contract has, with its bytes as they are, and nothing else: no header, and no
// other status.
func passes(what string, resp *http.Response, body []byte) answer {
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode == http.StatusOK && kind == kinds[what] {
		return answer{status: resp.StatusCode, code: "answered", kind: kind, body: body}
	}
	var said struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	code, ok := codes[resp.StatusCode]
	if !ok || kind != words || json.Unmarshal(body, &said) != nil || said.Error.Code != code {
		return macFailed
	}
	return answer{status: resp.StatusCode, code: code, kind: kind, body: body}
}

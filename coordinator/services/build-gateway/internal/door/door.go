// Package door lets a customer's requests in to his own program on somebody's computer
// (docs/contracts/programs-v1.md, section 5). It repeats none, and nothing of them stands in a log.
package door

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
)

const (
	// maxBody is the most that a request has, and an answer.
	maxBody = 8 << 20
	// maxHeaders is the most that the headers of a request have, counted as HTTP/2 does.
	maxHeaders = 32 << 10
	// atOnce is how many requests a program takes at the same time, with all of its copies.
	atOnce = 16
	// answerWithin is what a request has until its answer has ended.
	answerWithin = 60 * time.Second
	// comeAgain is for Retry-After, in seconds.
	comeAgain = "5"
)

// Door is the handler of /v1/programs/{id}/http and everything below it.
type Door struct {
	log       *slog.Logger
	customers auth.Validator
	directory programs.Directory
	lines     line.Lines
	within    time.Duration // answerWithin; shorter in tests
	// Asker hears of each answer of a program. nil: nobody does.
	Asker *Asker

	mu   sync.Mutex
	open map[string]int // the requests that are open, by program and by run
}

func New(log *slog.Logger, customers auth.Validator, directory programs.Directory, lines line.Lines) *Door {
	return &Door{log: log, customers: customers, directory: directory, lines: lines, within: answerWithin, open: map[string]int{}}
}

func (d *Door) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	headers, no := r.Header.Clone(), early{w, r}
	who, err := d.customers.Validate(auth.From(r), takeKey(headers))
	if errors.Is(err, auth.ErrInvalidKey) {
		refuse(no, http.StatusUnauthorized, "invalid_api_key", "This needs one of your ioGrid keys, in Authorization or in X-Iogrid-Api-Key.")
		return
	}
	if err != nil {
		d.fault(no, r, "a key could not be checked", err)
		return
	}
	program := chi.URLParam(r, "id")
	path, ok := strings.CutPrefix(r.URL.EscapedPath(), "/v1/programs/"+program+"/http")
	if !ok || !isID(program) {
		notFound(no)
		return
	}
	switch {
	case r.Method == http.MethodConnect:
		refuse(no, http.StatusMethodNotAllowed, "bad_method", "CONNECT does not reach a program.")
		return
	case r.ContentLength > maxBody || size(headers) > maxHeaders:
		tooLarge(no)
		return
	}

	free, ok := d.enter(who.WorkspaceID+"/"+program, atOnce)
	if !ok {
		tooMany(no)
		return
	}
	defer free()

	// The customer may go away at any time. While his body is still open, the server says so when we stop to
	// read it as well: that is no reason to end his answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), d.within)
	defer cancel()
	up := &upload{body: r.Body, conn: http.NewResponseController(w), left: maxBody}
	defer context.AfterFunc(r.Context(), func() {
		if !up.stopped() {
			cancel()
		}
	})()
	// Together with a body that still comes. A test's recorder knows none of the three.
	_ = up.conn.EnableFullDuplex()
	_ = up.conn.SetWriteDeadline(time.Now().Add(d.within + 5*time.Second))
	if r.ContentLength != 0 {
		_ = up.conn.SetReadDeadline(time.Now().Add(d.within + time.Second))
	}

	run, freeRun, ok := d.pick(ctx, no, r, who.WorkspaceID, program)
	if !ok {
		return
	}
	defer freeRun()
	out := &http.Request{Method: r.Method, URL: target(path, r.URL), Header: headers, ContentLength: r.ContentLength, Body: http.NoBody}
	if r.ContentLength != 0 {
		out.Body = up
	}
	resp, err := d.lines.Do(ctx, run.ProviderID, run.ID, out)
	if err != nil {
		up.refuse(ctx, w, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	d.Asker.answered(run.ID, resp.StatusCode)
	if resp.ContentLength > maxBody && r.Method != http.MethodHead && resp.StatusCode != http.StatusNotModified {
		refuse(w, http.StatusBadGateway, "program_failed", "The answer of the program is larger than 8 MB.")
		return
	}
	pass(w, resp, func() {
		_ = resp.Body.Close()
		freeRun()
		free()
	})
}

// pick finds the copy with the fewest open requests whose computer is there. It is false when there is none,
// and has then answered.
func (d *Door) pick(ctx context.Context, w http.ResponseWriter, r *http.Request, workspace, program string) (programs.Run, func(), bool) {
	runs, err := d.directory.Ready(ctx, workspace, program)
	switch {
	case errors.Is(err, programs.ErrNotFound):
		notFound(w)
		return programs.Run{}, nil, false
	case errors.Is(err, programs.ErrNoPort):
		refuse(w, http.StatusConflict, "no_port", "This program takes no requests: it was ordered without a port.")
		return programs.Run{}, nil, false
	case err != nil:
		d.fault(w, r, "the runs of a program could not be read", err)
		return programs.Run{}, nil, false
	case len(runs) == 0:
		notReady(w)
		return programs.Run{}, nil, false
	}
	computers := make([]string, len(runs))
	for i, run := range runs {
		computers[i] = run.ProviderID
	}
	d.lines.Await(ctx, computers...)

	run, free := d.freest(runs)
	if free == nil {
		computerGone(w)
		return programs.Run{}, nil, false
	}
	return run, free, true
}

// freest takes a place at the copy with the fewest open requests. No function: none of them is there.
func (d *Door) freest(runs []programs.Run) (programs.Run, func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var best *programs.Run
	for i := range runs {
		if d.lines.Alive(runs[i].ProviderID) && (best == nil || d.open[runs[i].ID] < d.open[best.ID]) {
			best = &runs[i]
		}
	}
	if best == nil {
		return programs.Run{}, nil
	}
	free, _ := d.enterLocked(best.ID, atOnce)
	return *best, free
}

// enter counts one more open request, up to most. Who gets in calls the function when it is over; a second call
// of it does nothing.
func (d *Door) enter(name string, most int) (func(), bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.enterLocked(name, most)
}

func (d *Door) enterLocked(name string, most int) (func(), bool) {
	if d.open[name] >= most {
		return nil, false
	}
	d.open[name]++
	return sync.OnceFunc(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.open[name]--; d.open[name] == 0 {
			delete(d.open, name)
		}
	}), true
}

// pass gives the customer the answer as it comes. One that breaks off here breaks off at his end too. It calls
// over before the customer can know that he has all of it: then his place is free for the next request, which he
// may send at once.
func pass(w http.ResponseWriter, resp *http.Response, over func()) {
	h := w.Header()
	line.EndToEnd(resp.Header)
	resp.Header.Del("Iogrid-Error") // that one is ours
	for name, values := range resp.Header {
		h[name] = values
	}
	if resp.ContentLength < 0 {
		h.Del("Content-Length") // none, or more than one
	}
	if _, ok := h["Content-Type"]; !ok {
		h["Content-Type"] = nil // else the server guesses one
	}
	w.WriteHeader(resp.StatusCode)
	conn := http.NewResponseController(w)
	if resp.ContentLength < 0 {
		_ = conn.Flush()
	}
	buf := make([]byte, 32<<10)
	for got := 0; ; {
		n, err := resp.Body.Read(buf)
		if got += n; got > maxBody {
			panic(http.ErrAbortHandler)
		}
		if err == nil && int64(got) == resp.ContentLength {
			_, err = resp.Body.Read(make([]byte, 1)) // its end, or what is wrong with it
		}
		if errors.Is(err, io.EOF) {
			over()
		}
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				panic(http.ErrAbortHandler)
			}
			_ = conn.Flush()
		}
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

// target is the address for the program: the path and the query as the customer wrote them.
func target(path string, u *url.URL) *url.URL {
	if path == "" {
		path = "/"
	}
	plain, err := url.PathUnescape(path)
	if err != nil {
		plain = path // it cannot be: the server has read it before
	}
	return &url.URL{Path: plain, RawPath: path, RawQuery: u.RawQuery, ForceQuery: u.ForceQuery}
}

// takeKey returns the customer's ioGrid key and takes it out of the headers, with all that is not for his
// program: what our edge has put in and what only our services may say. If he gives the key in
// X-Iogrid-Api-Key, his Authorization is for the program.
func takeKey(h http.Header) string {
	key := strings.TrimSpace(h.Get("X-Iogrid-Api-Key"))
	if key == "" {
		key = auth.ExtractAPIKey(&http.Request{Header: h})
	}
	for name, values := range h {
		if strings.HasPrefix(name, "X-Iogrid-") || strings.HasPrefix(name, "X-Forwarded-") || name == "Forwarded" || name == "X-Real-Ip" ||
			key != "" && strings.Contains(strings.Join(values, "\n"), key) {
			delete(h, name)
		}
	}
	return key
}

func isID(id string) bool {
	return len(id) == 32 && strings.Trim(id, "0123456789abcdef") == ""
}

func size(h http.Header) int {
	n := 0
	for name, values := range h {
		for _, v := range values {
			n += len(name) + len(v) + 32
		}
	}
	return n
}

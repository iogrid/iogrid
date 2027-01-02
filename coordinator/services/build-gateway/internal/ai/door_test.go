package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	"github.com/iogrid/iogrid/coordinator/shared/direct"
)

const (
	aKey       = "a-key-of-a-customer-for-tests"
	secretWord = "wombat" // what a customer says: in no log
	workspace  = "22222222-2222-4222-8222-222222222222"
	otherKey   = "a-key-of-another-customer-for-tests"
	other      = "33333333-3333-4333-8333-333333333333"
)

// home is a computer with one copy of a model, which a test pretends.
type home struct {
	run     programs.Run
	model   http.HandlerFunc
	gone    bool
	err     error // of its line
	checked bool
	asked   int
}

// world is everything around the door: the homes, their lines, the owners and the ledger.
type world struct {
	t     *testing.T
	mu    sync.Mutex
	homes []*home
	log   bytes.Buffer

	has    credit.Account    // what every workspace has
	silent error             // the ledger does not say what somebody has
	looked int               // so many times it was asked for that
	refuse error             // what the ledger says to a new call
	deaf   int               // so many ends are not heard
	free   bool              // it is the caller's own computer
	held   map[string]Charge // open calls
	paid   map[string]int    // units of the ended ones
	url    string
	door   *Door
}

func (w *world) Ready(_ context.Context, ws, program string) ([]programs.Run, error) {
	if ws != "own" || program != strings.Repeat("a", 32) {
		return nil, programs.ErrNotFound
	}
	var runs []programs.Run
	for _, h := range w.homes {
		runs = append(runs, h.run)
	}
	return runs, nil
}

func (w *world) home(provider string) *home {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, h := range w.homes {
		if h.run.ProviderID == provider {
			return h
		}
	}
	return nil
}

func (w *world) Alive(provider string) bool { return !w.home(provider).gone }

func (w *world) Await(_ context.Context, ids ...string) bool {
	return slices.ContainsFunc(ids, w.Alive)
}

func (w *world) Helps(string) bool { return false }

func (w *world) ForOthers() []string { return nil }

func (w *world) Help(context.Context, string, string, []byte) (*http.Response, error) {
	panic("nobody asks")
}

// Do is a line of one hop: the answer begins when the model writes its first piece, and a model that panics
// is a computer that goes away.
func (w *world) Do(ctx context.Context, provider, run string, r *http.Request) (*http.Response, error) {
	h := w.home(provider)
	w.mu.Lock()
	h.asked++
	w.mu.Unlock()
	if h.run.ID != run {
		return nil, line.ErrGone
	}
	if h.err != nil {
		return nil, h.err
	}
	s := httptest.NewServer(h.model)
	w.t.Cleanup(s.Close)
	out, err := http.NewRequestWithContext(ctx, r.Method, s.URL+r.URL.RequestURI(), r.Body)
	if err != nil {
		return nil, err
	}
	out.Header = r.Header
	resp, err := (&http.Transport{}).RoundTrip(out)
	if err != nil {
		return nil, errors.Join(line.ErrGone, err)
	}
	return resp, nil
}

func (w *world) Account(context.Context, string) (credit.Account, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.looked++
	return w.has, w.silent
}

func (w *world) Begin(_ context.Context, c Charge) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.refuse != nil {
		return false, w.refuse
	}
	if w.free {
		return true, nil
	}
	w.held[c.Call] = c
	return false, nil
}

func (w *world) End(_ context.Context, call, ws string, units int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.deaf > 0 {
		w.deaf--
		return errors.New("billing-svc: no answer")
	}
	c, ok := w.held[call]
	if !ok || c.Workspace != ws {
		return &credit.Refusal{Code: unknownCall}
	}
	delete(w.held, call)
	if _, twice := w.paid[call]; twice {
		w.t.Errorf("the call %s ends twice", call)
	}
	w.paid[call] = min(units, c.Units)
	return nil
}

// newWorld opens the door for one model with so many copies.
func newWorld(t *testing.T, model string, answers ...http.HandlerFunc) *world {
	w := &world{t: t, has: credit.Account{Available: credit.Grid}, held: map[string]Charge{}, paid: map[string]int{}}
	var all []string
	for i, a := range answers {
		all = append(all, fmt.Sprintf("pc-%d", i+1))
		w.homes = append(w.homes, &home{run: programs.Run{ID: fmt.Sprintf("%032x", i+1), ProviderID: all[i]}, model: a, checked: true})
	}
	customers := auth.NewStaticValidator()
	customers.Add(aKey, auth.Identity{WorkspaceID: workspace, UserID: "u", KeyName: "ci"})
	customers.Add(otherKey, auth.Identity{WorkspaceID: other, UserID: "v", KeyName: "ci"})
	d := New(Options{
		Logger: slog.New(slog.NewTextHandler(&lockedWriter{w}, nil)), Customers: customers, Directory: w, Lines: w, Ledger: w,
		Computer: func(_ context.Context, id string) (Computer, error) {
			return Computer{Owner: "owner of " + id, Checked: w.home(id).checked}, nil
		},
		Workspace: "own", Programs: map[string][]string{model: {strings.Repeat("b", 32), strings.Repeat("a", 32)}}, // the first one is not there
		OnlyOn: map[string][]string{workspace: all, other: all},
	})
	r := chi.NewRouter()
	d.Mount(r)
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	w.url, w.door = s.URL, d
	t.Cleanup(func() {
		w.settled()
		// A customer can have his answer a moment before the door lets go of the call. For a free one the ledger holds
		// nothing, so settled does not wait for it.
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			d.mu.Lock()
			open := 0
			for _, s := range d.seats {
				open += s.calls()
			}
			left, over := fmt.Sprintf("%d open calls and %d bytes", open, d.bytes), open == 0 && d.bytes == 0
			d.mu.Unlock()
			if over {
				break
			}
			if time.Now().After(end) {
				t.Errorf("the door still counts %s", left)
				break
			}
		}
		if log := w.logged(); strings.Contains(log, secretWord) || strings.Contains(log, aKey) {
			t.Errorf("a customer's words are in the log: %s", log)
		}
	})
	return w
}

type lockedWriter struct{ w *world }

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.w.mu.Lock()
	defer l.w.mu.Unlock()
	return l.w.log.Write(p)
}

func (w *world) logged() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.log.String()
}

// settled waits until no call is open, and returns what the ended ones have cost, those for nothing left out.
func (w *world) settled() (units []int) {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		w.mu.Lock()
		open := len(w.held)
		if open == 0 {
			for _, n := range w.paid {
				if n > 0 {
					units = append(units, n)
				}
			}
			w.mu.Unlock()
			return units
		}
		w.mu.Unlock()
		if time.Now().After(end) {
			w.t.Fatalf("%d calls are still open", open)
		}
	}
}

func (w *world) costs(want ...int) {
	w.t.Helper()
	if got := w.settled(); fmt.Sprint(got) != fmt.Sprint(want) {
		w.t.Errorf("the calls cost %v units, want %v", got, want)
	}
}

func (w *world) post(path, contentType string, body io.Reader) *http.Response {
	w.t.Helper()
	return w.postAs(aKey, path, contentType, body)
}

func (w *world) postAs(key, path, contentType string, body io.Reader) *http.Response {
	w.t.Helper()
	req, err := http.NewRequestWithContext(w.t.Context(), http.MethodPost, w.url+path, body)
	if err != nil {
		w.t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func (w *world) ask(more string) *http.Response {
	w.t.Helper()
	return w.askAs(aKey, more)
}

func (w *world) askAs(key, more string) *http.Response {
	w.t.Helper()
	return w.postAs(key, "/v1/ai/chat/completions", "application/json",
		strings.NewReader(`{"model":"gpt-oss-20b","messages":[{"role":"user","content":"`+secretWord+`"}]`+more+`}`))
}

// says checks an answer that is an error.
func says(t *testing.T, resp *http.Response, status int, code string) {
	t.Helper()
	var body struct {
		Error struct{ Message, Type, Code string } `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != status || body.Error.Code != code || body.Error.Message == "" || body.Error.Type == "" {
		t.Errorf("%d %+v (%v), want %d %s", resp.StatusCode, body, err, status, code)
	}
	if (status == http.StatusServiceUnavailable) != (resp.Header.Get("Retry-After") != "") && status != http.StatusBadGateway && status != http.StatusTooManyRequests {
		t.Errorf("%d with Retry-After %q", status, resp.Header.Get("Retry-After"))
	}
	if got := resp.Header.Get("Iogrid-Error"); got != code {
		t.Errorf("%d with Iogrid-Error %q, want %q", status, got, code)
	}
}

// answers is a model that gives one answer in one piece.
func answers(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"id":"x","choices":[{"message":{"role":"assistant","content":"`+secretWord+`"}}],"usage":{"prompt_tokens":1001,"completion_tokens":3}}`)
}

// piece writes one piece of a stream, as llama.cpp does.
func piece(w http.ResponseWriter, text string) {
	_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q}}]}\n\n", text)
	_ = http.NewResponseController(w).Flush()
}

func streams(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	w.Header().Set("Content-Type", "text/event-stream")
	for _, text := range []string{"one ", "two ", "three"} {
		piece(w, text)
	}
	_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":20,\"completion_tokens\":1500}}\n\ndata: [DONE]\n\n")
}

func TestAnAnswer(t *testing.T) {
	var got map[string]any
	w := newWorld(t, "gpt-oss-20b", func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "" {
			t.Errorf("the model gets %s with the key %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		answers(rw, r)
	})
	resp := w.ask(`,"user":"somebody","temperature":0.2,"max_completion_tokens":100`)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), secretWord) {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
	if got["user"] != nil || got["max_tokens"] != 100.0 || got["temperature"] != 0.2 || got["cache_prompt"] != false || got["max_completion_tokens"] != nil {
		t.Errorf("the model gets %v", got)
	}
	w.costs(3) // it says 1001 tokens in, more than there can be: nobody pays more than his question allows
}

func TestAStream(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", streams)
	body, _ := io.ReadAll(w.ask(`,"stream":true`).Body)
	if s := string(body); strings.Count(s, "data: ") != 4 || !strings.HasSuffix(s, "data: [DONE]\n\n") || strings.Contains(s, "usage") {
		t.Errorf("a stream without the count: %s", s)
	}
	w.costs(5)
	body, _ = io.ReadAll(w.ask(`,"stream":true,"stream_options":{"include_usage":true}`).Body)
	if s := string(body); !strings.Contains(s, `"completion_tokens":1500`) {
		t.Errorf("a stream with the count: %s", s)
	}
}

// The pieces have to arrive while the model still writes.
func TestAStreamIsNotHeldBack(t *testing.T) {
	seen := make(chan struct{})
	w := newWorld(t, "gpt-oss-20b", func(rw http.ResponseWriter, r *http.Request) {
		piece(rw, "first")
		<-seen
		streams(rw, r)
	})
	lines := bufio.NewReader(w.ask(`,"stream":true`).Body)
	if s, err := lines.ReadString('\n'); err != nil || !strings.Contains(s, "first") {
		t.Fatalf("%q, %v", s, err)
	}
	close(seen)
	if _, err := io.ReadAll(lines); err != nil {
		t.Error(err)
	}
}

func TestTheComputerGoesAwayInTheMiddle(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", func(rw http.ResponseWriter, _ *http.Request) {
		piece(rw, "half an ")
		panic(http.ErrAbortHandler)
	})
	body, err := io.ReadAll(w.ask(`,"stream":true`).Body)
	if s := string(body); err != nil || !strings.Contains(s, "half an ") || !strings.Contains(s, `"code":"model_failed"`) || strings.Contains(s, "[DONE]") {
		t.Errorf("a stream that breaks off: %s, %v", s, err)
	}
	w.costs()
}

func TestTheCustomerGoesAway(t *testing.T) {
	stopped := make(chan struct{})
	w := newWorld(t, "gpt-oss-20b", func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		piece(rw, "word")
		<-r.Context().Done() // so the model stops as well
		close(stopped)
	})
	ctx, leave := context.WithCancel(t.Context())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, w.url+"/v1/ai/chat/completions",
		strings.NewReader(`{"model":"gpt-oss-20b","stream":true,"messages":[{"role":"user","content":"x"}]}`))
	req.Header.Set("X-Iogrid-Api-Key", aKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = resp.Body.Read(make([]byte, 10))
	leave()
	_ = resp.Body.Close()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Error("the model goes on for nobody")
	}
	w.costs(3) // he pays for what he got
}

func TestAnotherCopyAnswers(t *testing.T) {
	for name, fails := range map[string]http.HandlerFunc{
		"it goes away before it answers": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"the model is still loaded":      func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "gpt-oss-20b", fails, answers)
			for range 8 {
				if resp := w.ask(""); resp.StatusCode != http.StatusOK {
					t.Errorf("%d", resp.StatusCode)
				}
			}
			w.costs(4, 4, 4, 4, 4, 4, 4, 4)
		})
	}
	for err, code := range map[error]string{line.ErrNoRun: "model_not_ready", line.ErrBusy: "model_busy"} {
		t.Run(code, func(t *testing.T) {
			w := newWorld(t, "gpt-oss-20b", answers, answers)
			w.homes[0].err = err
			for range 8 {
				if resp := w.ask(""); resp.StatusCode != http.StatusOK {
					t.Errorf("%d", resp.StatusCode)
				}
			}
			w.homes[1].gone = true
			says(t, w.ask(""), http.StatusServiceUnavailable, code)
			w.costs(4, 4, 4, 4, 4, 4, 4, 4)
		})
	}
	t.Run("there is none", func(t *testing.T) {
		w := newWorld(t, "gpt-oss-20b", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
		says(t, w.ask(""), http.StatusBadGateway, "model_failed")
		w.costs()
	})
}

func TestTheCallsGoToTheFreeCopies(t *testing.T) {
	goOn, come := make(chan struct{}), make(chan struct{}, 16)
	slow := func(w http.ResponseWriter, r *http.Request) {
		come <- struct{}{}
		<-goOn
		answers(w, r)
	}
	w := newWorld(t, "gpt-oss-20b", slow, slow, slow)
	w.homes[2].checked = false // it never gets a call
	var all sync.WaitGroup
	for range 8 { // 4 for each copy
		all.Go(func() {
			if resp := w.ask(""); resp.StatusCode != http.StatusOK {
				t.Errorf("%d", resp.StatusCode)
			}
		})
	}
	for range 8 {
		<-come
	}
	says(t, w.ask(""), http.StatusServiceUnavailable, "model_busy")
	close(goOn)
	all.Wait()
	if a, b, c := w.homes[0].asked, w.homes[1].asked, w.homes[2].asked; a != 4 || b != 4 || c != 0 {
		t.Errorf("the copies got %d, %d and %d calls, want 4, 4 and none", a, b, c)
	}
	w.homes[0].gone, w.homes[1].gone = true, true
	says(t, w.ask(""), http.StatusServiceUnavailable, "model_not_ready")
}

// A copy on a Mac begins anew for another customer. So a workspace stays where it was, and takes one that nobody has.
func TestAWorkspaceStaysWithItsCopy(t *testing.T) {
	var at, marks []string
	var w *world
	copyAt := func(name string) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			w.mu.Lock()
			at, marks = append(at, name), append(marks, r.Header.Get(forWhom))
			w.mu.Unlock()
			answers(rw, r)
		}
	}
	w = newWorld(t, "gpt-oss-20b", copyAt("one"), copyAt("two"))
	for _, key := range []string{aKey, aKey, otherKey, aKey, otherKey, otherKey, aKey, aKey} {
		if resp := w.askAs(key, ""); resp.StatusCode != http.StatusOK {
			t.Fatal(resp.StatusCode)
		}
		w.settled()
	}
	mine, theirs := at[0], at[2]
	if want := []string{mine, mine, theirs, mine, theirs, theirs, mine, mine}; mine == theirs || !slices.Equal(at, want) {
		t.Errorf("they were at %v, want %v", at, want)
	}
	if marks[0] != marks[7] || marks[2] != marks[5] || marks[0] == marks[2] || len(marks[0]) != 32 {
		t.Errorf("the marks of two workspaces: %v", marks)
	}
	// It has gone: the other copy is better than none, and nobody sees there that it is the same workspace.
	for _, h := range w.homes {
		h.gone = h.run.ID == map[string]string{"one": w.homes[0].run.ID, "two": w.homes[1].run.ID}[mine]
	}
	if resp := w.ask(""); resp.StatusCode != http.StatusOK || at[8] != theirs || slices.Contains(marks[:8], marks[8]) {
		t.Errorf("%d at %s with %s", resp.StatusCode, at[8], marks[8])
	}
	// After a quiet minute it is nobody's, and the door forgets it.
	w.settled()
	w.door.mu.Lock()
	for id, s := range w.door.seats {
		s.at = s.at.Add(-quiet)
		w.door.seats[id] = s
		if r := s.rank("somebody"); r[0] != 0 {
			t.Errorf("%s is still of %s: %v", id, s.last, r)
		}
	}
	w.door.mu.Unlock()
	w.ask("")
	w.settled()
	w.door.mu.Lock()
	defer w.door.mu.Unlock()
	if len(w.door.seats) != 1 {
		t.Errorf("the door knows of %v", w.door.seats)
	}
}

// Which one of two copies a call of "me" goes to, whatever order they come in.
func TestWhichCopy(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name string
		a, b seat
		want string
	}{
		{"where it was before", seat{last: "me", at: now}, seat{}, "a"},
		{"not where another one is", seat{last: "you", at: now}, seat{}, "b"},
		{"not where another one is at work", seat{last: "me", at: now, open: map[string]int{"you": 1}}, seat{last: "me", at: now}, "b"},
		{"where another one was a minute ago", seat{last: "you", at: now.Add(-quiet)}, seat{last: "you", at: now}, "a"},
		{"where it has fewer calls", seat{last: "me", open: map[string]int{"me": 2}}, seat{open: map[string]int{"me": 1}}, "b"},
		{"to its own calls before those of another one", seat{last: "me", open: map[string]int{"me": 3}}, seat{last: "you", at: now}, "a"},
		{"away from one that has failed", seat{last: "me", at: now, failed: true}, seat{}, "b"},
		{"to one that has failed before another one's", seat{last: "me", at: now, failed: true}, seat{last: "you", at: now}, "a"},
		{"not where its own calls fill it", seat{last: "me", open: map[string]int{"me": 4}}, seat{last: "you", open: map[string]int{"you": 4}}, "b"},
		{"nowhere when both are full of its calls", seat{open: map[string]int{"me": 4}}, seat{open: map[string]int{"me": 1, "you": 3}}, ""},
	} {
		for _, order := range [][]programs.Run{{{ID: "a"}, {ID: "b"}}, {{ID: "b"}, {ID: "a"}}} {
			d := &Door{seats: map[string]seat{"a": copied(c.a), "b": copied(c.b)}}
			if got, ok := d.sit("me", 4, order); got.ID != c.want || ok != (c.want != "") {
				t.Errorf("%s: it goes to %q", c.name, got.ID)
			}
		}
	}
}

func copied(s seat) seat {
	s.open = maps.Clone(s.open)
	return s
}

// Whoever was at a copy that breaks goes to another one first, and does not come back to it each time.
func TestNobodyStaysWithACopyThatFails(t *testing.T) {
	for name, fails := range map[string]http.HandlerFunc{
		"it goes away": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"it breaks":    func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) },
	} {
		w := newWorld(t, "gpt-oss-20b", fails, answers)
		for range 12 {
			if resp := w.ask(""); resp.StatusCode != http.StatusOK {
				t.Errorf("%s: %d", name, resp.StatusCode)
			}
			w.settled()
		}
		if asked := w.homes[0].asked; asked > 1 {
			t.Errorf("%s: it was asked %d times", name, asked)
		}
	}
}

// One customer has so many calls at the only copy that it is full. Another one waits in line there all the same.
func TestNobodyIsKeptOutByAnother(t *testing.T) {
	come, end := make(chan string, 9), make(chan struct{})
	w := newWorld(t, "gpt-oss-20b", func(rw http.ResponseWriter, r *http.Request) {
		come <- r.Header.Get(forWhom)
		<-end
		answers(rw, r)
	})
	var all sync.WaitGroup
	asks := func(key string, status int) {
		all.Go(func() {
			if resp := w.askAs(key, ""); resp.StatusCode != status {
				t.Errorf("%d, want %d", resp.StatusCode, status)
			}
		})
	}
	for range 4 { // as many as AtOnce
		asks(aKey, http.StatusOK)
	}
	for range 4 {
		<-come
	}
	says(t, w.ask(""), http.StatusServiceUnavailable, "model_busy")
	asks(otherKey, http.StatusOK)
	select {
	case whose := <-come:
		if whose != mark(w.homes[0].run.ID, other) {
			t.Errorf("it is of %s", whose)
		}
	case <-time.After(10 * time.Second):
		t.Error("it is kept out")
	}
	says(t, w.askAs(otherKey, ""), http.StatusServiceUnavailable, "model_busy")
	close(end)
	all.Wait()
}

// A workspace that is bound to computers never reaches another one, also when its own ones are gone, at work, or fail
// in the middle: its words must not get there.
func TestAWorkspaceIsBoundToComputers(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", answers, answers, answers)
	w.door.OnlyOn = map[string][]string{workspace: {"pc-2"}}
	for range 8 {
		if resp := w.ask(""); resp.StatusCode != http.StatusOK {
			t.Errorf("%d", resp.StatusCode)
		}
	}
	w.homes[1].err = line.ErrBusy
	says(t, w.ask(""), http.StatusServiceUnavailable, "model_busy")
	w.homes[1].err = line.ErrNoRun
	says(t, w.ask(""), http.StatusServiceUnavailable, "model_not_ready")
	w.homes[1].err, w.homes[1].gone = nil, true
	says(t, w.ask(""), http.StatusServiceUnavailable, "model_not_ready")
	w.door.OnlyOn = map[string][]string{workspace: {"pc-9"}} // it is not there at all
	says(t, w.ask(""), http.StatusServiceUnavailable, "model_not_ready")
	if a, b, c := w.homes[0].asked, w.homes[1].asked, w.homes[2].asked; a != 0 || b != 10 || c != 0 {
		t.Errorf("the computers got %d, %d and %d calls, want none, 10 and none", a, b, c)
	}
	w.costs(4, 4, 4, 4, 4, 4, 4, 4)
}

// A workspace that nobody has named computers for reaches none, whatever it asks: a voice must not come to a stranger's
// computer because a setting is missing.
func TestAWorkspaceWithoutComputersReachesNone(t *testing.T) {
	for model, ask := range map[string]func(w *world) *http.Response{
		"gpt-oss-20b": func(w *world) *http.Response { return w.ask("") },
		"whisper-large-v3-turbo": func(w *world) *http.Response {
			sound, contentType := form([]byte(secretWord), "model", "whisper-large-v3-turbo")
			return w.post("/v1/ai/audio/transcriptions", contentType, sound)
		},
		"zonos3-mini": func(w *world) *http.Response {
			return w.post("/v1/ai/audio/speech", "application/json", strings.NewReader(`{"model":"zonos3-mini","voice":"savannah","input":"`+secretWord+`"}`))
		},
	} {
		for name, setting := range map[string]map[string][]string{
			"no setting": nil, "nobody in it": {}, "no computer beside it": {workspace: nil}, "somebody else's": {other: {"pc-1", "pc-2"}},
		} {
			w := newWorld(t, model, answers, answers)
			w.door.OnlyOn = setting
			says(t, ask(w), http.StatusServiceUnavailable, "model_not_ready")
			if a, b := w.homes[0].asked, w.homes[1].asked; a != 0 || b != 0 {
				t.Errorf("%s, %s: its words went to %d computers", model, name, a+b)
			}
			w.costs()
			if !strings.Contains(w.logged(), workspace) {
				t.Errorf("%s, %s: nobody reads why", model, name)
			}
		}
	}
}

func TestTheSettingOfTheComputers(t *testing.T) {
	ws, a, b := workspace, "aaaaaaaa-1111-4222-8333-444444444444", "bbbbbbbb-1111-4222-8333-444444444444"
	got, err := OnlyOn(" " + ws + "=" + a + "," + b + "\n" + a + "=" + b)
	if err != nil || len(got) != 2 || !slices.Equal(got[ws], []string{a, b}) || !slices.Equal(got[a], []string{b}) {
		t.Errorf("%v, %v", got, err)
	}
	if got, err := OnlyOn(""); err != nil || len(got) != 0 {
		t.Errorf("no rule: %v, %v", got, err)
	}
	for _, wrong := range []string{ws, ws + "=", "x=" + a, ws + "=x", ws + "=" + a + ",", ws + "=" + a + ", " + b, ws + "=" + a + " " + ws + "=" + b,
		strings.ToUpper(a) + "=" + b} {
		if _, err := OnlyOn(wrong); err == nil {
			t.Errorf("%q is taken", wrong)
		}
	}
}

func TestTheLedgerSaysNo(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{&credit.Refusal{Code: credit.Insufficient, Needed: 9 * credit.Grid / 1000}, http.StatusPaymentRequired, "insufficient_credit"},
		{&credit.Refusal{Code: credit.TryLater}, http.StatusTooManyRequests, "credit_in_use"},
		{&credit.Refusal{Code: credit.DailyLimit, Needed: 500 * credit.Grid}, http.StatusTooManyRequests, "daily_limit_reached"},
		{&credit.Refusal{Code: credit.Frozen}, http.StatusForbidden, "account_frozen"},
		{&credit.Refusal{Code: credit.KeyRevoked}, http.StatusUnauthorized, "invalid_api_key"},
		{errors.New("no connection"), http.StatusServiceUnavailable, "try_again_later"},
	} {
		w := newWorld(t, "gpt-oss-20b", answers)
		w.refuse = c.err
		says(t, w.ask(""), c.status, c.code)
		if w.homes[0].asked != 0 {
			t.Errorf("%s: the model was asked", c.code)
		}
	}
}

// Each "no" of billing-svc comes through as one, and nothing else does.
func TestWhatBillingSays(t *testing.T) {
	var says string
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"`+says+`","needed":"500000000000"}`)
	}))
	defer far.Close()
	b, err := NewBilling(far.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, says = range []string{credit.Insufficient, credit.Frozen, credit.KeyRevoked, credit.TryLater, credit.DailyLimit, credit.Closed, "a word from later", ""} {
		_, err := b.Begin(t.Context(), Charge{Call: strings.Repeat("a", 32)})
		no := (*credit.Refusal)(nil)
		if known := errors.As(err, &no); known != (says != "" && says != "a word from later") || known && (no.Code != says || no.Needed != 500*credit.Grid) {
			t.Errorf("%q: %v", says, err)
		}
	}
}

// An older billing-svc refuses a word that it does not know, so only a pass says how long it is held and what it leaves.
func TestHowLongAndWhatIsLeft(t *testing.T) {
	var got map[string]any
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = nil
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"free":false}`)
	}))
	defer far.Close()
	b, err := NewBilling(far.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		charge      Charge
		hold, leave any
	}{{Charge{Units: 7}, nil, nil}, {Charge{Units: 7, Hold: 6 * time.Hour, Leave: 21}, 360.0, 21.0}} {
		c.charge.Call = strings.Repeat("a", 32)
		if _, err := b.Begin(t.Context(), c.charge); err != nil || got["units"] != 7.0 || got["hold_minutes"] != c.hold || got["leave_units"] != c.leave {
			t.Errorf("%v: %v", err, got)
		}
	}
}

func TestWhatBillingSaysSomebodyHas(t *testing.T) {
	const somebody = "33333333-3333-4333-8333-333333333333"
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path != "GET /v1/credit/accounts/"+somebody {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `{"available":"5","reserved":"7","frozen":true}`)
	}))
	b, err := NewBilling(far.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := b.Account(t.Context(), somebody); err != nil || a.Available != 5 || a.Reserved != 7 || !a.Frozen {
		t.Errorf("%+v, %v", a, err)
	}
	far.Close()
	if a, err := b.Account(t.Context(), somebody); err == nil {
		t.Errorf("nobody answers: %+v", a)
	}
}

func TestAChargeIsTriedAgain(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", answers)
	w.deaf = 2
	if resp := w.ask(""); resp.StatusCode != http.StatusOK {
		t.Errorf("%d", resp.StatusCode)
	}
	w.costs(4)
	w.free = true // on his own computer nothing is held and nothing ended
	if resp := w.ask(""); resp.StatusCode != http.StatusOK {
		t.Errorf("%d", resp.StatusCode)
	}
	w.costs(4)
}

func TestAWrongQuestion(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(rw, `{"error":{"message":"the request is longer than the context: `+secretWord+`","code":400}}`)
	})
	for body, want := range map[string]struct {
		status int
		code   string
	}{
		`x`:  {400, "bad_request"},
		`{}`: {400, "bad_request"},
		`{"model":"gpt-9","messages":[{"role":"user","content":"x"}]}`:                                    {404, "model_not_found"},
		`{"model":"piper","messages":[{"role":"user","content":"x"}]}`:                                    {404, "model_not_found"},
		`{"model":"gpt-oss-20b","messages":[]}`:                                                           {400, "bad_request"},
		`{"model":"gpt-oss-20b","messages":[{"role":"user","content":[{"type":"image_url"}]}]}`:           {400, "bad_request"},
		`{"model":"gpt-oss-20b","messages":[{"role":"user","content":"x"}],"n":2}`:                        {400, "bad_request"},
		`{"model":"gpt-oss-20b","messages":[{"role":"user","content":"x"}],"id_slot":1}`:                  {400, "bad_request"},
		`{"model":"gpt-oss-20b","messages":[{"role":"user","content":"x"}],"max_tokens":9000}`:            {400, "bad_request"},
		`{"model":"gpt-oss-20b","messages":[{"role":"user","content":"longer than the model can take"}]}`: {400, "bad_request"},
	} {
		says(t, w.post("/v1/ai/chat/completions", "application/json", strings.NewReader(body)), want.status, want.code)
	}
	if w.homes[0].asked != 1 {
		t.Errorf("the model was asked %d times, want once", w.homes[0].asked)
	}
	for path, bodies := range map[string][]string{
		"/v1/ai/chat/completions": {`{"messages":[{"role":"user","content":"x"}]}`, `{"model":"","messages":[{"role":"user","content":"x"}]}`},
		"/v1/ai/audio/speech":     {`{}`, `{"model":"","input":"x","voice":"y"}`, `{"model":null}`},
	} {
		for _, body := range bodies {
			says(t, w.post(path, "application/json", strings.NewReader(body)), http.StatusBadRequest, "bad_request")
		}
	}
	says(t, w.post("/v1/ai/audio/speech", "application/json", strings.NewReader(`{"model":"tts-9","input":"x"}`)), http.StatusNotFound, "model_not_found")
	recording, contentType := form([]byte("a sound"))
	says(t, w.post("/v1/ai/audio/transcriptions", contentType, recording), http.StatusBadRequest, "bad_request")
	resp, err := http.Post(w.url+"/v1/ai/audio/speech", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	says(t, resp, http.StatusUnauthorized, "invalid_api_key")
	w.costs()
}

// form is a call for a transcript: names and values in turn, and the file last.
func form(sound []byte, fields ...string) (io.Reader, string) {
	var b bytes.Buffer
	f := multipart.NewWriter(&b)
	for i := 0; i < len(fields); i += 2 {
		_ = f.WriteField(fields[i], fields[i+1])
	}
	part, _ := f.CreateFormFile("file", secretWord+".wav")
	_, _ = part.Write(sound)
	_ = f.Close()
	return &b, f.FormDataContentType()
}

func TestATranscript(t *testing.T) {
	sound := []byte(secretWord + strings.Repeat("a sound ", 8000))
	w := newWorld(t, "whisper-large-v3-turbo", func(rw http.ResponseWriter, r *http.Request) {
		file, head, err := r.FormFile("file")
		if err != nil || head.Filename != "sound" {
			t.Errorf("the model gets the file %+v, %v", head, err)
			return
		}
		got, _ := io.ReadAll(file)
		if !bytes.Equal(got, sound) || r.FormValue("prompt") != "words before" || r.FormValue("response_format") != "verbose_json" {
			t.Errorf("the model gets %d bytes and %v", len(got), r.MultipartForm.Value)
		}
		_, _ = io.WriteString(rw, `{"task":"transcribe","language":"english","duration":61.2,"text":"`+secretWord+` runs","words":[{"word":"`+secretWord+`","start":0.1,"end":0.5}],
			"segments":[{"id":0,"start":0,"end":1,"text":"`+secretWord+` runs"}]}`)
	})
	for _, c := range []struct {
		fields []string
		want   string
	}{
		{nil, `{"text":"wombat runs","usage":{"type":"duration","seconds":62}}`},
		{[]string{"response_format", "text"}, "wombat runs\n"},
		{[]string{"response_format", "verbose_json", "timestamp_granularities[]", "word"},
			`{"task":"transcribe","language":"english","duration":61.2,"text":"wombat runs","words":[{"word":"wombat","start":0.1,"end":0.5}],"usage":{"type":"duration","seconds":62}}`},
		{[]string{"response_format", "verbose_json"},
			`{"task":"transcribe","language":"english","duration":61.2,"text":"wombat runs","segments":[{"id":0,"start":0,"end":1,"text":"wombat runs"}],"usage":{"type":"duration","seconds":62}}`},
	} {
		body, contentType := form(sound, append([]string{"model", "whisper-large-v3-turbo", "prompt", "words before", "language", "en"}, c.fields...)...)
		resp := w.post("/v1/ai/audio/transcriptions", contentType, body)
		if got, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || string(got) != c.want {
			t.Errorf("%v: %d %s, want %s", c.fields, resp.StatusCode, got, c.want)
		}
	}
	w.costs(10, 10, 10, 10) // two begun minutes each

	for _, fields := range [][]string{
		{"model", "whisper-large-v3-turbo", "response_format", "srt"}, {"model", "whisper-large-v3-turbo", "language", "English"},
		{"model", "whisper-large-v3-turbo", "timestamp_granularities[]", "word"}, {"model", "whisper-large-v3-turbo", "vad", "true"},
		{"model", "whisper-large-v3-turbo", "temperature", "NaN"},
	} {
		body, contentType := form(sound, fields...)
		says(t, w.post("/v1/ai/audio/transcriptions", contentType, body), http.StatusBadRequest, "bad_request")
	}
	body, contentType := form(nil, "model", "whisper-large-v3-turbo")
	says(t, w.post("/v1/ai/audio/transcriptions", contentType, body), http.StatusBadRequest, "bad_request")
	// It is too large by so much, and the customer sends all of it before he looks for the answer, the end of it late.
	for _, more := range []int{1, 1000 << 10} {
		body, contentType = form(make([]byte, maxSound+more), "model", "whisper-large-v3-turbo")
		all, _ := io.ReadAll(body)
		says(t, w.sendsFirst("/v1/ai/audio/transcriptions", aKey, contentType, all, maxSound+more/2), http.StatusRequestEntityTooLarge, "too_large")
	}
}

// sendsFirst is a customer who sends everything before looking for an answer, as most programs do, and the
// end of it late.
func (w *world) sendsFirst(path, key, contentType string, body []byte, at int) *http.Response {
	w.t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(w.url, "http://"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = conn.Close() })
	_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", path, key, contentType, len(body))
	for _, part := range [][]byte{body[:at], body[at:]} {
		if err == nil {
			_, err = conn.Write(part)
		}
		time.Sleep(700 * time.Millisecond)
	}
	if err != nil {
		w.t.Errorf("%s: it cannot be sent: %v", path, err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		w.t.Fatalf("%s: %v", path, err)
	}
	return resp
}

// broken is a check of keys that does not answer.
type brokenKeys struct{}

func (brokenKeys) Validate(context.Context, string) (auth.Identity, error) {
	return auth.Identity{}, errors.New("no answer")
}

// Whatever the no is about, the customer reads it and does not find a broken connection.
func TestANoIsHeardByWhoStillSends(t *testing.T) {
	w := newWorld(t, "whisper-large-v3-turbo", answers)
	sound, contentType := form(make([]byte, 3<<20), "model", "whisper-large-v3-turbo", "language", "English")
	recording, _ := io.ReadAll(sound)
	sent := func(path, key string) *http.Response {
		if strings.HasSuffix(path, "transcriptions") {
			return w.sendsFirst(path, key, contentType, recording, 1<<20)
		}
		return w.sendsFirst(path, key, "application/json", make([]byte, 3<<20), 1<<20)
	}
	for _, path := range []string{"/v1/ai/audio/transcriptions", "/v1/ai/audio/speech", "/v1/ai/chat/completions"} {
		says(t, sent(path, "a-wrong-key-of-somebody-00"), http.StatusUnauthorized, "invalid_api_key")
	}
	says(t, sent("/v1/ai/audio/transcriptions", aKey), http.StatusBadRequest, "bad_request") // the language stands before the sound
	w.door.mu.Lock()
	w.door.bytes += maxBodies
	w.door.mu.Unlock()
	for _, path := range []string{"/v1/ai/audio/transcriptions", "/v1/ai/chat/completions"} {
		says(t, sent(path, aKey), http.StatusServiceUnavailable, "model_busy")
	}
	w.door.mu.Lock()
	w.door.bytes -= maxBodies
	w.door.mu.Unlock()
	w.door.Customers = brokenKeys{}
	says(t, sent("/v1/ai/audio/transcriptions", aKey), http.StatusServiceUnavailable, "try_again_later")
}

// plainSound is a WAV of that length, with something else before it. A second of it has a hundred bytes.
func plainSound(seconds int) []byte {
	b := []byte("RIFF....WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x64\x00\x00\x00\x64\x00\x00\x00\x01\x00\x08\x00LIST\x03\x00\x00\x00abc\x00data")
	b = binary.LittleEndian.AppendUint32(b, uint32(100*seconds))
	return append(b, bytes.Repeat([]byte("s"), 100*seconds)...)
}

// slow is a Mac that takes a sound of so many seconds, as it has measured, and refuses each one that is sent here.
func slow(seconds string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Iogrid-Longest-Sound-S", seconds)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"A sound may be x minutes long. Please send it in parts."}}`)
	}
}

func hears(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	_, _ = io.WriteString(w, `{"duration":61.2,"text":"runs"}`)
}

// looks calls back when the answer to a customer begins to leave.
type looks struct {
	*httptest.ResponseRecorder
	at func()
}

func (l looks) Write(p []byte) (int, error) {
	l.at()
	return l.ResponseRecorder.Write(p)
}

// Whoever has his answer can ask again at once: the copy that gave it is not taken by that call any more. If it were,
// two quick questions would fill a model that takes two, and the third would go to a worse copy or to none.
func TestACopyIsFreeWhenItsAnswerIsThere(t *testing.T) {
	sound, contentType := form([]byte("a sound"), "model", "whisper-large-v3-turbo")
	for _, c := range []struct {
		model, path, contentType string
		body                     io.Reader
		says                     http.HandlerFunc
	}{
		{"whisper-large-v3-turbo", "/v1/ai/audio/transcriptions", contentType, sound, hears},
		{"gpt-oss-20b", "/v1/ai/chat/completions", "application/json", strings.NewReader(`{"model":"gpt-oss-20b","messages":[{"role":"user","content":"x"}]}`),
			func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
			}},
	} {
		w := newWorld(t, c.model, c.says)
		r := chi.NewRouter()
		w.door.Mount(r)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, c.path, c.body)
		req.Header.Set("Content-Type", c.contentType)
		req.Header.Set("Authorization", "Bearer "+aKey)
		wrote, open := 0, 0
		answer := looks{httptest.NewRecorder(), func() {
			w.door.mu.Lock()
			defer w.door.mu.Unlock()
			wrote++
			for _, s := range w.door.seats {
				open += s.calls()
			}
		}}
		r.ServeHTTP(answer, req)
		if answer.Code != http.StatusOK || wrote == 0 || open != 0 {
			t.Errorf("%s: %d %s, %d pieces, %d calls open while the answer left", c.model, answer.Code, answer.Body, wrote, open)
		}
	}
}

// A sound that is too long for a slow Mac goes to a faster one. Where there is none the customer hears it soon, and
// how long it may be.
func TestASoundThatIsTooLongForAComputer(t *testing.T) {
	const model = "whisper-large-v3-turbo"
	send := func(w *world, sound []byte) *http.Response {
		w.t.Helper()
		body, contentType := form(sound, "model", model)
		return w.post("/v1/ai/audio/transcriptions", contentType, body)
	}
	refused := func(w *world, sound []byte, seconds, minutes string) {
		w.t.Helper()
		resp := send(w, sound)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		says(w.t, resp, http.StatusRequestEntityTooLarge, "too_slow")
		if got := resp.Header.Get("Iogrid-Longest-Sound-S"); got != seconds || !strings.Contains(string(raw), "at most "+minutes+" minutes") {
			w.t.Errorf("the customer reads %q and %s, want %s", got, raw, seconds)
		}
	}
	packed := []byte("a packed sound: nobody knows its length before it is read")

	t.Run("a faster one takes it", func(t *testing.T) {
		gone := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
		w := newWorld(t, model, slow("150"), slow("300"), gone, hears)
		w.homes[3].checked = true
		for range 12 { // a no because of the length is none of the two attempts
			if resp := send(w, packed); resp.StatusCode != http.StatusOK {
				t.Errorf("%d", resp.StatusCode)
			}
			w.settled() // the customer has his answer a moment before the only good one is free again
		}
		for w.homes[0].asked == 0 || w.homes[1].asked == 0 { // each has said by then how long it may be
			w.settled()
			w.door.mu.Lock()
			clear(w.door.seats) // or it stays with the one that has answered
			w.door.mu.Unlock()
			_ = send(w, packed)
		}
		asked := w.homes[0].asked + w.homes[1].asked
		for range 8 {
			if resp := send(w, plainSound(301)); resp.StatusCode != http.StatusOK {
				t.Errorf("%d", resp.StatusCode)
			}
			w.settled()
		}
		if now := w.homes[0].asked + w.homes[1].asked; now != asked {
			t.Errorf("a sound whose length is known went %d times to a Mac that does not take it", now-asked)
		}
		// All others are at work: then it is worth to come again.
		w.homes[2].err, w.homes[3].err = line.ErrBusy, line.ErrBusy
		says(t, send(w, plainSound(301)), http.StatusServiceUnavailable, "model_busy")
	})
	t.Run("one breaks off while the other is at work", func(t *testing.T) {
		gone := func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
		for range 8 { // whichever of them is asked first
			w := newWorld(t, model, gone, hears)
			w.homes[1].err = line.ErrBusy
			says(t, send(w, packed), http.StatusServiceUnavailable, "model_busy")
			w.homes[1].err = nil

			// The same when the door itself knows that this one has enough to do.
			m, no := w.door.model(model, Transcript)
			if no != nil {
				t.Fatal(no)
			}
			var calls int
			for ok := true; ok; calls++ {
				_, ok = w.door.sit(workspace, m.AtOnce, []programs.Run{w.homes[1].run})
			}
			says(t, send(w, packed), http.StatusServiceUnavailable, "model_busy")
			for range calls - 1 {
				w.door.leave(w.homes[1].run.ID, workspace, false)
			}
			if resp := send(w, packed); resp.StatusCode != http.StatusOK {
				t.Errorf("%d", resp.StatusCode)
			}
		}
	})
	t.Run("there is none", func(t *testing.T) {
		w := newWorld(t, model, slow("150"), slow("300"))
		refused(w, packed, "300", "5")
		if a, b := w.homes[0].asked, w.homes[1].asked; b != 1 || a > 1 {
			t.Errorf("they were asked %d and %d times", a, b)
		}
		w.homes[1].gone = true
		refused(w, packed, "150", "2.5")
		before := w.homes[0].asked
		refused(w, plainSound(151), "150", "2.5")
		if w.homes[0].asked != before {
			t.Error("the sound was sent although its length is known")
		}
		w.costs()
	})
	t.Run("a shorter one goes there", func(t *testing.T) {
		says := "150"
		w := newWorld(t, model, func(rw http.ResponseWriter, r *http.Request) {
			if says != "" {
				rw.Header().Set("Iogrid-Longest-Sound-S", says)
			}
			hears(rw, r)
		})
		// The first one tells it, and nothing of that goes to the customer.
		for _, sound := range [][]byte{plainSound(60), plainSound(150)} {
			if resp := send(w, sound); resp.StatusCode != http.StatusOK || resp.Header.Get("Iogrid-Longest-Sound-S") != "" {
				t.Errorf("%d %v", resp.StatusCode, resp.Header)
			}
		}
		refused(w, plainSound(200), "150", "2.5")
		says = "" // it has measured itself anew, and takes as long ones as any
		for _, sound := range [][]byte{plainSound(60), plainSound(200)} {
			if resp := send(w, sound); resp.StatusCode != http.StatusOK {
				t.Errorf("%d", resp.StatusCode)
			}
		}
	})
	t.Run("an old word does not count", func(t *testing.T) {
		w := newWorld(t, model, hears)
		w.door.longest["pc-1/"+model] = takes{time.Second, time.Now().Add(-2 * time.Hour)}
		if resp := send(w, plainSound(200)); resp.StatusCode != http.StatusOK {
			t.Errorf("%d", resp.StatusCode)
		}
	})
	for _, wrong := range []string{"", "0", "-1", "1e3", "99999"} {
		w := newWorld(t, model, slow(wrong))
		says(t, send(w, packed), http.StatusBadRequest, "bad_request")
	}
	t.Run("it was too slow", func(t *testing.T) {
		never := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) }
		w := newWorld(t, model, never, never)
		says(t, send(w, packed), http.StatusGatewayTimeout, "too_slow")
		if asked := w.homes[0].asked + w.homes[1].asked; asked != 1 {
			t.Errorf("the customer waited %d times", asked)
		}
		w.costs()
	})
}

// What a computer says about its own work comes from somebody's home.
func TestHowLong(t *testing.T) {
	for _, c := range []struct{ name, says, want string }{
		{"Iogrid-Compute-Ms", "812", "812"}, {"Iogrid-First-Sound-Ms", "0", "0"}, {"Iogrid-Computed-On", "neural-engine", "neural-engine"},
		{"Iogrid-Compute-Ms", "-1", ""}, {"Iogrid-Compute-Ms", "1e3", ""}, {"Iogrid-Compute-Ms", "99999999999", ""},
		{"Iogrid-Computed-On", "<b>", ""}, {"Set-Cookie", "a=b", ""}, {"Iogrid-Compute-Ms", "", ""},
	} {
		w := newWorld(t, "whisper-large-v3-turbo", func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set(c.name, c.says)
			_, _ = io.WriteString(rw, `{"duration":1.5,"text":"runs"}`)
		})
		body, contentType := form([]byte("a sound"), "model", "whisper-large-v3-turbo")
		resp := w.post("/v1/ai/audio/transcriptions", contentType, body)
		if got := resp.Header.Get(c.name); resp.StatusCode != http.StatusOK || got != c.want {
			t.Errorf("%s: %q: %d %q, want %q", c.name, c.says, resp.StatusCode, got, c.want)
		}
	}
}

func TestHowLongASoundCanBe(t *testing.T) {
	wav := make([]byte, 44+32000*14)
	copy(wav, "RIFF....WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data")
	if got := (&recording{sound: wav}).longest().Round(time.Second); got != 14*time.Second {
		t.Errorf("14 s of plain sound can be %s", got)
	}
	if got := (&recording{sound: make([]byte, 7500)}).longest(); got != 10*time.Second {
		t.Errorf("7500 bytes of packed sound can be %s", got)
	}
	// Its own length, where nothing else in the file counts.
	endless := plainSound(61)
	copy(endless[52:], "\xff\xff\xff\xff") // as a program writes it that does not know the end
	for name, c := range map[string]struct {
		sound []byte
		want  time.Duration
	}{
		"a plain one": {plainSound(61), 61 * time.Second}, "with a name behind it": {append(plainSound(61), plainSound(9)...), 61 * time.Second},
		"without a length": {endless, 61 * time.Second}, "it breaks off": {plainSound(61)[:46], 0}, "packed": {make([]byte, 7500), 0},
		"no rate": {append([]byte("RIFF....WAVEfmt \x10\x00\x00\x00\x01\x00\x00\x00"), make([]byte, 90)...), 0},
	} {
		if got := (&recording{sound: c.sound}).plain(); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestSpeech(t *testing.T) {
	const good = `{"model":"piper","input":"` + secretWord + `","voice":"norman","response_format":"opus"}`
	w := newWorld(t, "piper", func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Iogrid-First-Sound-Ms", "140")
		if got, _ := io.ReadAll(r.Body); string(got) != `{"model":"piper","input":"`+secretWord+`","voice":"norman","response_format":"opus","speed":1}` {
			t.Errorf("the model gets %s", got)
		}
		for range 3 {
			_, _ = rw.Write(make([]byte, 40<<10))
			_ = http.NewResponseController(rw).Flush()
		}
	})
	resp := w.post("/v1/ai/audio/speech", "application/json", strings.NewReader(good))
	if got, err := io.ReadAll(resp.Body); err != nil || len(got) != 120<<10 || resp.Header.Get("Content-Type") != "audio/ogg" || resp.Header.Get("Iogrid-First-Sound-Ms") != "140" {
		t.Errorf("%d bytes, %v, %v", len(got), resp.Header, err)
	}
	w.costs(10)
	for _, wrong := range []string{
		strings.Replace(good, "norman", "alloy", 1), strings.Replace(good, "opus", "flac", 1), strings.Replace(good, secretWord, " ", 1),
		strings.Replace(good, `"input"`, `"instructions":"loud","input"`, 1), strings.Replace(good, `"input"`, `"speed":9,"input"`, 1),
		strings.Replace(good, secretWord, strings.Repeat("a", 4097), 1),
	} {
		says(t, w.post("/v1/ai/audio/speech", "application/json", strings.NewReader(wrong)), http.StatusBadRequest, "bad_request")
	}

	w = newWorld(t, "piper", func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write(make([]byte, 40<<10))
		_ = http.NewResponseController(rw).Flush()
		panic(http.ErrAbortHandler)
	})
	resp = w.post("/v1/ai/audio/speech", "application/json", strings.NewReader(good))
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("half a sound is taken for a whole one")
	}
	w.costs()
}

func TestTheSettingOfThePrograms(t *testing.T) {
	id := strings.Repeat("0a", 16)
	other := strings.Repeat("1b", 16)
	got, err := Programs("gpt-oss-20b=" + id + ", piper=" + id + " piper=" + other)
	if err != nil || len(got) != 2 || !slices.Equal(got["piper"], []string{id, other}) {
		t.Errorf("%v, %v", got, err)
	}
	for _, wrong := range []string{"", "gpt-9=" + id, "piper", "piper=1", "piper=" + id + " piper=" + id} {
		if _, err := Programs(wrong); err == nil {
			t.Errorf("%q is taken", wrong)
		}
	}
}

// The table for people says the same as the one that is used.
func TestTheTableForPeople(t *testing.T) {
	doc, err := os.ReadFile("../../../../../docs/operator/ai-models.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range Models {
		card, price := "none", ""
		if m.CardMemoryMiB > 0 {
			card = fmt.Sprintf("%d GB", m.CardMemoryMiB/1000)
		}
		switch m.Kind {
		case Chat:
			price = fmt.Sprintf("%s in, %s out", UnitPrice*credit.Amount(direct.ChatUnits(1_000_000, 0)), UnitPrice*credit.Amount(direct.ChatUnits(0, 1_000_000)))
		case Transcript:
			price = (UnitPrice * credit.Amount(direct.TranscriptUnits(time.Minute))).String()
		case Speech:
			price = (UnitPrice * credit.Amount(direct.SpeechUnits(1000))).String()
		}
		if row := fmt.Sprintf("| `%s` | %s | %s | %s | %s |", m.Name, m.Kind, m.Licence, card, price); !strings.Contains(string(doc), row) {
			t.Errorf("docs/operator/ai-models.md does not have the row\n%s", row)
		}
	}
}

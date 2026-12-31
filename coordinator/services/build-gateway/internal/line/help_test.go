package line

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	away       = "22222222-2222-4222-8222-222222222222"
	itsPlace   = Place("00112233445566778899aabbccddeeff")
	otherPlace = Place("ffeeddccbbaa99887766554433221100")
)

// tables has a table for each computer.
type tables map[string]*table

func (n tables) Take(ctx context.Context, id, key string) (uint64, string, error) {
	return n[id].Take(ctx, id, key)
}

func (n tables) Sign(ctx context.Context, id string, number uint64) (bool, error) {
	return n[id].Sign(ctx, id, number)
}

func (n tables) Seen(context.Context, []string) (map[string]time.Time, error) { return nil, nil }

// question sends one to a place and reads the whole answer.
func (p *pod) question(t *testing.T, place Place, what string) (string, error) {
	t.Helper()
	resp, err := p.Help(t.Context(), string(place), what, []byte("q"))
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func says(what string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, what) }
}

func TestAPlaceInHello(t *testing.T) {
	for help, want := range map[string]Place{
		`"00112233445566778899aabbccddeeff"`:  itsPlace,
		`"00112233445566778899AABBCCDDEEFF"`:  "",
		`"00112233445566778899aabbccddeef"`:   "",
		`"00112233445566778899aabbccddeeff0"`: "",
		`"00112233445566778899aabbccddee/."`:  "",
		`""`:                                  "", `null`: "", `7`: "", `{"a":1}`: "", `["00112233445566778899aabbccddeeff"]`: "",
	} {
		m, err := Read([]byte(`{"t":"hello","help":` + help + `,"version":"0.2.0"}`))
		if err != nil || m != (Message{Kind: Hello, Version: "0.2.0", Help: want}) {
			t.Errorf("%s: %+v, %v", help, m, err)
		}
	}
	if raw, _ := json.Marshal(Message{Kind: Hello, Version: "1", Help: itsPlace}); string(raw) != `{"t":"hello","version":"1","help":"`+string(itsPlace)+`"}` {
		t.Errorf("%s", raw)
	}
}

func TestAYesInHello(t *testing.T) {
	for others, want := range map[string]Yes{`true`: true, `false`: false, `null`: false, `1`: false, `"true"`: false, `[true]`: false, `{"a":true}`: false} {
		m, err := Read([]byte(`{"t":"hello","help":"` + string(itsPlace) + `","help_others":` + others + `,"version":"0.2.0"}`))
		if err != nil || m != (Message{Kind: Hello, Version: "0.2.0", Help: itsPlace, HelpOthers: want}) {
			t.Errorf("%s: %+v, %v", others, m, err)
		}
	}
	if raw, _ := json.Marshal(Message{Kind: Hello, Version: "1", Help: itsPlace, HelpOthers: true}); string(raw) != `{"t":"hello","version":"1","help":"`+string(itsPlace)+`","help_others":true}` {
		t.Errorf("%s", raw)
	}
}

// Only a computer whose owner has said so is offered to other people, on its newest line.
func TestWhoHelpsOtherPeople(t *testing.T) {
	t.Parallel()
	n := tables{home: {}, away: {}}
	p := newPod(t, n)
	want := func(when string, places ...string) {
		t.Helper()
		got := p.ForOthers()
		slices.Sort(got)
		if !slices.Equal(got, places) {
			t.Errorf("%s: %v, want %v", when, got, places)
		}
	}
	let, begun := make(chan struct{}), make(chan struct{})
	first := newComputer(t, p, "", func(w http.ResponseWriter, _ *http.Request) {
		close(begun)
		<-let
		_, _ = io.WriteString(w, "first")
	}, itsPlace)
	newComputerOf(t, p, away, "", says("older"), otherPlace)
	want("nobody has said so")
	open := make(chan string, 1)
	go func() {
		got, err := p.question(t, itsPlace, "ask")
		open <- fmt.Sprint(got, " ", err)
	}()
	<-begun
	others := newComputerForOthers(t, p, first.key, says("for others"), itsPlace)
	want("one has", string(itsPlace))
	// The one before still answers what is open there: nothing breaks off because of a click.
	time.Sleep(100 * time.Millisecond)
	close(let)
	if got := <-open; got != "first <nil>" {
		t.Errorf("the question that was open: %s", got)
	}
	if got, err := p.question(t, itsPlace, "let-in"); got != "for others" {
		t.Errorf("%q, %v", got, err)
	}
	newComputer(t, p, others.key, says("again"), itsPlace)
	want("off again")
	if got, err := p.question(t, itsPlace, "ask"); got != "again" {
		t.Errorf("%q, %v", got, err)
	}
	// Without a place it is no yes to anything, and it goes with the line.
	last := newComputerForOthers(t, p, "", says("x"), "")
	want("without a place")
	last = newComputerForOthers(t, p, last.key, says("x"), itsPlace)
	want("on", string(itsPlace))
	_ = last.ws.CloseNow()
	eventually(t, "its line to be over", func() bool { return len(p.ForOthers()) == 0 })
}

// A computer that an administrator stops gets no iPhone of somebody else any more, and answers none, on the line that is
// open. Neither while nobody can say whether it is stopped. Once it may work again it helps again.
func TestAStoppedComputerHelpsNobodyElse(t *testing.T) {
	t.Parallel()
	of := &computers{}
	p := newPodWith(t, tables{home: {}, away: {}}, of)
	strangers := newComputerForOthers(t, p, "", says("yes"), itsPlace)
	newComputerOf(t, p, away, "", says("own"), otherPlace)
	want := func(when string, helps bool) {
		t.Helper()
		eventually(t, when, func() bool { return (len(p.ForOthers()) == 1) == helps })
		for _, what := range []string{"let-in", "ask", "join"} {
			got, err := p.question(t, itsPlace, what)
			if helps && got != "yes" || !helps && !errors.Is(err, ErrGone) {
				t.Errorf("%s, %s: %q, %v", when, what, got, err)
			}
		}
		if p.Helps(string(itsPlace)) != helps {
			t.Errorf("%s: Helps says %v", when, !helps)
		}
		if !p.Alive(home) {
			t.Errorf("%s: its line is over", when)
		}
	}
	want("at first", true)
	of.set(home, false)
	want("stopped while its line stands", false)
	of.set("", false)
	want("it may work again", true)
	of.set("", true)
	want("nobody can say", false)
	of.set(home, false)
	newComputerForOthers(t, p, strangers.key, says("yes"), itsPlace)
	if got := p.ForOthers(); len(got) != 0 {
		t.Errorf("stopped before its line stood: %v", got)
	}
	want("stopped before its line stood", false)
	// Whoever helps his own iPhone alone goes on: that is nothing new for anybody else.
	of.set(away, false)
	time.Sleep(3 * p.of(signEvery))
	if got, err := p.question(t, otherPlace, "ask"); got != "own" {
		t.Errorf("a stopped computer and the iPhone of its owner: %q, %v", got, err)
	}
}

func TestAQuestionGoesToItsPlace(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	newComputer(t, p, "", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusTeapot)
		_, _ = fmt.Fprintf(w, "%s %s %s %d %v %s", r.Method, r.RequestURI, r.Host, r.ContentLength, r.Header, b)
	}, itsPlace)
	for _, what := range []string{"join", "ask"} {
		want := "POST /v1/help/" + string(itsPlace) + "/" + what + " localhost 1 map[Content-Length:[1] Content-Type:[application/json]] q"
		if got, err := p.question(t, itsPlace, what); err != nil || got != want {
			t.Errorf("%s\nwant\n%s\n%v", got, want, err)
		}
	}
	for _, place := range []Place{otherPlace, ""} {
		if got, err := p.question(t, place, "ask"); !errors.Is(err, ErrGone) {
			t.Errorf("%q, which nobody has: %q, %v", place, got, err)
		}
	}
}

func TestTheFirstComputerKeepsItsPlace(t *testing.T) {
	t.Parallel()
	n := tables{home: {}, away: {}}
	p := newPod(t, n)
	want := func(when string, place Place, answer string) {
		t.Helper()
		got, err := p.question(t, place, "ask")
		if got != answer || answer == "" && !errors.Is(err, ErrGone) {
			t.Errorf("%s: %q, %v, want %q", when, got, err, answer)
		}
	}
	first := newComputer(t, p, "", says("first"), itsPlace)
	second := newComputerOf(t, p, away, "", says("second"), itsPlace)
	want("a second one with the same place", itsPlace, "first")
	if !p.Alive(away) {
		t.Error("the second one has no line because of its place")
	}

	// It comes again, as after a break, and with another place, as when it was switched off and on.
	again := newComputer(t, p, first.key, says("again"), itsPlace)
	want("the first one on its next line", itsPlace, "again")
	moved := newComputer(t, p, again.key, says("moved"), otherPlace)
	want("with another place", otherPlace, "moved")
	want("its old place", itsPlace, "")
	off := newComputer(t, p, moved.key, says("off"), "")
	want("switched off", otherPlace, "")

	// A place that is free again is for whoever opens a line with it.
	newComputerOf(t, p, away, second.key, says("second"), itsPlace)
	want("the second one on a new line", itsPlace, "second")
	newComputer(t, p, off.key, says("first"), itsPlace)
	want("the first one comes too late", itsPlace, "second")
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.places) != 1 {
		t.Errorf("%d places are known", len(p.places))
	}
}

func TestAPlaceGoesWithTheLine(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	arrived := make(chan struct{})
	c := newComputer(t, p, "", func(_ http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-r.Context().Done()
	}, itsPlace)
	failed := make(chan error, 1)
	go func() {
		_, err := p.question(t, itsPlace, "ask")
		failed <- err
	}()
	<-arrived
	_ = c.ws.CloseNow()
	select {
	case err := <-failed:
		if !errors.Is(err, ErrGone) {
			t.Errorf("the open one: %v", err)
		}
	case <-time.After(soon):
		t.Fatal("the open one waits")
	}
	if _, err := p.question(t, itsPlace, "ask"); !errors.Is(err, ErrGone) {
		t.Errorf("the next one: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.places) != 0 {
		t.Error("the place is still known")
	}
}

// Questions for help and the requests of customers have places of their own on a line: neither takes one from the
// other.
func TestQuestionsTakeNothingFromRuns(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	let := make(chan struct{})
	newComputer(t, p, "", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		select {
		case <-let:
		case <-r.Context().Done():
		}
	}, itsPlace)
	var open []*http.Response
	keep := func(what string, resp *http.Response, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		open = append(open, resp)
	}
	for i := range helpAtOnce {
		resp, err := p.Help(t.Context(), string(itsPlace), "ask", nil)
		keep(fmt.Sprint("question ", i), resp, err)
	}
	if _, err := p.Help(t.Context(), string(itsPlace), "ask", nil); !errors.Is(err, ErrBusy) {
		t.Errorf("one more question: %v", err)
	}
	for i := range mostOnLine {
		ctx, cancel := context.WithTimeout(t.Context(), soon)
		defer cancel()
		resp, err := p.Do(ctx, home, fmt.Sprintf("%032x", i/AtOnce), ask("GET", "/", nil))
		keep(fmt.Sprint("request ", i), resp, err)
	}
	if _, err := p.Do(t.Context(), home, run, ask("GET", "/", nil)); !errors.Is(err, ErrBusy) {
		t.Errorf("one more request: %v", err)
	}
	_ = open[0].Body.Close()
	resp, err := p.Help(t.Context(), string(itsPlace), "ask", nil)
	keep("a question beside all requests", resp, err)
	close(let)
	for _, resp := range open {
		_ = resp.Body.Close()
	}
	l := p.line()
	eventually(t, "every place to be free", func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.all+l.helping == 0
	})
}

func TestOnlySoManyQuestionsInAMinute(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	newComputer(t, p, "", says("x"), itsPlace)
	l := p.line()
	// The minute of this test is an hour, or it might be over too early.
	l.mu.Lock()
	l.minute = time.Now().Add(time.Hour)
	l.mu.Unlock()
	for i := range helpAMinute {
		if got, err := p.question(t, itsPlace, "ask"); got != "x" {
			t.Fatalf("question %d: %v", i, err)
		}
	}
	if _, err := p.question(t, itsPlace, "ask"); !errors.Is(err, ErrBusy) {
		t.Errorf("one more: %v", err)
	}
	if got, err := p.do(t, run, ask("GET", "/", nil)); got != "x" {
		t.Errorf("a request of a customer: %v", err)
	}
	l.mu.Lock()
	l.minute = time.Now().Add(-p.of(time.Minute))
	l.mu.Unlock()
	if got, err := p.question(t, itsPlace, "ask"); got != "x" {
		t.Errorf("in the next minute: %v", err)
	}
}

// A line that takes nothing new goes on until its last question has its answer.
func TestALineEndsAfterItsLastQuestion(t *testing.T) {
	t.Parallel()
	p := newPod(t, &table{})
	let := make(chan struct{})
	c := newComputer(t, p, "", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		<-let
		_, _ = io.WriteString(w, "x")
	}, itsPlace)
	resp, err := p.Help(t.Context(), string(itsPlace), "ask", nil)
	if err != nil {
		t.Fatal(err)
	}
	p.line().drain()
	if _, err := p.question(t, itsPlace, "ask"); !errors.Is(err, ErrGone) {
		t.Errorf("a new one: %v", err)
	}
	close(let)
	if b, err := io.ReadAll(resp.Body); err != nil || !strings.HasPrefix(string(b), "x") {
		t.Errorf("%q, %v", b, err)
	}
	_ = resp.Body.Close()
	if why := c.overWith(t); why != ByeReplaced {
		t.Errorf("it ended with %q", why)
	}
}

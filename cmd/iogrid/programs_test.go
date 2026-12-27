package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const aProgram = "0123456789abcdef0123456789abcdef"

// programService answers like docs/contracts/programs-v1.md: one program, which is one step
// further each time somebody asks for it.
type programService struct {
	t *testing.T

	mu       sync.Mutex
	views    []programView // the last one stays
	list     []programView
	refuse   map[string]string // the answer to an order
	status   int
	ordered  []programOrder
	keys     []string
	deleted  int
	runs     []string // what each run has written; the last one is that of now
	asked    int
	onDelete func()
}

func (s *programService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	answer := func(status int, body any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	if r.Header.Get("Authorization") != "Bearer key" {
		s.t.Errorf("%s %s without the key", r.Method, r.URL)
	}
	now := func() programView {
		p := s.views[0]
		if len(s.views) > 1 {
			s.views = s.views[1:]
		}
		return p
	}
	switch what := r.Method + " " + r.URL.Path; what {
	case "POST /v1/programs":
		var in programOrder
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			s.t.Error(err)
		}
		s.ordered, s.keys = append(s.ordered, in), append(s.keys, r.Header.Get("Idempotency-Key"))
		if s.refuse != nil {
			answer(s.status, s.refuse)
			return
		}
		if len(s.ordered) == 1 {
			answer(502, map[string]string{"error": "bad_gateway", "message": "come again"})
			return
		}
		answer(201, now())
	case "GET /v1/programs":
		answer(200, map[string]any{"programs": s.list})
	case "GET /v1/programs/" + aProgram:
		answer(200, now())
	case "DELETE /v1/programs/" + aProgram:
		s.deleted++
		answer(202, now())
		if s.onDelete != nil {
			s.onDelete()
		}
	case "GET /v1/programs/" + aProgram + "/logs":
		s.asked++
		if len(s.runs) == 0 {
			answer(404, map[string]string{"error": "not_found", "message": "no log"})
			return
		}
		run := 0
		if len(s.runs) > 1 && s.asked > 2 {
			run = len(s.runs) - 1
		}
		text := s.runs[run]
		from, err := strconv.Atoi(r.URL.Query().Get("from"))
		if err != nil {
			s.t.Error(err)
		}
		from = min(from, len(text))
		to := min(from+5, len(text)) // it never gives everything at once
		w.Header().Set("Iogrid-Run", strconv.Itoa(run+1))
		w.Header().Set("Iogrid-Next", strconv.Itoa(to))
		_, _ = io.WriteString(w, text[from:to])
	default:
		s.t.Errorf("unexpected call: %s", what)
	}
}

func startPrograms(t *testing.T, s *programService) (*buildClient, *strings.Builder) {
	t.Helper()
	s.t = t
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	said, mu := &strings.Builder{}, sync.Mutex{}
	c := newBuildClient(srv.URL, "key", func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(said, format+"\n", args...)
	})
	c.first = time.Millisecond
	return c, said
}

func inState(state string, more func(*programView)) programView {
	p := programView{ID: aProgram, Name: "speech", State: state, PerMinute: "0.12", Charged: "0.5",
		Order: programOrder{Copies: 1, EndsAfterSecs: 600}, Copies: []programCopy{{Copy: 1, State: state}}}
	if more != nil {
		more(&p)
	}
	return p
}

func endedWith(code int) programView {
	return inState("ended", func(p *programView) { p.Copies[0].ExitCode = &code })
}

func parsed(t *testing.T, stays bool, line string) *programOptions {
	t.Helper()
	o, err := parseProgram(stays, strings.Fields(line))
	if err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	return o
}

func TestPrograms_WhatIsOrdered(t *testing.T) {
	for line, want := range map[string]programOrder{
		"up example/app:1 --port 8080 --card 8G --copies 2 --country de": {Image: "example/app:1", Stays: true, Port: 8080, CardMemoryMiB: 8192, Copies: 2, Country: "DE"},
		"up --port=80 --ready /health example/app --internet --checked":  {Image: "example/app", Stays: true, Port: 80, Ready: "/health", Internet: true, Checked: true},
		"up example/app --cpus 2 --memory 512M --processor arm64":        {Image: "example/app", Stays: true, CPUs: 2, MemoryMiB: 512, Processor: "arm64"},
		"run busybox -- echo --port 1 -- x":                              {Image: "busybox", EndsAfterSecs: 3600, Arguments: []string{"echo", "--port", "1", "--", "x"}},
		"run --for 90s --memory 1.5GiB --name a busybox":                 {Image: "busybox", EndsAfterSecs: 90, MemoryMiB: 1536, Name: "a"},
	} {
		word, rest, _ := strings.Cut(line, " ")
		if got := parsed(t, word == "up", rest).order; !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %+v\nwant %+v", line, got, want)
		}
	}
	for line, want := range map[string]string{
		"up":                           "which image",
		"up --port 80":                 "which image",
		"up a b":                       "behind --",
		"up a --card 8":                "with its unit",
		"up a --card -1G":              "a number and its unit",
		"up a --memory NaNG":           "a number and its unit",
		"up a --for 1h":                "not defined",
		"run a --port 80":              "not defined",
		"run a --copies 2":             "not defined",
		"run a --for 7h":               "iogrid up",
		"run a --for 10ms":             "1s to 6h",
		"up a --set TOKEN=hunter22":    "only the name",
		"up a --set A-B":               "letters, digits",
		"up a --port 80 --set TOKEN=x": "environment variable TOKEN",
	} {
		word, rest, _ := strings.Cut(line, " ")
		_, err := parseProgram(word == "up", strings.Fields(rest))
		var usage usageError
		if !errors.As(err, &usage) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "hunter22") {
			t.Errorf("%s: the value is in what the tool says", line)
		}
	}
}

// What this tool orders is what the contract has as good orders.
func TestPrograms_TheContractsOrders(t *testing.T) {
	raw, err := os.ReadFile("../../docs/contracts/programs-v1/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Orders []struct {
			Order json.RawMessage `json:"order"`
		} `json:"orders"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil || len(vectors.Orders) == 0 {
		t.Fatal(err, len(vectors.Orders))
	}
	for _, v := range vectors.Orders {
		var in programOrder
		d := json.NewDecoder(strings.NewReader(string(v.Order)))
		d.DisallowUnknownFields()
		if err := d.Decode(&in); err != nil {
			t.Errorf("%s: %v", v.Order, err)
		}
		var want, got any
		out, _ := json.Marshal(in)
		_ = json.Unmarshal(v.Order, &want)
		_ = json.Unmarshal(out, &got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %s, want %s", out, v.Order)
		}
	}
}

func TestPrograms_SettingsNeverComeFromTheCommandLine(t *testing.T) {
	t.Setenv("FROM_ENV", "a value")
	o := parsed(t, true, "a --set FROM_ENV --set ASKED")
	err := o.readSettings(func(name string) (string, error) { return "typed for " + name, nil })
	if want := map[string]string{"FROM_ENV": "a value", "ASKED": "typed for ASKED"}; err != nil || !reflect.DeepEqual(o.order.Settings, want) {
		t.Errorf("%v, %v", o.order.Settings, err)
	}
}

func TestUp_PrintsTheAddress(t *testing.T) {
	const url = "https://programs.example/v1/programs/" + aProgram + "/http/"
	s := &programService{views: []programView{inState("waiting", nil), inState("fetching", nil), inState("starting", nil),
		inState("ready", func(p *programView) { p.URL, p.Order.Copies = url, 2 })}}
	c, said := startPrograms(t, s)
	var out strings.Builder
	if err := c.up(context.Background(), parsed(t, true, "a --port 80 --copies 2"), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != url+"\n" {
		t.Errorf("printed %q", out.String())
	}
	// It was sent twice, because the first answer was lost, and is one order.
	if len(s.keys) != 2 || s.keys[0] == "" || s.keys[0] != s.keys[1] {
		t.Errorf("keys %q", s.keys)
	}
	for _, want := range []string{"0.12 GRID a minute", "1 of 2 copies", "speech (01234567) is ready", "iogrid stop 01234567"} {
		if !strings.Contains(said.String(), want) {
			t.Errorf("does not say %q:\n%s", want, said)
		}
	}
}

func TestUp_SaysWhyItDoesNotRun(t *testing.T) {
	s := &programService{views: []programView{inState("waiting", nil), inState("failed", func(p *programView) { p.Reason = "The image is not there." })}}
	c, _ := startPrograms(t, s)
	var out strings.Builder
	err := c.up(context.Background(), parsed(t, true, "a"), &out)
	if err == nil || !strings.Contains(err.Error(), "The image is not there. \"iogrid logs 01234567\"") || out.Len() > 0 {
		t.Errorf("%v, printed %q", err, out.String())
	}
}

// Ctrl-C ends the waiting, not the program, and the tool says that it costs.
func TestUp_InterruptedGoesOn(t *testing.T) {
	s := &programService{views: []programView{inState("waiting", nil)}}
	c, said := startPrograms(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := c.up(ctx, parsed(t, true, "a"), io.Discard); err == nil || s.deleted != 0 {
		t.Errorf("%v, stopped %d times", err, s.deleted)
	}
	if !strings.Contains(said.String(), "it goes on without the tool") {
		t.Error(said)
	}
}

// While programs are not switched on, the tool says so at once and does not try for minutes.
func TestUp_NotSwitchedOn(t *testing.T) {
	for _, code := range []string{"programs_off", "too_many"} {
		s := &programService{status: 503, refuse: map[string]string{"error": code, "message": "ioGrid does not take programs yet."}}
		c, _ := startPrograms(t, s)
		err := c.up(context.Background(), parsed(t, true, "a"), io.Discard)
		if err == nil || err.Error() != "ioGrid does not take programs yet." || len(s.ordered) != 1 {
			t.Errorf("%s: %v after %d calls", code, err, len(s.ordered))
		}
	}
}

func TestRun_ShowsTheLogAndEndsWithItsExitCode(t *testing.T) {
	s := &programService{runs: []string{"hello from the program\n"},
		views: []programView{inState("waiting", nil), inState("fetching", nil), inState("ready", nil), endedWith(7)}}
	c, said := startPrograms(t, s)
	var out strings.Builder
	code, err := c.run(context.Background(), parsed(t, false, "a -- x"), &out)
	if err != nil || code != 7 || out.String() != "hello from the program\n" {
		t.Errorf("exit code %d, %v, printed %q\n%s", code, err, out.String(), said)
	}
}

// Its computer goes off, and it begins anew on another one: the log too.
func TestRun_BeginsAnewOnAnotherComputer(t *testing.T) {
	s := &programService{runs: []string{"first run", "second run"}, views: []programView{inState("ready", nil)}}
	c, said := startPrograms(t, s)
	log := &programLog{c: c, id: aProgram, copyNo: 1}
	var out strings.Builder
	if err := log.rest(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "first runsecond run" || !strings.Contains(said.String(), "log begins anew") {
		t.Errorf("printed %q\n%s", out.String(), said)
	}
}

func TestRun_WhoFailed(t *testing.T) {
	began := time.Now().Add(-time.Hour)
	stopped := func(after time.Duration) programView {
		return inState("stopped", func(p *programView) {
			ended := began.Add(after)
			p.Copies[0].ReadyAt, p.EndedAt = &began, &ended
		})
	}
	for name, c := range map[string]struct {
		last programView
		want int
	}{
		"its time was up":            {stopped(10 * time.Minute), exitTimeout},
		"stopped from somewhere":     {stopped(time.Minute), exitService},
		"no computer had it":         {inState("failed", func(p *programView) { p.Reason = "No computer has this card." }), exitService},
		"it ended well":              {endedWith(0), 0},
		"a code that cannot be read": {endedWith(-1), exitService},
	} {
		client, said := startPrograms(t, &programService{views: []programView{c.last}})
		code, err := client.run(context.Background(), parsed(t, false, "a"), io.Discard)
		if err != nil || code != c.want {
			t.Errorf("%s: exit code %d, %v, want %d\n%s", name, code, err, c.want, said)
		}
	}
}

// Ctrl-C stops the program: somebody pays for it.
func TestRun_InterruptedStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &programService{runs: []string{"x"}, views: []programView{inState("ready", nil)}}
	c, said := startPrograms(t, s)
	time.AfterFunc(100*time.Millisecond, cancel)
	code, err := c.run(ctx, parsed(t, false, "a"), io.Discard)
	if code != exitCancelled || err != nil || s.deleted != 1 {
		t.Errorf("exit code %d, %v, stopped %d times\n%s", code, err, s.deleted, said)
	}
}

func TestPrograms_ListAndFind(t *testing.T) {
	const older, other = "fedcba9876543210fedcba9876543210", "01234567ffffffffffffffffffffffff"
	s := &programService{views: []programView{inState("ready", nil)}, list: []programView{
		inState("ready", func(p *programView) {
			p.Order.Image, p.URL = "ghcr.io/example/speech@sha256:abc", "https://x.example/"
		}),
		inState("waiting", func(p *programView) { p.ID, p.Name = other, "" }),
		inState("stopped", func(p *programView) { p.ID = older }),
	}}
	c, _ := startPrograms(t, s)
	ctx := context.Background()
	var now, all strings.Builder
	if err := errors.Join(c.listPrograms(ctx, false, &now), c.listPrograms(ctx, true, &all)); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(now.String(), "\n"); n != 3 || strings.Contains(now.String(), "sha256") || !strings.Contains(now.String(), "https://x.example/") {
		t.Errorf("%d lines:\n%s", n, now.String())
	}
	if n := strings.Count(all.String(), "\n"); n != 4 {
		t.Errorf("%d lines with all:\n%s", n, all.String())
	}
	for _, f := range []struct {
		which string
		live  bool
		want  string
		says  string
	}{
		{"speech", true, aProgram, ""},
		{"0123456789", false, aProgram, ""},
		{"01234567f", true, other, ""},
		{"01234567", false, "", "names 2 programs"},
		{"fedc", false, older, ""},
		{"fedc", true, "", "no program"},
		{"fe", false, "", "no program"},
		{older, true, older, ""},
	} {
		got, err := c.findProgram(ctx, f.which, f.live)
		if got != f.want || (err != nil) != (f.says != "") || err != nil && !strings.Contains(err.Error(), f.says) {
			t.Errorf("%s (live %v): %q, %v", f.which, f.live, got, err)
		}
	}
}

func TestLogs_OfOneThatIsOver(t *testing.T) {
	for _, follow := range []bool{false, true} {
		s := &programService{runs: []string{"a line\nanother one\n"}, views: []programView{endedWith(0)}}
		c, _ := startPrograms(t, s)
		var out strings.Builder
		if err := c.programLog(context.Background(), aProgram, 1, follow, &out); err != nil || out.String() != s.runs[0] {
			t.Errorf("follow %v: %q, %v", follow, out.String(), err)
		}
	}
}

func TestStepLine(t *testing.T) {
	var file, terminal strings.Builder
	for _, s := range []*stepLine{{to: &file, since: time.Now()}, {to: &terminal, moves: true, since: time.Now()}} {
		for _, state := range []string{"waiting", "fetching", "fetching", "ready"} {
			p := inState(state, nil)
			s.show(&p)
		}
		s.end()
	}
	if want := "iogrid: 1 of 4: waits for a computer\niogrid: 2 of 4: the computer fetches the image\niogrid: 4 of 4: ready\n"; file.String() != want {
		t.Errorf("%q", file.String())
	}
	if !strings.Contains(terminal.String(), "[##########----------] 2 of 4: the computer fetches the image, 0:00") {
		t.Errorf("%q", terminal.String())
	}
}

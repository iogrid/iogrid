package main

// The second reader's fault machine: every request of a run can go wrong in every way, once or
// several times, with somebody else of the team at work at any moment. After each run:
//  a) nothing that somebody else has made was changed
//  b) all that this run has made at Apple stands in its report, as made or as unknown
//  c) all that it calls made is there and is its own
//  d) exit code 0 only with every profile written, and 3 whenever something is unknown

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fault struct {
	at   int
	kind string
}

var kinds = []string{"429", "500 not made", "500 made", "cut not made", "cut made", "201 garbage", "2xx no id", "200 made", "202 made", "302 made", "stop before", "stop after", "dead after", "404", "409", "401", "403"}

var actors = []string{"nobody", "app", "app with more", "app as planned", "tunnel", "profile of that name", "fitting profile"}

// oneRun drives a run against the stand-in, handler by handler, without a network.
func oneRun(t *testing.T, a *apple, faults []fault, actAt int, do func()) (code int, text string, dir string) {
	raw, _ := json.Marshal(aPlan())
	base, err := os.MkdirTemp(t.TempDir(), "r")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "plan.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(base, "out")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	count, dead, took := 0, false, false
	ask := func(r *http.Request) *http.Response {
		w := httptest.NewRecorder()
		a.serve(w, r)
		return w.Result()
	}
	answer := func(r *http.Request, code int, body string) *http.Response {
		return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
	}
	way := tripper(func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		count++
		if count == actAt && do != nil {
			do()
		}
		if dead {
			return nil, errors.New("network is unreachable")
		}
		for _, f := range faults {
			if f.at != count {
				continue
			}
			switch f.kind {
			case "429":
				return answer(r, 429, `{"errors":[{"code":"RATE_LIMIT_EXCEEDED"}]}`), nil
			case "404", "409", "401", "403":
				var n int
				_, _ = fmt.Sscan(f.kind, &n)
				a.noScopes = a.noScopes || !took && (n == 401 || n == 403)
				return answer(r, n, `{"errors":[{"code":"X"}]}`), nil
			case "500 not made":
				return answer(r, 500, "outage"), nil
			case "500 made":
				ask(r)
				return answer(r, 500, "outage"), nil
			case "cut not made":
				return nil, io.ErrUnexpectedEOF
			case "cut made":
				ask(r)
				return nil, io.ErrUnexpectedEOF
			case "201 garbage":
				ask(r)
				return answer(r, 201, "<html>"), nil
			case "2xx no id":
				ask(r)
				return answer(r, 200, "{}"), nil
			case "200 made", "202 made":
				ok := ask(r)
				_, _ = fmt.Sscan(f.kind, &ok.StatusCode)
				return ok, nil
			case "302 made":
				ask(r)
				return answer(r, 302, ""), nil
			case "stop before":
				stop()
				return nil, context.Canceled
			case "stop after":
				ask(r)
				stop()
				return nil, context.Canceled
			case "dead after":
				ask(r)
				dead = true
				return nil, errors.New("connection reset")
			}
		}
		ok := ask(r)
		took = took || ok.StatusCode == 200
		return ok, nil
	})
	env := testEnv()
	var out, errs bytes.Buffer
	p := &program{apple: way, now: func() time.Time { return now }, getenv: func(n string) string { return env[n] }, out: &out, err: &errs,
		sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }}
	code = p.run(ctx, []string{"profiles", "--plan", file, "--make", "--out", dir})
	return code, out.String() + errs.String(), dir
}

func act(a *apple, actor string, others *[]*thing) {
	has := func(identifier string) bool {
		return slices.ContainsFunc(a.bundles, func(b *thing) bool { return b.attributes["identifier"] == identifier })
	}
	add := func(identifier string, caps ...string) {
		if has(identifier) {
			return
		}
		b := a.addBundle(identifier, caps...)
		b.attributes["name"] = "Of a sibling"
		p := a.addProfile("Store of a sibling "+identifier, b.id, "CERTLIVE03")
		p.attributes["profileType"] = "IOS_APP_STORE"
		*others = append(*others, b, p)
	}
	switch actor {
	case "app":
		add("org.example.app")
	case "app with more":
		add("org.example.app", "ASSOCIATED_DOMAINS")
	case "app as planned":
		add("org.example.app", "NETWORK_EXTENSIONS", "PUSH_NOTIFICATIONS")
	case "tunnel":
		add("org.example.app.tunnel")
	case "profile of that name":
		if !slices.ContainsFunc(a.profiles, func(p *thing) bool { return p.attributes["name"] == "Example App ad hoc" }) {
			*others = append(*others, a.addProfile("Example App ad hoc", a.addBundle("org.example.other").id, "CERTLIVE03", "DEVPHONE01"))
		}
	case "fitting profile":
		if i := slices.IndexFunc(a.bundles, func(b *thing) bool { return b.attributes["identifier"] == "org.example.app.tunnel" }); i >= 0 && slices.Contains(a.bundles[i].related["bundleIdCapabilities"], "NETWORK_EXTENSIONS") {
			*others = append(*others, a.addProfile("By hand", a.bundles[i].id, "CERTLIVE03", "DEVPHONE01", "DEVPHONE02"))
		}
	}
}

var (
	saysIdentifier = regexp.MustCompile(`(?m)^  identifier (\S+) with the name`)
	saysCapability = regexp.MustCompile(`(?m)^  capability "([A-Z_]+)" for (\S+)$`)
	saysProfile    = regexp.MustCompile(`(?m)^  profile "([^"]+)" for (\S+)$`)
)

func said(text string) (made, unknown []string) {
	i := strings.Index(text, "made: ")
	if i < 0 {
		return nil, nil
	}
	first, second, _ := strings.Cut(text[i:], "unknown: these may have been made")
	collect := func(s string) (all []string) {
		for _, m := range saysIdentifier.FindAllStringSubmatch(s, -1) {
			all = append(all, "bundleIds "+m[1])
		}
		for _, m := range saysCapability.FindAllStringSubmatch(s, -1) {
			all = append(all, "bundleIdCapabilities "+m[1])
		}
		for _, m := range saysProfile.FindAllStringSubmatch(s, -1) {
			all = append(all, "profiles "+m[1])
		}
		return all
	}
	return collect(first), collect(second)
}

// without takes each of b once out of a.
func without(a, b []string) []string {
	a = slices.Clone(a)
	for _, x := range b {
		if i := slices.Index(a, x); i >= 0 {
			a = slices.Delete(a, i, i+1)
		}
	}
	return a
}

func shape(all []*thing) string {
	var s []any
	for _, o := range all {
		s = append(s, o.id, o.attributes, o.related)
	}
	raw, _ := json.Marshal(s)
	return string(raw)
}

func TestThirdEveryFaultAtEveryRequest(t *testing.T) {
	if testing.Short() {
		t.Skip("some thousand runs")
	}
	var mu sync.Mutex // for what follows
	var lanes sync.WaitGroup
	free := make(chan struct{}, runtime.NumCPU())
	runs, bad := 0, map[string]int{}
	codes, after, why := map[int]int{}, map[int]int{}, map[string]int{}
	reasons := []string{"with other capabilities", "without the right for", "another team", "Apple answers", "does not show"}
	one := func(faults []fault, actor string, actAt, hide int) {
		a := newApple(t)
		a.noScopes = false
		a.hide = hide
		var others []*thing
		var before string
		code, text, dir := oneRun(t, a, faults, actAt, func() {
			act(a, actor, &others)
			before = shape(others)
		})
		tell := func(what string) {
			mu.Lock()
			defer mu.Unlock()
			bad[what]++
			if bad[what] <= 3 {
				t.Errorf("%s\nfaults %v, %q at %d, lists hidden %d, exit %d\nApple has from us %v\n%s", what, faults, actor, actAt, hide, code, a.made, text)
			}
		}
		if len(others) > 0 && shape(others) != before {
			tell("a) something of somebody else was changed")
		}
		made, unknown := said(text)
		if left := without(a.made, append(slices.Clone(made), unknown...)); len(left) > 0 {
			tell(fmt.Sprintf("b) made at Apple and not told: %v", left[0][:strings.Index(left[0], " ")]))
		}
		if left := without(made, a.made); len(left) > 0 {
			tell(fmt.Sprintf("c) told as made and not made by this run: %v", left[0][:strings.Index(left[0], " ")]))
		}
		n := 0
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".mobileprovision") {
					n++
				}
			}
		}
		if (code == 0) != (n == 2) {
			tell("d) exit code 0 without all profiles, or the other way round")
		}
		if len(unknown) > 0 && code != exitUnsure {
			tell("d) something is unknown and the exit code is not 3")
		}
		if strings.Contains(text, "delete") && !strings.Contains(text, "Nothing has to be deleted") && !strings.Contains(text, "nothing has to be deleted") {
			tell("it tells somebody to delete something")
		}
		// And the run after it, with Apple in good health and nobody else at work.
		a.hide, a.noScopes = 0, false
		a.made = nil
		second, text2, _ := oneRun(t, a, nil, 0, nil)
		mu.Lock()
		codes[code]++
		after[second]++
		mu.Unlock()
		if len(others) > 0 && shape(others) != before {
			text = text2
			tell("second run, a) something of somebody else was changed")
		}
		made, unknown = said(text2)
		if left := without(a.made, made); len(left) > 0 || len(unknown) > 0 {
			text = text2
			tell("second run, b) made at Apple and not told")
		}
		if second != 0 {
			for _, want := range reasons {
				if strings.Contains(text2, want) {
					mu.Lock()
					why[want]++
					mu.Unlock()
				}
			}
		}
	}
	try := func(faults []fault, actor string, actAt, hide int) {
		runs++
		free <- struct{}{}
		lanes.Go(func() {
			one(faults, actor, actAt, hide)
			<-free
		})
	}
	clean := newApple(t)
	if r := clean.run(t, aPlan(), t.TempDir(), "--make"); r.code != 0 {
		t.Fatal(r.err)
	}
	all := len(clean.requests)
	for at := 1; at <= all+2; at++ {
		for i, k := range kinds {
			try([]fault{{at, k}}, "nobody", 0, 0)
			for d := range 2 {
				try([]fault{{at, k}}, actors[1+(at+i+3*d)%(len(actors)-1)], at+d, 0)
			}
		}
	}
	single := runs
	r := rand.New(rand.NewSource(24))
	for range 1500 {
		var f []fault
		at := 5 + r.Intn(all/2)
		for range 1 + r.Intn(4) {
			f = append(f, fault{at, kinds[r.Intn(len(kinds))]})
			at += 1 + r.Intn(3)
		}
		try(f, actors[r.Intn(len(actors))], 5+r.Intn(all-5), r.Intn(3)*r.Intn(14))
	}
	lanes.Wait()
	t.Logf("THIRD a run has %d requests; %d runs with one fault, %d with several; exit codes %v; broken promises %v; the run after it: exit codes %v, why not 0: %v", all, single, runs-single, codes, bad, after, why)
}

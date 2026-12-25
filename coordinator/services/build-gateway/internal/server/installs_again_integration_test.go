//go:build integration

package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The answer to the use of a link can get lost on its way, and then the link is used. With an
// attempt, a secret that the helper has drawn before, the same request gets the same answer again.

func (p *phones) keyIn(raw []byte) string {
	p.Helper()
	var in installed
	if err := json.Unmarshal(raw, &in); err != nil || len(in.Key) != 43 {
		p.Fatalf("no key in %s", raw)
	}
	return in.Key
}

func TestInstalls_TheSameAttemptAgain(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	ref, attempt := p.link("key-of-ada", build), install.NewSecret().Reveal()

	// A slip is told at once, and uses nothing up.
	for what, body := range map[string]string{
		"empty": tryBody(ref, ""), "cut": tryBody(ref, attempt[:42]), "longer": tryBody(ref, attempt+"A"), "a word": tryBody(ref, "again"),
		"a number": `{"reference":"` + ref + `","attempt":7}`, "a list": `{"reference":"` + ref + `","attempt":["` + attempt + `"]}`,
	} {
		p.wants(what, 400, "invalid_attempt", "POST", use, "", body)
	}
	p.wants("no whole link", 404, "link_unknown", "POST", use, "", tryBody(ref[:42], attempt))

	first := p.wants("the first", 201, "", "POST", use, "", tryBody(ref, attempt))
	key := p.keyIn(first)
	again := func(when string) {
		t.Helper()
		for pod := range p.pods {
			if status, _, raw, _ := p.ask(pod, "POST", use, "", tryBody(ref, attempt)); status != 201 || string(raw) != string(first) {
				t.Errorf("%s: %d %s, want %s", when, status, raw, first)
			}
		}
	}
	again("the same again")
	p.wants("the key", 200, "", "GET", app, key, "")
	if n := p.count("build_gateway_installations"); n != 1 {
		t.Errorf("%d installations", n)
	}

	// Without the attempt the link works once, as before.
	p.wants("a look", 410, "link_used", "POST", look, "", refBody(ref))
	p.wants("without it", 410, "link_used", "POST", use, "", refBody(ref))
	p.wants("null is without it", 410, "link_used", "POST", use, "", `{"reference":"`+ref+`","attempt":null}`)
	p.wants("another one", 410, "link_used", "POST", use, "", tryBody(ref, install.NewSecret().Reveal()))
	p.wants("the key as one", 410, "link_used", "POST", use, "", tryBody(ref, key))

	// The link has used up its day, and the maker has a newer version: the answer is that of the
	// installation.
	p.later(install.LinkLife + time.Hour)
	p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "2.0")))
	p.sweep()
	again("a day later")

	// The same attempt for another link is another installation, and ends the first one.
	next := p.wants("the next link", 201, "", "POST", use, "", tryBody(p.link("key-of-ada", build), attempt))
	if p.keyIn(next) == key {
		t.Error("two links gave the same key")
	}
	link := string(p.wants("replaced meanwhile", 410, "replaced", "POST", use, "", tryBody(ref, attempt)))
	if withKey := string(p.wants("the key says the same", 410, "replaced", "GET", app, key, "")); withKey != link {
		t.Errorf("the link says %s, the key %s", link, withKey)
	}

	last := p.linkAnswer("key-of-ada", build, "")
	mine := last.reference(t)
	p.wants("one more", 201, "", "POST", use, "", tryBody(mine, attempt))
	p.wants("take it back", 204, "", "DELETE", linksOf(build)+"/"+last.ID, "key-of-ada", "")
	p.wants("withdrawn meanwhile", 410, "withdrawn", "POST", use, "", tryBody(mine, attempt))
}

// A key is made out of the reference, so the service never asks with that of another link. The
// store does not rely on it.
func TestInstalls_AKeyOpensOnlyItsOwnLink(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	first, _ := install.ParseSecret(p.link("key-of-ada", build))
	p.redeem(first.Reveal())
	key, _ := install.ParseSecret(p.redeem(p.link("key-of-ada", build)).Key)
	if l, _, err := p.installs[0].Store.Redeem(context.Background(), first.Hash(), key.Hash(), p.now()); !errors.Is(err, install.ErrLinkUsed) {
		t.Errorf("the first link with the key of the second: %v, %v", l, err)
	}
}

// Two helpers with one link, each of which asks many times at the same moment: one of them has it.
func TestInstalls_TwoAttemptsAtOnce(t *testing.T) {
	p := newPhones(t, install.Limits{DailyLinks: 1000}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	for range 20 {
		ref := p.link("key-of-ada", build)
		attempts := [2]string{install.NewSecret().Reveal(), install.NewSecret().Reveal()}
		var mu sync.Mutex
		answers := [2]map[string]int{{}, {}}
		start := make(chan struct{})
		var all sync.WaitGroup
		for i := range 20 {
			all.Go(func() {
				<-start
				status, why, raw, _ := p.ask(i/2%2, "POST", use, "", tryBody(ref, attempts[i%2]))
				if status == 201 {
					why = string(raw)
				}
				mu.Lock()
				defer mu.Unlock()
				answers[i%2][why]++
			})
		}
		close(start)
		all.Wait()
		if answers[0]["link_used"] == 0 {
			answers[0], answers[1] = answers[1], answers[0]
		}
		if len(answers[0]) != 1 || answers[0]["link_used"] != 10 || len(answers[1]) != 1 || answers[1]["link_used"] != 0 {
			t.Fatalf("answers: %v", answers)
		}
	}
	if n := p.count(activeOwn); n != 1 {
		t.Errorf("%d installations go on", n)
	}
}

// What stands in front of us loses the connection after we have used the link. The helper gets a
// 502 that is not ours, and has the key with its second try.
func TestInstalls_TheAnswerGetsLost(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ref, attempt := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0"))), install.NewSecret().Reveal()
	lose := true
	breaks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := httptest.NewRecorder()
		p.pods[0].Config.Handler.ServeHTTP(answer, r)
		if lose {
			lose = false
			panic(http.ErrAbortHandler) // as a pod that stops
		}
		w.WriteHeader(answer.Code)
		_, _ = w.Write(answer.Body.Bytes())
	}))
	defer breaks.Close()
	to, err := url.Parse(breaks.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(to)
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	entry := httptest.NewServer(proxy)
	defer entry.Close()
	send := func() (int, []byte) {
		t.Helper()
		resp, err := http.Post(entry.URL+use, "application/json", strings.NewReader(tryBody(ref, attempt)))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, raw
	}
	if status, raw := send(); status != 502 || len(raw) != 0 {
		t.Fatalf("%d %s", status, raw)
	}
	p.wants("the link is used", 410, "link_used", "POST", look, "", refBody(ref))
	status, raw := send()
	if status != 201 {
		t.Fatalf("the second try: %d %s", status, raw)
	}
	p.wants("the key", 200, "", "GET", app, p.keyIn(raw), "")
}

// An installation without a sign of life for twelve months is forgotten, with its link. Each call
// with the key is such a sign.
func TestInstalls_AYearOfSilence(t *testing.T) {
	const day, rights = 24 * time.Hour, "/v1/installs/current/rights"
	p := newPhones(t, install.Limits{}, nil)
	ref, attempt := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0"))), install.NewSecret().Reveal()
	key := p.keyIn(p.wants("use the link", 201, "", "POST", use, "", tryBody(ref, attempt)))
	for range 3 {
		p.later(364 * day)
		p.sweep()
		p.wants("a day before the end", 200, "", "GET", rights, key, "")
	}
	p.later(366 * day)
	p.sweep()
	for _, path := range []string{app, rights} {
		p.wants("after a year", 401, "key_unknown", "GET", path, key, "")
	}
	p.later(2 * time.Minute)
	p.sweep()
	p.wants("its link", 404, "link_unknown", "POST", use, "", tryBody(ref, attempt))
}

// What the contract names and we do not have yet: no route takes it, so none does half of it.
func TestInstalls_NotThereYet(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	key := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")))).Key
	for _, c := range [][2]string{{"GET", "/v1/installs/current"}, {"DELETE", "/v1/installs/current"}, {"POST", "/v1/installs/events"}} {
		status, _, raw, h := p.ask(0, c[0], c[1], key, `{"event":"installed"}`)
		if status != 404 || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: %d %s", c[0], c[1], status, raw)
		}
	}
	p.wants("the key goes on", 200, "", "GET", app, key, "")
}

// inTwoParts sends a body with a pause in the middle, and says how long it is or not.
func (p *phones) inTwoParts(url, key, body string, pause time.Duration, chunked bool) (int, string, http.Header) {
	p.Helper()
	parts, in := io.Pipe()
	go func() {
		_, _ = io.WriteString(in, body[:len(body)/2])
		time.Sleep(pause)
		_, _ = io.WriteString(in, body[len(body)/2:])
		_ = in.Close()
	}()
	req, err := http.NewRequest("POST", url, parts)
	if err != nil {
		p.Fatal(err)
	}
	if !chunked {
		req.ContentLength = int64(len(body))
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		p.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b)), resp.Header
}

// A body that comes too late is no unknown link: the helper would give up a good one. And the
// limit is for the body, not for the time that the database takes afterwards.
func TestInstalls_TheBodyIsLate(t *testing.T) {
	const limit = 400 * time.Millisecond
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	ref, attempt := p.link("key-of-ada", build), install.NewSecret().Reveal()
	ts := httptest.NewServer(sharedserver.BodyWithin(limit)(p.pods[0].Config.Handler))
	defer ts.Close()

	const late = `{"error":"late_body","message":"the body of the request did not arrive in time"}`
	for _, c := range [][3]string{
		{look, "", refBody(ref)},
		{use, "", tryBody(ref, attempt)},
		{linksOf(build), "key-of-ada", `{"file":"Demo.xcarchive.zip"}`},
		{"/internal/v1/workspaces/ada/builds/" + build + "/install-links", serviceToken, `{"file":"Demo.xcarchive.zip"}`},
	} {
		for _, chunked := range []bool{false, true} {
			if status, raw, h := p.inTwoParts(ts.URL+c[0], c[1], c[2], 3*limit, chunked); status != 408 || raw != late || h.Get("Cache-Control") != "no-store" {
				t.Errorf("%s, chunked %v: %d %s %v", c[0], chunked, status, raw, h)
			}
		}
	}

	ctx := context.Background()
	first := ""
	for _, chunked := range []bool{false, true} {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `LOCK TABLE build_gateway_install_links IN ACCESS EXCLUSIVE MODE`); err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(3*limit, func() { _ = tx.Rollback(ctx) })
		began := time.Now()
		status, raw, _ := p.inTwoParts(ts.URL+use, "", tryBody(ref, attempt), 0, chunked)
		if took := time.Since(began); status != 201 || took < 2*limit || first != "" && raw != first {
			t.Errorf("in time, and a slow database, chunked %v: %d %s after %s", chunked, status, raw, took)
		}
		first = raw
	}
}

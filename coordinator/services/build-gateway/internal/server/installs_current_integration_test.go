//go:build integration

package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	sharedserver "github.com/iogrid/iogrid/coordinator/shared/server"
)

// The life of an installation after the first day: the helper asks before it renews the app,
// reports what it has done, and says when the app is not there any more.

const (
	current, events = "/v1/installs/current", "/v1/installs/events"
	aDay            = 24 * time.Hour
)

func eventBody(event, sum string) string { return `{"event":"` + event + `","sha256":"` + sum + `"}` }

// knownUntil reads the answer of current. It has whole seconds and the time of nowhere, as in the
// contract.
func (p *phones) knownUntil(raw []byte) time.Time {
	p.Helper()
	var got struct {
		KnownUntil string `json:"known_until"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		p.Fatal(err)
	}
	until, err := time.Parse("2006-01-02T15:04:05Z", got.KnownUntil)
	if err != nil {
		p.Fatal(err)
	}
	return until
}

// everyCall is what a helper can ask with a key. DELETE is the last one.
func everyCall(sum string) [][3]string {
	return [][3]string{{"GET", current, ""}, {"POST", events, eventBody("renewed", sum)}, {"GET", app, ""}, {"GET", "/v1/installs/current/rights", ""}, {"DELETE", current, ""}}
}

func TestInstalls_Current(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	first := p.wants("use the link", 201, "", "POST", use, "", refBody(p.link("key-of-ada", build)))
	key := p.keyIn(first)
	var in struct {
		Statement json.RawMessage
	}
	if err := json.Unmarshal(first, &in); err != nil {
		t.Fatal(err)
	}

	// Word for word what the contract promises, with the statement as the link gave it.
	same := func(when string) {
		t.Helper()
		for pod := range p.pods {
			status, _, raw, h := p.ask(pod, "GET", current, key, "")
			until := p.knownUntil(raw)
			want := `{"kind":"own","installed":{"name":"My Demo","minimum_ios":"17.0","statement":` + string(in.Statement) + `},"known_until":"` + until.Format(time.RFC3339) + `"}`
			if status != 200 || strings.TrimSpace(string(raw)) != want || h.Get("Content-Type") != "application/json" || h.Get("Cache-Control") != "no-store" {
				t.Errorf("%s: %d %v\n%s, want\n%s", when, status, h, raw, want)
			}
			if left := until.Sub(p.now()); left <= 364*aDay || left > 365*aDay {
				t.Errorf("%s: known for %s", when, left)
			}
		}
	}
	same("the first day")

	// The maker has a newer version, and a link to it. The app on the iPhone goes on as it is, and
	// nothing speaks of the newer one: the link does.
	p.later(8 * aDay)
	second := p.build("key-of-ada", demoApp("org.example.demo", "2.0"))
	next := p.link("key-of-ada", second)
	p.sweep()
	same("with a newer version")
	newer := p.redeem(next)
	for _, call := range everyCall(newer.Statement.SHA256)[:4] {
		p.wants("replaced: "+call[0]+" "+call[1], 410, "replaced", call[0], call[1], key, call[2])
	}

	// The maker takes the app back.
	if got := fmt.Sprint(p.states("key-of-ada", build)); got != "[replaced]" {
		t.Errorf("the first link: %s", got)
	}
	p.wants("take it back", 204, "", "DELETE", linksOf(second), "key-of-ada", "")
	for _, call := range everyCall(newer.Statement.SHA256)[:4] {
		p.wants("withdrawn: "+call[0]+" "+call[1], 410, "withdrawn", call[0], call[1], newer.Key, call[2])
	}

	for what, no := range map[string]string{"no key": "", "an unknown key": install.NewSecret().Reveal(), "half a key": key[:21], "an API key": "key-of-ada", "a longer one": key + "A"} {
		for _, call := range everyCall(newer.Statement.SHA256)[:4] {
			p.wants(what+": "+call[0]+" "+call[1], 401, "key_unknown", call[0], call[1], no, call[2])
		}
	}
}

// A free account of Apple has to sign an app anew every seven days. One key does for that for years,
// and what we keep does not grow by it.
func TestInstalls_RenewedForYears(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	ref, attempt := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0"))), install.NewSecret().Reveal()
	raw := p.wants("use the link", 201, "", "POST", use, "", tryBody(ref, attempt))
	key := p.keyIn(raw)
	var in installed
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	for week := range 3 * 52 {
		p.later(7 * aDay)
		p.sweep()
		pod := week % 2
		status, _, raw, _ := p.ask(pod, "GET", current, key, "")
		if status != 200 {
			t.Fatalf("week %d: %d %s", week, status, raw)
		}
		if left := p.knownUntil(raw).Sub(p.now()); left <= 364*aDay {
			t.Fatalf("week %d: known for %s", week, left)
		}
		if status, _, raw, _ := p.ask(pod, "GET", app, key, ""); status != 200 || sumOf(string(raw)) != in.Statement.SHA256 {
			t.Fatalf("week %d: the file: %d, %d bytes", week, status, len(raw))
		}
		if status, _, raw, _ := p.ask(1-pod, "POST", events, key, eventBody("renewed", in.Statement.SHA256)); status != 204 {
			t.Fatalf("week %d: the report: %d %s", week, status, raw)
		}
	}
	for _, table := range []string{"build_gateway_installations", "build_gateway_install_links", filesTable} {
		if n := p.count(table); n != 1 {
			t.Errorf("%d rows in %s", n, table)
		}
	}

	// The person removes the app after three years. Nothing of it is left.
	p.wants("remove", 204, "", "DELETE", current, key, "")
	p.sweep()
	for _, table := range []string{"build_gateway_installations", "build_gateway_install_links", filesTable} {
		if n := p.count(table); n != 0 {
			t.Errorf("%d rows are left in %s", n, table)
		}
	}
	if left := p.files.Keys("installs/"); len(left) != 0 {
		t.Errorf("files are left: %v", left)
	}
	p.wants("a link of three years ago", 404, "link_unknown", "POST", use, "", tryBody(ref, attempt))
}

// The date in the answer holds: until then the installation is there, and after it is not. A call
// moves it, but we write it down once a day only.
func TestInstalls_KnownUntil(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	for i, call := range everyCall("")[:4] {
		in := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0"))))
		secret, _ := install.ParseSecret(in.Key)
		hash := secret.Hash()
		// Asking for the date would move it, so the table says when it is.
		end := func() (seen time.Time) {
			t.Helper()
			if err := p.pool.QueryRow(context.Background(), `SELECT last_seen_at FROM build_gateway_installations WHERE key_hash = $1`, hash[:]).Scan(&seen); err != nil {
				t.Fatal(err)
			}
			return seen.Add(install.Keep)
		}
		if call[2] != "" {
			call[2] = eventBody("renewed", in.Statement.SHA256)
		}
		ask := func() {
			t.Helper()
			if status, _, raw, _ := p.ask(i%2, call[0], call[1], in.Key, call[2]); status != 200 && status != 204 {
				t.Errorf("%s %s: %d %s", call[0], call[1], status, raw)
			}
		}
		first := end()
		p.later(23 * time.Hour)
		if ask(); !end().Equal(first) {
			t.Errorf("%s %s has written something down on the same day", call[0], call[1])
		}
		p.later(200 * aDay)
		ask()
		moved := end()
		if left := moved.Sub(p.now()); left > 365*aDay || left < 365*aDay-time.Minute {
			t.Errorf("after %s %s it is known for %s", call[0], call[1], left)
		}
		if told := p.knownUntil(p.wants("the date", 200, "", "GET", current, in.Key, "")); moved.Sub(told) < 0 || moved.Sub(told) >= time.Second {
			t.Errorf("the answer says %s, and it is %s", told, moved)
		}

		for _, at := range []struct {
			when time.Duration
			want int
		}{{-5 * time.Second, 1}, {time.Second, 0}} {
			p.later(moved.Add(at.when).Sub(p.now()))
			if err := p.installs[0].Sweep(context.Background()); err != nil {
				t.Fatal(err)
			}
			if n := p.count("build_gateway_installations WHERE key_hash = $1", hash[:]); n != at.want {
				t.Errorf("%d installations %s from the end, want %d", n, at.when, at.want)
			}
		}
		p.wants("after the end", 401, "key_unknown", "GET", current, in.Key, "")
	}
}

func TestInstalls_Events(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	in := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0"))))
	other := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.other", "1.0"))))
	sum := in.Statement.SHA256
	record := func() (all string) {
		t.Helper()
		if err := p.pool.QueryRow(context.Background(), `SELECT jsonb_agg(to_jsonb(i) ORDER BY key_hash)::text FROM build_gateway_installations i`).Scan(&all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	before := record()

	// The helper does not know whether we have heard it, so it says it again, and out of order.
	var all sync.WaitGroup
	for i := range 20 {
		all.Go(func() {
			status, _, raw, h := p.ask(i%2, "POST", events, in.Key, eventBody([]string{"installed", "renewed", "installed"}[i%3], sum))
			if status != 204 || len(raw) != 0 || h.Get("Cache-Control") != "no-store" {
				t.Errorf("%d %q %v", status, raw, h)
			}
		})
	}
	all.Wait()
	for what, body := range map[string]string{
		"with the version":       `{"event":"installed","sha256":"` + sum + `","version":"1.0"}`,
		"with what is not known": `{"event":"renewed","sha256":"` + sum + `","version":{"a":[1]},"at":7,"what":null}`,
	} {
		p.wants(what, 204, "", "POST", events, in.Key, body)
	}
	for what, not := range map[string]string{"another file": sumOf("x"), "none": "", "that of the other app": other.Statement.SHA256, "in large letters": strings.ToUpper(sum), "a piece": sum[:63]} {
		p.wants(what, 404, "no_such_file", "POST", events, in.Key, eventBody("installed", not))
	}
	p.wants("without a file", 404, "no_such_file", "POST", events, in.Key, `{"event":"installed"}`)
	for _, event := range []string{"", "removed", "Installed", "installed ", "stopped"} {
		p.wants("the event "+event, 400, "invalid_event", "POST", events, in.Key, eventBody(event, sum))
	}
	p.wants("no event", 400, "invalid_event", "POST", events, in.Key, `{"sha256":"`+sum+`"}`)
	for what, body := range map[string]string{"nothing": "", "no JSON": "installed", "half of it": `{"event":"installed","sha256":"` + sum, "a list": `["installed"]`, "a text": `"installed"`,
		"a number as event": `{"event":1,"sha256":"` + sum + `"}`, "a list as file": `{"event":"installed","sha256":["` + sum + `"]}`} {
		raw := string(p.wants(what, 400, "invalid_body", "POST", events, in.Key, body))
		if strings.Contains(raw, sum) || strings.Contains(raw, "Go ") {
			t.Errorf("%s: the answer says %s", what, raw)
		}
	}
	p.wants("too large", 413, "too_large", "POST", events, in.Key, eventBody("installed", sum)+strings.Repeat(" ", 64<<10))
	if after := record(); after != before {
		t.Errorf("something was written down:\n%s\n%s", after, before)
	}
}

// A key that has ended says why for a year. Asking does not make that longer.
func TestInstalls_AnEndIsNotKeptAlive(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	in := p.redeem(p.link("key-of-ada", build))
	p.wants("take it back", 204, "", "DELETE", linksOf(build), "key-of-ada", "")
	for _, call := range everyCall(in.Statement.SHA256)[:4] {
		p.later(90 * aDay)
		p.sweep()
		p.wants("within the year", 410, "withdrawn", call[0], call[1], in.Key, call[2])
	}
	p.later(6 * aDay)
	p.sweep()
	p.wants("after it", 401, "key_unknown", "GET", current, in.Key, "")
}

// What the helper says when the person removes the app there. It repeats it until it has an answer.
func TestInstalls_Remove(t *testing.T) {
	p := newPhones(t, install.Limits{CustomerBytes: 7 << 19}, nil) // 3.5 MB
	build := p.build("key-of-ada", appWith("org.example.demo", "1.0", 2))
	mine := p.linkAnswer("key-of-ada", build, "")
	attempt := install.NewSecret().Reveal()
	raw := p.wants("use the link", 201, "", "POST", use, "", tryBody(mine.reference(t), attempt))
	key := p.keyIn(raw)
	small := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.small", "1.0"))))
	bobs := p.redeem(p.link("key-of-bob", p.build("key-of-bob", demoApp("org.example.demo", "1.0"))))
	large := linksOf(p.build("key-of-ada", appWith("org.example.large", "1.0", 3)))
	p.wants("no room beside it", 413, "too_much_stored", "POST", large, "key-of-ada", "")

	for what, no := range map[string]string{"no key": "", "half a key": key[:21], "an API key": "key-of-ada", "a longer one": key + "A"} {
		p.wants(what, 401, "key_unknown", "DELETE", current, no, "")
	}
	p.wants("a key that nobody had", 204, "", "DELETE", current, install.NewSecret().Reveal(), "")
	p.wants("the installation goes on", 200, "", "GET", current, key, "")

	for i := range 4 {
		status, _, raw, h := p.ask(i%2, "DELETE", current, key, "")
		if status != 204 || len(raw) != 0 || h.Get("Cache-Control") != "no-store" {
			t.Errorf("time %d: %d %q %v", i+1, status, raw, h)
		}
	}
	for _, call := range everyCall(mine.App["sha256"].(string))[:4] {
		p.wants("removed: "+call[0]+" "+call[1], 401, "key_unknown", call[0], call[1], key, call[2])
	}
	for what, call := range map[string][2]string{"a look": {look, refBody(mine.reference(t))}, "a use": {use, refBody(mine.reference(t))}, "the same attempt": {use, tryBody(mine.reference(t), attempt)}} {
		p.wants(what, 410, "link_used", "POST", call[0], "", call[1])
	}
	if got := p.states("key-of-ada", build); fmt.Sprint(got) != "[used]" {
		t.Errorf("its maker reads %v", got)
	}

	// The others go on, and the maker has the room again as soon as the file is an hour old.
	p.later(time.Hour + time.Minute)
	p.sweep()
	if n := len(p.files.Keys("installs/")); n != 2 {
		t.Errorf("%d files, want the two that are installed", n)
	}
	for _, in := range []installed{small, bobs} {
		p.wants("another app", 200, "", "GET", app, in.Key, "")
	}
	p.wants("room for the large one", 201, "", "POST", large, "key-of-ada", "")

	// A new link brings the app back, with a key of its own.
	p.wants("take the large one back", 204, "", "DELETE", large, "key-of-ada", "")
	next := p.redeem(p.link("key-of-ada", build))
	p.wants("the new key", 200, "", "GET", current, next.Key, "")
	p.wants("late once more", 204, "", "DELETE", current, key, "")
	p.wants("which does not touch the new one", 200, "", "GET", current, next.Key, "")
	p.link("key-of-ada", build)
	p.wants("remove that too", 204, "", "DELETE", current, next.Key, "")
	p.later(2 * time.Hour)
	p.sweep()
	if n := len(p.files.Keys("installs/")); n != 3 {
		t.Errorf("%d files: a link that nobody has used needs its own", n)
	}
}

// One that has ended can be removed as well. Then nothing says any more why it had ended.
func TestInstalls_RemoveWhatHasEnded(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	replaced, withdrawn := p.redeem(p.link("key-of-ada", build)), p.redeem(p.link("key-of-ada", build))
	p.wants("take it back", 204, "", "DELETE", linksOf(build), "key-of-ada", "")
	for why, in := range map[string]installed{"replaced": replaced, "withdrawn": withdrawn} {
		p.wants(why, 410, why, "GET", current, in.Key, "")
		p.wants("remove", 204, "", "DELETE", current, in.Key, "")
		p.wants(why+" and removed", 401, "key_unknown", "GET", current, in.Key, "")
	}
	if n := p.count("build_gateway_installations"); n != 0 {
		t.Errorf("%d installations", n)
	}
}

// Everything at the same moment: the helper removes the app from both replicas and asks for it, its
// maker takes the link back, somebody uses the next link for the same app, and the sweep runs.
func TestInstalls_RemoveInTheMiddleOfAll(t *testing.T) {
	p := newPhones(t, install.Limits{DailyLinks: 1 << 20}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	for round := range 200 {
		first := p.linkAnswer("key-of-ada", build, "")
		in := p.redeem(first.reference(t))
		p.later(25 * time.Hour) // so that a call has something to write down
		next := p.link("key-of-ada", build)
		start := make(chan struct{})
		var all sync.WaitGroup
		at := func(what string, pod int, method, path, key, body string, may ...string) {
			all.Go(func() {
				<-start
				status, why, raw, _ := p.ask(pod, method, path, key, body)
				got := strings.TrimSpace(fmt.Sprint(status, " ", why))
				for _, m := range may {
					if got == m {
						return
					}
				}
				t.Errorf("round %d, %s: %d %s", round, what, status, raw)
			})
		}
		for pod := range 2 {
			at("remove", pod, "DELETE", current, in.Key, "", "204")
			at("remove", pod, "DELETE", current, in.Key, "", "204")
			at("ask", pod, "GET", current, in.Key, "", "200", "401 key_unknown", "410 replaced", "410 withdrawn")
			at("report", pod, "POST", events, in.Key, eventBody("renewed", in.Statement.SHA256), "204", "401 key_unknown", "410 replaced", "410 withdrawn")
			at("fetch", pod, "GET", app, in.Key, "", "200", "401 key_unknown", "410 replaced", "410 withdrawn")
		}
		at("take back", 0, "DELETE", linksOf(build)+"/"+first.ID, "key-of-ada", "", "204")
		at("the next link", 1, "POST", use, "", refBody(next), "201")
		all.Go(func() {
			<-start
			if err := p.installs[round%2].Sweep(context.Background()); err != nil {
				t.Errorf("round %d: sweep: %v", round, err)
			}
		})
		close(start)
		all.Wait()
		p.wants("removed", 401, "key_unknown", "GET", current, in.Key, "")
		if n := p.count(activeOwn); n != 1 || t.Failed() {
			t.Fatalf("round %d: %d installations go on, want the new one", round, n)
		}
	}
}

// The helper asks at the moment in which the installation goes. It does not hear of a year that
// nobody will keep.
func TestInstalls_RemovedWhileItIsSeen(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	in := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0"))))
	p.later(25 * time.Hour) // as above
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM build_gateway_installations`); err != nil {
		t.Fatal(err)
	}
	heard := make(chan string, 1)
	go func() {
		status, why, _, _ := p.ask(0, "GET", current, in.Key, "")
		heard <- fmt.Sprint(status, " ", why)
	}()
	p.soon("the call waits", func() bool {
		return p.count("pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()") > 0
	})
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-heard; got != "401 key_unknown" {
		t.Error(got)
	}
}

// Nobody has to send a body with these calls. If one begins and does not end, nothing is done, and the
// answer says so: 200 would tell the helper that the app is removed.
func TestInstalls_ABodyThatDoesNotEnd(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	in := p.redeem(p.link("key-of-ada", build))
	ts := p.pods[0]
	ts.Config.Handler = sharedserver.BodyWithin(300 * time.Millisecond)(ts.Config.Handler)
	for _, call := range [][3]string{{"DELETE", current, in.Key}, {"GET", current, in.Key}, {"DELETE", linksOf(build), "key-of-ada"}} {
		body, end := io.Pipe()
		req, err := http.NewRequest(call[0], ts.URL+call[1], body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+call[2])
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_, _ = resp.Body.Close(), end.Close()
		if resp.StatusCode != http.StatusRequestTimeout || !strings.Contains(string(raw), `"error":"late_body"`) {
			t.Errorf("%s %s: %d %q", call[0], call[1], resp.StatusCode, raw)
		}
	}
	p.wants("the installation goes on", 200, "", "GET", current, in.Key, "")
}

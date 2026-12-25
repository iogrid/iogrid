//go:build integration

package server_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
)

// What one maker, or a stranger, does very often must not be felt by the others.

const filesTable = "build_gateway_install_files"

func (p *phones) exec(sql string, args ...any) {
	p.Helper()
	if _, err := p.pool.Exec(context.Background(), sql, args...); err != nil {
		p.Fatal(err)
	}
}

// soon waits until something holds.
func (p *phones) soon(what string, holds func() bool) {
	p.Helper()
	for deadline := time.Now().Add(10 * time.Second); !holds(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			p.Fatalf("not after 10 seconds: %s", what)
		}
	}
}

// ada asks for a link, hangs up and takes it back, as fast as she can, on both replicas.
func TestInstalls_BegunAndTakenBack(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", appWith("org.example.demo", "1.0", 1))
	begun := 0
	for i := 0; begun < 200; i++ {
		if i == 2000 {
			t.Fatalf("only %d were still being made", begun)
		}
		ctx, hangUp := context.WithCancel(context.Background())
		req, err := http.NewRequestWithContext(ctx, "POST", p.pods[i%2].URL+linksOf(build), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer key-of-ada")
		answered := make(chan struct{})
		go func() {
			defer close(answered)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}()
		for waiting := true; waiting; {
			select {
			case <-answered:
				waiting = false
			default:
				if p.count(filesTable+" WHERE state = 'making'") > 0 {
					begun++
					waiting = false
				}
			}
		}
		hangUp()
		<-answered
		if status, _, raw, _ := p.ask(i%2, "DELETE", linksOf(build), "key-of-ada", ""); status != 204 {
			t.Fatalf("take back: %d %s", status, raw)
		}
		if n := p.count(filesTable + " WHERE state IN ('making', 'stopping')"); n > 1 {
			t.Fatalf("%d files of one maker are being made", n)
		}
	}
	p.soon("nothing of it takes any room", func() bool {
		return p.count(filesTable+" WHERE bytes <> 0 OR state <> 'gone'") == 0 && len(p.files.Keys("installs/")) == 0
	})
	p.later(2 * time.Minute)
	if err := p.installs[0].Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := p.count(filesTable); n != 0 {
		t.Errorf("one sweep has left %d rows", n)
	}
	p.link("key-of-ada", build)
}

// ada leaves thousands of files behind each minute. bob needs the room of his app that has
// expired for the next one, and one sweep is enough for that every time.
func TestInstalls_TheSweepTakesTurns(t *testing.T) {
	p := newPhones(t, install.Limits{CustomerBytes: 3 << 19}, nil) // 1.5 MB
	for i := range 60 {
		if status, why, raw, _ := p.ask(i%2, "POST", linksOf(p.build("key-of-bob", appWith(fmt.Sprintf("org.example.b%d", i), "1.0", 1))), "key-of-bob", ""); status != 201 {
			t.Fatalf("bob, after %d sweeps: %d %s: %s", i, status, why, raw)
		}
		// Of ada's, some are still in the store, more than one sweep deletes.
		p.exec(`
INSERT INTO `+filesTable+` (id, build_id, result, result_sha256, workspace_id, provider_id, attempt_id, state, bytes, facts, refusal_code, made_at, touched_at)
SELECT 'ada-' || $1::text || '-' || n, 'x', 'x', '', 'ada', '', '', 'gone', CASE WHEN n % 13 = 0 THEN 1 ELSE 0 END, '{}', 'withdrawn', $2, $2 FROM generate_series(1, 3900) n`, fmt.Sprint(i), p.now())
		p.later(25 * time.Hour)
		if err := p.installs[i%2].Sweep(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := p.count(filesTable + " WHERE workspace_id = 'ada' AND bytes = 0 AND touched_at < now()"); n != 0 {
		t.Errorf("%d rows are left that nobody needs", n)
	}
	if n := p.count(filesTable + " WHERE workspace_id = 'ada'"); n < 60*200 {
		t.Errorf("only %d of ada's were in the way", n)
	}
}

// Two calls take back the same build at the same moment, while somebody uses one of its links and
// the sweep forgets those before it.
func TestInstalls_TakenBackTwiceAtOnce(t *testing.T) {
	p := newPhones(t, install.Limits{DailyLinks: 1 << 20}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	// Lost locks are found after a second. That is too rare to wait for with every round.
	for i := range 300 {
		ref := p.link("key-of-ada", build)
		p.exec(`
INSERT INTO build_gateway_install_links (reference_hash, id, kind, maker_id, build_id, file_id, created_at, expires_at)
SELECT sha256(convert_to($1 || n, 'UTF8')), $1 || n, kind, maker_id, build_id, file_id, created_at, expires_at
  FROM build_gateway_install_links, generate_series(1, 30) n WHERE file_id IS NOT NULL AND ended_at IS NULL AND redeemed_at IS NULL`, fmt.Sprintf("%d-", i))
		p.later(61 * time.Second)
		start := make(chan struct{})
		var all sync.WaitGroup
		for pod := range 2 {
			all.Go(func() {
				<-start
				if status, _, raw, _ := p.ask(pod, "DELETE", linksOf(build), "key-of-ada", ""); status != 204 {
					t.Errorf("round %d: take back: %d %s", i, status, raw)
				}
			})
		}
		all.Go(func() {
			<-start
			if status, _, raw, _ := p.ask(0, "POST", use, "", refBody(ref)); status != 201 && status != 410 {
				t.Errorf("round %d: use: %d %s", i, status, raw)
			}
		})
		all.Go(func() {
			<-start
			if err := p.installs[1].Sweep(context.Background()); err != nil {
				t.Errorf("round %d: sweep: %v", i, err)
			}
		})
		close(start)
		all.Wait()
		if n := p.count("build_gateway_install_links WHERE redeemed_at IS NULL AND ended_at IS NULL"); n != 0 || t.Failed() {
			t.Fatalf("round %d: %d links can still be used", i, n)
		}
	}
}

// Links first, then files, for everybody. Who forgets a file waits for its links and does not
// hold the file meanwhile: whoever has the links wants the file next.
func TestInstalls_ForgettingWaitsForTheLinks(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	p.link("key-of-ada", build)
	p.wants("take it back", 204, "", "DELETE", linksOf(build), "key-of-ada", "")
	p.later(2 * time.Minute)
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM build_gateway_install_links FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	swept := make(chan error, 1)
	go func() { swept <- p.installs[0].Sweep(ctx) }()
	p.soon("the sweep waits", func() bool {
		return p.count("pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()") > 0
	})
	if _, err := tx.Exec(ctx, `SELECT 1 FROM `+filesTable+` FOR UPDATE NOWAIT`); err != nil {
		t.Errorf("the sweep has the file already: %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-swept; err != nil {
		t.Error(err)
	}
	if n := p.count(filesTable); n != 0 {
		t.Errorf("%d files are left", n)
	}
}

// Many calls without an account at the same moment, while each of them takes long. They get four
// connections to the database together. The others are for those who have an account, and in the
// end everybody has an answer.
func TestInstalls_StrangersStandInLine(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	good, spent := p.link("key-of-ada", build), p.link("key-of-ada", build)
	key := p.redeem(spent).Key
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE build_gateway_install_links, build_gateway_installations IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	var strangers sync.WaitGroup
	var answers atomic.Int64
	ask := func(what string, want int, method, path, key, body string) {
		strangers.Go(func() {
			if status, _, raw, _ := p.ask(0, method, path, key, body); status != want {
				t.Errorf("%s: %d %s", what, status, raw)
			}
			answers.Add(1)
		})
	}
	for range 15 {
		ask("an unknown link", 404, "POST", look, "", refBody(install.NewSecret().Reveal()))
		ask("an unknown link", 404, "POST", use, "", refBody(install.NewSecret().Reveal()))
		ask("an unknown key", 401, "GET", app, install.NewSecret().Reveal(), "")
		ask("an unknown key", 401, "GET", current, install.NewSecret().Reveal(), "")
		ask("a report with an unknown key", 401, "POST", events, install.NewSecret().Reveal(), eventBody("renewed", ""))
		ask("a key that nobody had", 204, "DELETE", current, install.NewSecret().Reveal(), "")
	}
	ask("a real link", 200, "POST", look, "", refBody(good))
	ask("a real key", 200, "GET", app, key, "")
	time.Sleep(500 * time.Millisecond) // they are all there
	if n := p.pool.Stat().AcquiredConns(); n > 5 {
		t.Errorf("%d connections are taken, want 4 and that of this test", n)
	}
	// Longer than any answer takes, or it would wait for the end of the test.
	client := http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequest("GET", p.pods[0].URL+"/v1/builds", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer key-of-ada")
	resp, err := client.Do(req)
	if err != nil {
		t.Errorf("a customer: %v", err)
	} else if _ = resp.Body.Close(); resp.StatusCode != 200 {
		t.Errorf("a customer: %d", resp.StatusCode)
	}
	if n := answers.Load(); n != 0 {
		t.Errorf("%d have an answer already", n)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	strangers.Wait()
	p.redeem(good)
}

// Whoever stands in the line for too long is told to come back, and that is no error of ours.
func TestInstalls_TheLineIsTooLong(t *testing.T) {
	var log syncBuffer
	p := newPhones(t, install.Limits{Patience: 200 * time.Millisecond}, slog.New(slog.NewJSONHandler(&log, nil)))
	ref := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")))
	key := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.other", "1.0")))).Key
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE build_gateway_install_links IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	var first sync.WaitGroup
	for range 4 {
		first.Go(func() {
			if status, _, raw, _ := p.ask(0, "POST", look, "", refBody(ref)); status != 200 {
				t.Errorf("one of the first: %d %s", status, raw)
			}
		})
	}
	p.soon("four are at the database", func() bool { return p.pool.Stat().AcquiredConns() >= 5 })
	for _, c := range [][4]string{{"POST", look, "", refBody(ref)}, {"POST", use, "", refBody(ref)}, {"GET", app, key, ""}, {"GET", "/v1/installs/current/rights", key, ""},
		{"GET", current, key, ""}, {"POST", events, key, eventBody("renewed", "")}, {"DELETE", current, key, ""}} {
		status, why, raw, h := p.ask(0, c[0], c[1], c[2], c[3])
		if status != 503 || why != "busy" || h.Get("Retry-After") != "5" {
			t.Errorf("%s: %d %s, again after %q", c[1], status, raw, h.Get("Retry-After"))
		}
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	first.Wait()
	p.redeem(ref)
	if s := log.String(); strings.Contains(s, `"level":"ERROR"`) {
		t.Errorf("the log: %s", s)
	}
}

// The database stands, for five seconds and longer. Then the helper on the iPhone is told to come
// back, no link is used up, and it is no error of ours.
func TestInstalls_TheDatabaseStands(t *testing.T) {
	var log syncBuffer
	p := newPhones(t, install.Limits{}, slog.New(slog.NewJSONHandler(&log, nil)))
	ref := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")))
	key := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.other", "1.0")))).Key
	ctx := context.Background()
	calls := map[string][4]string{"look": {"POST", look, "", refBody(ref)}, "use": {"POST", use, "", refBody(ref)}, "file": {"GET", app, key, ""}, "rights": {"GET", "/v1/installs/current/rights", key, ""},
		"current": {"GET", current, key, ""}, "report": {"POST", events, key, eventBody("renewed", "")}, "remove": {"DELETE", current, key, ""}}
	for held, asks := range map[string][]string{
		`LOCK TABLE build_gateway_install_links, build_gateway_installations IN ACCESS EXCLUSIVE MODE`: {"look", "use", "file", "rights"},
		`LOCK TABLE build_gateway_installations IN ACCESS EXCLUSIVE MODE`:                              {"current", "report", "remove"},
		`SELECT 1 FROM build_gateway_makers FOR UPDATE`:                                                {"use"}, // which has marked the link as used by then
	} {
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, held); err != nil {
			t.Fatal(err)
		}
		var all sync.WaitGroup
		began := time.Now()
		for _, what := range asks {
			all.Go(func() {
				c := calls[what]
				status, why, raw, h := p.ask(0, c[0], c[1], c[2], c[3])
				if status != 503 || why != "busy" || h.Get("Retry-After") != "5" {
					t.Errorf("%s: %d %s, again after %q", what, status, raw, h.Get("Retry-After"))
				}
			})
		}
		all.Wait()
		if took := time.Since(began); took < 4*time.Second || took > 10*time.Second {
			t.Errorf("they have waited %s", took)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	p.redeem(ref)
	if s := log.String(); strings.Contains(s, `"level":"ERROR"`) || strings.Count(s, `"level":"WARN","msg":"the database does not answer in time`) != 1 {
		t.Errorf("the log: %s", s)
	}
}

// Strangers who hang up while the database works do not cost us its connections: the customers
// would wait for new ones.
func TestInstalls_StrangersHangUp(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	key := p.redeem(p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")))).Key
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE build_gateway_install_links, build_gateway_installations IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	hangUp, cancel := context.WithCancel(ctx)
	defer cancel()
	var strangers sync.WaitGroup
	for _, c := range [][4]string{{"POST", look, "", refBody(install.NewSecret().Reveal())}, {"POST", use, "", refBody(install.NewSecret().Reveal())},
		{"GET", app, key, ""}, {"GET", "/v1/installs/current/rights", key, ""}} {
		strangers.Go(func() {
			req, err := http.NewRequestWithContext(hangUp, c[0], p.pods[0].URL+c[1], strings.NewReader(c[3]))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Authorization", "Bearer "+c[2])
			if resp, err := http.DefaultClient.Do(req); err == nil {
				_ = resp.Body.Close()
				t.Errorf("%s: %d", c[1], resp.StatusCode)
			}
		})
	}
	p.soon("four are at the database", func() bool {
		return p.count("pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()") >= 4
	})
	before := p.pool.Stat().TotalConns()
	cancel()
	strangers.Wait()
	time.Sleep(300 * time.Millisecond) // the service knows about it
	if n := p.count("pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()"); n < 4 {
		t.Errorf("%d of 4 questions go on", n)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	p.soon("they have ended", func() bool { return p.pool.Stat().AcquiredConns() == 0 })
	if after := p.pool.Stat().TotalConns(); after != before {
		t.Errorf("%d connections to the database, and %d before", after, before)
	}
}

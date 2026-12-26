package builds_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// The Idempotency-Key of an order (order.go). With the integration tag these run on
// PostgreSQL too.

// A key holds for a day (ADR 0003). Not builds.KeyLife: a test with it holds for any time.
const day = 24 * time.Hour

func keyed(key string) builds.SubmitRequest {
	req := validSubmit()
	req.Key = key
	return req
}

// The answer was lost, on the way or because the customer hung up: the same order gives the
// same build, on every pod, whatever happened to it since.
func TestOrder_SentAgain(t *testing.T) {
	e := newRestartEnv(t)
	e.limits.OpenBuilds = 1
	first := e.submitted(t, keyed("k-1"))
	same := func(when string) {
		t.Helper()
		// Also when a new order would be refused, for too many builds are open.
		got, err := e.gateway().Submit(bg, "ws-1", "u-1", "free", keyed("k-1"))
		if err != nil || got.ID != first.ID || len(e.disp.Submissions()) != 1 {
			t.Fatalf("%s: %+v, %v, %d submissions", when, got, err, len(e.disp.Submissions()))
		}
	}
	same("at once")
	room := e.limits.StoredBytes
	e.limits.StoredBytes = 1
	same("without room for another build")
	e.limits.StoredBytes = room
	e.report(t, first.ID, builds.StatusRunning, 0)
	same("while it runs")
	e.report(t, first.ID, builds.StatusFailed, 65)
	same("after its end")
	if b, err := e.submit2("ws-1", keyed("k-2")); err != nil || b.ID == first.ID {
		t.Fatalf("a new key: %v", err)
	}
	if b, err := e.submit2("ws-2", keyed("k-1")); err != nil || b.ID == first.ID {
		t.Fatalf("the key of another customer: %v", err)
	}
	e.clock.Advance(day - time.Minute)
	if err := e.gateway().Purge(bg); err != nil {
		t.Fatal(err)
	}
	if b, err := e.submit2("ws-1", keyed("k-1")); err != nil || b.ID != first.ID {
		t.Fatalf("within the day: %v", err)
	}
	e.limits.OpenBuilds = 5
	e.clock.Advance(2 * time.Minute)
	second, err := e.submit2("ws-1", keyed("k-1"))
	if err != nil || second.ID == first.ID {
		t.Fatalf("after a day: %v", err)
	}
	if b, err := e.submit2("ws-1", keyed("k-1")); err != nil || b.ID != second.ID {
		t.Fatalf("and then again: %v", err)
	}
	e.clock.Advance(day)
	if err := e.gateway().Purge(bg); err != nil {
		t.Fatal(err)
	}
	if before, err := e.store.Ordered(bg, "ws-1", "k-1"); err != nil || before != nil {
		t.Fatalf("a key is kept for ever: %+v, %v", before, err)
	}
}

// bothLooked is a store that says whether there was such an order before only when all have
// asked, so that nobody finds the build of another one there.
type bothLooked struct {
	builds.Store
	all *sync.WaitGroup
}

func (s bothLooked) Ordered(ctx context.Context, workspaceID, key string) (*builds.OrderedBefore, error) {
	before, err := s.Store.Ordered(ctx, workspaceID, key)
	s.all.Done()
	s.all.Wait()
	return before, err
}

func TestOrder_AtTheSameTime(t *testing.T) {
	e := newRestartEnv(t)
	var wg, looked sync.WaitGroup
	ids := make([]string, 8)
	looked.Add(len(ids))
	e.store = bothLooked{e.store, &looked}
	for i := range ids {
		pod := e.gateway()
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := pod.Submit(bg, "ws-1", "u-1", "free", keyed("k-1"))
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = b.ID
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("several builds: %v", ids)
		}
	}
	if n := len(e.disp.Submissions()); n != 1 {
		t.Fatalf("submitted %d times", n)
	}
}

// Another order under the same key is a mistake, and nobody knows which one is meant.
func TestOrder_AnotherOneWithTheSameKey(t *testing.T) {
	order := func(change func(*builds.SubmitRequest)) builds.SubmitRequest {
		req := keyed("k-1")
		req.EnvVars = map[string]string{"A": "1", "B": "2", "C": "3"}
		req.Secrets = map[string]string{"TOKEN": "t0ps3cret"}
		change(&req)
		return req
	}
	e := newRestartEnv(t)
	first := e.submitted(t, order(func(*builds.SubmitRequest) {}))
	for name, change := range map[string]func(*builds.SubmitRequest){
		"command":  func(r *builds.SubmitRequest) { r.BuildCommand = "make other" },
		"variable": func(r *builds.SubmitRequest) { r.EnvVars["A"] = "2" },
		"secret":   func(r *builds.SubmitRequest) { r.Secrets["TOKEN"] = "another" },
		"results":  func(r *builds.SubmitRequest) { r.ArtifactPaths = []string{} },
		"logs":     func(r *builds.SubmitRequest) { r.ArtifactPathsOnFailure = []string{"logs/**"} },
		"time":     func(r *builds.SubmitRequest) { r.TimeoutSecs = 600 },
	} {
		if _, err := e.submit2("ws-1", order(change)); !errors.Is(err, builds.ErrKeyReused) {
			t.Errorf("another %s: %v", name, err)
		}
	}
	if b, err := e.submit2("ws-1", order(func(*builds.SubmitRequest) {})); err != nil || b.ID != first.ID || len(e.disp.Submissions()) != 1 {
		t.Errorf("the same order: %v", err)
	}
	var ve *builds.ErrValidation
	for _, key := range []string{"with a space", "with\ttab", "ü", strings.Repeat("k", 256)} {
		if _, err := e.submit2("ws-1", keyed(key)); !errors.As(err, &ve) || ve.Field != "Idempotency-Key" {
			t.Errorf("the key %q: %v", key, err)
		}
	}
	if _, err := e.submit2("ws-1", keyed(strings.Repeat("k", 255))); err != nil {
		t.Error(err)
	}
}

// Whoever reads the database must not be able to try out which secret an order had: what is
// kept about one with secrets needs our key. Without secrets it is the same with every key.
func TestOrder_NothingAboutTheSecretsIsKept(t *testing.T) {
	kept := func(sealer *builds.Sealer, secrets map[string]string) string {
		e := newRestartEnv(t)
		pod := builds.NewService(builds.Options{
			Store: e.store, Dispatcher: restartDispatcher{e.disp, e}, Storage: e.files, Now: e.clock.Now, Sealer: sealer, Limits: e.limits, Credit: e.credit,
		})
		req := keyed("k-1")
		req.Secrets = secrets
		if _, err := pod.Submit(bg, "ws-1", "u-1", "free", req); err != nil {
			t.Fatal(err)
		}
		o, err := e.store.Ordered(bg, "ws-1", "k-1")
		if err != nil || o == nil {
			t.Fatalf("%+v, %v", o, err)
		}
		return string(o.Fingerprint)
	}
	other, token := mustSealer(strings.Repeat("another", 6)), map[string]string{"TOKEN": "t0ps3cret"}
	if kept(testSealer, token) == kept(other, token) {
		t.Error("the fingerprint of an order with secrets does not need our key")
	}
	if kept(testSealer, nil) != kept(other, nil) {
		t.Error("an order without secrets is another one with another key")
	}
}

// Without a key a build ends when its customer has hung up, for they do not know its number.
// With one they ask again and get it.
func TestOrder_ClientGone(t *testing.T) {
	for _, arrived := range []bool{false, true} {
		e := newRestartEnv(t)
		ctx, hangUp := context.WithCancel(bg)
		if arrived {
			e.afterSubmit = hangUp
		} else {
			e.beforeSubmit = hangUp
		}
		first, err := e.gateway().Submit(ctx, "ws-1", "u-1", "free", keyed("k-1"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.submit2("ws-1", keyed("k-1"))
		if err != nil || got.ID != first.ID || got.Status.Terminal() || len(e.disp.Submissions()) != 1 || len(e.disp.Cancels()) != 0 {
			t.Errorf("arrived=%v: %+v, %v", arrived, got, err)
		}
	}
}

// The next release has a field more. An order that does not use it has to stay the same one
// for a customer who sends it again while the pods are being replaced.
func TestOrder_WhatIsNotSetIsNotInTheFingerprint(t *testing.T) {
	raw, err := json.Marshal(builds.SubmitRequest{Key: "k"})
	if err != nil || string(raw) != "{}" {
		t.Fatalf("give the new field the tag json:\",omitzero\": %s, %v", raw, err)
	}
}

// The order tool names the reports of an Android build itself. For the service they are the
// customer's own words: the same tool sends the same order again, and an older one another.
func TestOrder_TheReportsBelongToIt(t *testing.T) {
	order := func(onFailure ...string) builds.SubmitRequest {
		req := androidRequest()
		req.Key, req.ArtifactPathsOnFailure = "k-1", onFailure
		return req
	}
	reports := []string{"**/build/reports/**", "**/build/test-results/**/*.xml"}
	for name, c := range map[string]struct {
		first, again []string
		want         error
	}{
		"the same tool":              {reports, reports, nil},
		"the tool from before":       {nil, nil, nil},
		"one tool, then the other":   {nil, reports, builds.ErrKeyReused},
		"the reports, then none":     {reports, nil, builds.ErrKeyReused},
		"the reports, then only one": {reports, reports[:1], builds.ErrKeyReused},
	} {
		e := newRestartEnv(t)
		e.android = true
		first := e.submitted(t, order(c.first...))
		got, err := e.submit2("ws-1", order(c.again...))
		if !errors.Is(err, c.want) || err == nil && got.ID != first.ID || len(e.disp.Submissions()) != 1 {
			t.Errorf("%s: %+v, %v, submitted %d times", name, got, err, len(e.disp.Submissions()))
		}
	}
}

// An order that names no platform is one for iOS, also for its key.
func TestOrder_TheSameForItsPlatform(t *testing.T) {
	e := newRestartEnv(t)
	e.android = true
	order := func(key, platform string) builds.SubmitRequest {
		req := builds.SubmitRequest{Key: key, Platform: platform, GitURL: "https://example.com/shop.git", GitRef: "main", BuildCommand: "make"}
		return req
	}
	for key, c := range map[string]struct {
		first, again string
		want         error
	}{
		"k-1": {"", builds.PlatformIOS, nil},
		"k-2": {builds.PlatformIOS, "", nil},
		"k-3": {builds.PlatformAndroid, builds.PlatformAndroid, nil},
		"k-4": {"", builds.PlatformAndroid, builds.ErrKeyReused},
		"k-5": {builds.PlatformAndroid, "", builds.ErrKeyReused},
	} {
		first := e.submitted(t, order(key, c.first))
		got, err := e.submit2("ws-1", order(key, c.again))
		if !errors.Is(err, c.want) || err == nil && got.ID != first.ID {
			t.Errorf("%q, then %q: %+v, %v", c.first, c.again, got, err)
		}
	}
	// It is there already: whether new ones are taken does not matter.
	e.android = false
	if _, err := e.submit2("ws-1", order("k-3", builds.PlatformAndroid)); err != nil {
		t.Errorf("sent again after Android was switched off: %v", err)
	}
	if _, err := e.submit2("ws-1", order("k-6", builds.PlatformAndroid)); !errors.Is(err, builds.ErrPlatformOff) {
		t.Errorf("a new one: %v", err)
	}
}

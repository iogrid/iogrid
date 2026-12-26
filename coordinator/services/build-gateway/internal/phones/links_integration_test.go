//go:build integration

package phones

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

func (e *env) links(workspace string) []Link {
	e.t.Helper()
	all, err := e.pod().Links(bg, workspace)
	if err != nil {
		e.t.Fatal(err)
	}
	return all
}

// show makes a link of our workspace, with its limits. It returns what a visitor has of it.
func (e *env) show(build string, o demos.OwnLimits) (*demos.Link, string) {
	e.t.Helper()
	l, err := e.pod().MakeLink(bg, ours, NewLink{BuildID: build, User: "somebody", OwnLimits: o})
	if err != nil {
		e.t.Fatal(err)
	}
	_, reference, _ := strings.Cut(l.URL, "#")
	return l, reference
}

func (e *env) visit(reference string) *demos.Started {
	e.t.Helper()
	d, err := e.demos().Start(bg, reference)
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

// ran: the phone with this order has shown its app for so long.
func (e *env) ran(order string, d time.Duration) {
	e.t.Helper()
	e.sql(`UPDATE build_gateway_demos SET picture_at = now() - $2::interval WHERE order_id = $1`, order, d)
	e.sql(`UPDATE build_gateway_builds SET record = jsonb_set(record, '{started_at}', to_jsonb(now() - $2::interval)) WHERE id = $1`, order, d+time.Minute)
}

// stops: its machine has stopped, and billing-svc has booked it.
func (e *env) stops(order string) {
	e.t.Helper()
	if err := e.demos().Round(bg); err != nil {
		e.t.Fatal(err)
	}
	e.mac(order, builds.StatusCancelled)
	if _, err := e.builds.ReapStale(bg, 0); err != nil {
		e.t.Fatal(err)
	}
	if h := e.credit.Hold(order); h == nil || h.Open {
		e.t.Fatalf("the hold is still open: %+v", h)
	}
}

// What the maker of a link sees of it: who has it open, how often it was, and what that costs him, as it is charged.
func TestLinks_WhatTheyCost(t *testing.T) {
	e := newEnv(t)
	e.builds.AskAboutPhones(e.demos())
	app := e.built(builds.PlatformAndroid, ours)
	l, reference := e.show(app, demos.OwnLimits{Starts: 5, MaxMinutes: 30})
	if l.App != "Shop" || !strings.HasPrefix(l.URL, "https://site.example/demo#") || *l.StartsLeft != 5 || *l.MaxMinutes != 30 {
		t.Fatalf("%+v", l)
	}
	the := func() Link {
		t.Helper()
		all := e.links(ours)
		if len(all) != 1 || all[0].ID != l.ID || all[0].BuildID != app || all[0].Artifact != "app-release-unsigned.apk" || all[0].URL != "" {
			t.Fatalf("%+v", all)
		}
		return all[0]
	}
	if now := the(); now.Visits != 0 || now.Amount != 0 || now.Open != nil || now.Over != "" {
		t.Errorf("before anybody came: %+v", now)
	}

	d := e.visit(reference)
	if now := the(); now.Visits != 0 || now.Open == nil || now.Open.ID != d.ID || now.Open.Since != nil || *now.StartsLeft != 4 {
		t.Errorf("while it starts: %+v", now)
	}
	order, _ := e.picture(d)
	e.ran(order, 3*time.Minute+10*time.Second)
	if now := the(); now.Visits != 1 || now.Open == nil || now.Open.Since == nil || now.Minutes != 4 || now.Amount != 4*credittest.Price {
		t.Errorf("open in its fourth minute: %+v", now)
	}
	if h := e.credit.Hold(order); h.WorkspaceID != ours || h.APIKey != "demo-links:"+ours {
		t.Errorf("who pays: %+v", h)
	}

	// Only this phone ends, and the link goes on.
	if err := e.demos().EndVisit(bg, ours, l.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	e.stops(order)
	if now := the(); now.Visits != 1 || now.Open != nil || now.Minutes != 4 || now.Amount != 4*credittest.Price || now.Over != "" {
		t.Errorf("after its end: %+v", now)
	}
	again := e.visit(reference)
	second, _ := e.picture(again)
	e.ran(second, 90*time.Second)
	if now := the(); now.Visits != 2 || now.Minutes != 6 || now.Amount != 6*credittest.Price {
		t.Errorf("a second visit: %+v", now)
	}

	// The end of the link is the end of the phone, too, and it is not on the list any more.
	if err := e.demos().EndShown(bg, ours, l.ID); err != nil {
		t.Fatal(err)
	}
	if st := one[string](e, `SELECT reason FROM build_gateway_demos WHERE id = $1`, again.ID); st != string(demos.LinkEnded) {
		t.Errorf("its phone: %q", st)
	}
	if all := e.links(ours); len(all) != 0 {
		t.Errorf("after its end: %+v", all)
	}
	_, err := e.demos().Start(bg, reference)
	refused(t, "a visitor who comes later", err, demos.ErrLinkExpired)
}

// A link that has ended by itself says why, and goes from the list a week later. One with a phone that still costs something stays.
func TestLinks_ThatAreOver(t *testing.T) {
	e := newEnv(t)
	app := e.built(builds.PlatformAndroid, ours)
	tomorrow := time.Now().Add(24 * time.Hour)
	last, lastRef := e.show(app, demos.OwnLimits{ExpiresAt: &tomorrow})
	used, usedRef := e.show(app, demos.OwnLimits{Starts: 1})
	broken, _ := e.show(app, demos.OwnLimits{})
	good, _ := e.show(app, demos.OwnLimits{})
	e.sql(`UPDATE build_gateway_demo_links SET ended_at = now(), ended_why = $2 WHERE id = $1`, broken.ID, demos.ErrNoStart.Code)
	open := e.visit(lastRef)
	e.visit(usedRef)
	e.sql(`UPDATE build_gateway_demo_links SET expires_at = now() - interval '1 second' WHERE id = $1`, last.ID)

	all := e.links(ours)
	over := map[string]string{}
	for _, l := range all {
		over[l.ID] = l.Over
	}
	if len(all) != 4 || all[0].ID != good.ID || over[good.ID] != "" || over[last.ID] != demos.ErrLinkExpired.Code ||
		over[used.ID] != demos.ErrLinkUsedUp.Code || over[broken.ID] != demos.ErrNoStart.Code {
		t.Fatalf("%v first %s, good %s", over, all[0].ID, good.ID)
	}
	e.sql(`UPDATE build_gateway_demo_links SET expires_at = now() - interval '8 days' WHERE id = $1`, last.ID)
	e.sql(`UPDATE build_gateway_demo_links SET ended_at = now() - interval '8 days' WHERE id = $1`, broken.ID)
	if all = e.links(ours); len(all) != 3 {
		t.Errorf("a week later, one has a phone: %+v", all)
	}
	if err := e.demos().EndVisit(bg, ours, last.ID, open.ID); err != nil {
		t.Fatal(err)
	}
	if all = e.links(ours); len(all) != 2 {
		t.Errorf("and without its phone: %+v", all)
	}
}

// A link that was opened as often as it may be makes room for another one at once. It is on the list for its maker to see, and
// ends by itself: neither the list nor the app is kept for good.
func TestLinks_ThatAreUsedUp(t *testing.T) {
	e := newEnv(t)
	app := e.built(builds.PlatformAndroid, ours)
	for range 4 {
		e.show(app, demos.OwnLimits{})
	}
	used, reference := e.show(app, demos.OwnLimits{Starts: 1})
	d := e.visit(reference)
	_, err := e.pod().MakeLink(bg, ours, NewLink{BuildID: app, User: "somebody"})
	refused(t, "while its last visitor is there", err, demos.ErrManyLinks)
	if err := e.demos().EndVisit(bg, ours, used.ID, d.ID); err != nil {
		t.Fatal(err)
	}
	e.show(app, demos.OwnLimits{})
	e.sql(`UPDATE build_gateway_demo_links SET ended_at = now() WHERE id <> $1`, used.ID)

	why := func() string {
		t.Helper()
		if err := e.demos().Round(bg); err != nil {
			t.Fatal(err)
		}
		return one[string](e, `SELECT COALESCE(ended_at::text, '') || ended_why FROM build_gateway_demo_links WHERE id = $1`, used.ID)
	}
	if got := why(); got != "" {
		t.Errorf("at once: ended %q", got)
	}
	e.sql(`UPDATE build_gateway_demos SET ended_at = now() - interval '8 days'`)
	if got := why(); !strings.HasSuffix(got, demos.ErrLinkUsedUp.Code) {
		t.Errorf("a week later: %q", got)
	}
	if all := e.links(ours); len(all) != 1 || all[0].Over != demos.ErrLinkUsedUp.Code {
		t.Errorf("he still sees why: %+v", all)
	}
	if keep := one[time.Time](e, `SELECT (job->>'keep_until')::timestamptz FROM build_gateway_builds WHERE id = $1`, app); time.Until(keep) > 8*24*time.Hour {
		t.Errorf("its app is kept until %s", keep)
	}
	_, err = e.demos().Start(bg, reference)
	refused(t, "a visitor who comes later", err, demos.ErrLinkUsedUp)
	e.sql(`UPDATE build_gateway_demo_links SET ended_at = now() - interval '8 days' WHERE id = $1`, used.ID)
	if all := e.links(ours); len(all) != 0 {
		t.Errorf("and then it is off the list: %+v", all)
	}
}

// Nobody sees, makes or ends anything of another workspace, and the hidden link of a phone is no link.
func TestLinks_OfAnotherWorkspace(t *testing.T) {
	e := newEnv(t)
	app := e.built(builds.PlatformAndroid, ours)
	l, reference := e.show(app, demos.OwnLimits{})
	d := e.visit(reference)
	s := e.pod()
	if all := e.links(theirs); len(all) != 0 {
		t.Errorf("their list: %+v", all)
	}
	if _, err := s.MakeLink(bg, theirs, NewLink{BuildID: app, User: "x"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("made with the build of another workspace: %v", err)
	}
	refused(t, "end it", s.demos.EndShown(bg, theirs, l.ID), demos.ErrNoLink)
	refused(t, "end its phone", s.demos.EndVisit(bg, theirs, l.ID, d.ID), demos.ErrNoDemo)
	if spent, err := e.builds.Spent(bg, theirs, []string{app}); err != nil || len(spent) != 0 {
		t.Errorf("what a build of another workspace costs: %v %v", spent, err)
	}

	p := e.make(ours, app, NewPhone{})
	opened := e.open(p)
	hidden := one[string](e, `SELECT link_id FROM build_gateway_phones WHERE id = $1`, p.ID)
	refused(t, "end the hidden link", s.demos.EndShown(bg, ours, hidden), demos.ErrNoLink)
	refused(t, "end the phone of its owner", s.demos.EndVisit(bg, ours, hidden, opened.ID), demos.ErrNoDemo)
	other, _ := e.show(app, demos.OwnLimits{})
	refused(t, "end the phone of another link", s.demos.EndVisit(bg, ours, other.ID, d.ID), demos.ErrNoDemo)
	if all := e.links(ours); len(all) != 2 || all[1].Open == nil {
		t.Errorf("nothing has changed: %+v", all)
	}
	if now := e.get(p); now.State != Running {
		t.Errorf("the phone: %+v", now)
	}
}

// An iPhone in the browser is for the workspaces of the setting, also when a link shows it.
func TestLinks_IPhone(t *testing.T) {
	e := newEnv(t)
	_, err := e.pod().MakeLink(bg, theirs, NewLink{BuildID: e.built(builds.PlatformIOS, theirs), User: "x"})
	refused(t, "an iPhone", err, ErrIPhone)
	if _, reference := e.show(e.built(builds.PlatformIOS, ours), demos.OwnLimits{}); reference == "" {
		t.Error("no link")
	}
}

// What gateway-bff calls: only with the token, no answer is kept in a cache, and only the one that makes a link has its secret.
func TestLinks_HTTP(t *testing.T) {
	e := newEnv(t)
	var log strings.Builder
	r := chi.NewRouter()
	HTTP{Service: e.pod(), Token: "the token of the services", Callers: workload.NewReceiver(workload.BuildGateway, slog.New(slog.NewJSONHandler(&log, nil)))}.Mount(r)
	call := func(method, path, body, token string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, "/internal/v1/workspaces/"+ours+"/links"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s may be kept in a cache", method, path)
		}
		var answer map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &answer)
		return w.Code, answer
	}
	const token = "the token of the services"
	app := e.built(builds.PlatformAndroid, ours)
	body := `{"build_id":"` + app + `","artifact":"","user":"u","max_minutes":10,"starts":3}`
	for _, wrong := range []string{"", "x"} {
		for _, c := range [][3]string{{"GET", "", ""}, {"POST", "", body}, {"DELETE", "/" + app, ""}, {"DELETE", "/" + app + "/visits/" + app, ""}} {
			if code, _ := call(c[0], c[1], c[2], wrong); code != 401 {
				t.Errorf("%s %s with the token %q: %d", c[0], c[1], wrong, code)
			}
		}
	}
	for body, want := range map[string]int{
		`{"build_id":"` + app + `","max_minutes":-1}`: 400,
		`{"build_id":"` + app + `","workspace":"x"}`:  400,
		`{"build_id":"0123456789abcdef"}`:             404,
	} {
		if code, _ := call("POST", "", body, token); code != want {
			t.Errorf("%s: %d, want %d", body, code, want)
		}
	}
	code, l := call("POST", "", body, token)
	if code != 201 || l["starts_left"] != 3.0 || l["max_minutes"] != 10.0 {
		t.Fatalf("%d %v", code, l)
	}
	_, reference, _ := strings.Cut(l["url"].(string), "#")
	id := l["id"].(string)
	code, all := call("GET", "", "", token)
	raw, _ := json.Marshal(all)
	if code != 200 || len(all["links"].([]any)) != 1 || all["counted_days"] != 90.0 || strings.Contains(string(raw), reference) || !strings.Contains(string(raw), `"amount":"0"`) {
		t.Errorf("%d %s", code, raw)
	}
	for path, want := range map[string]int{"/x": 404, "/" + app: 404, "/" + id + "/visits/x": 404, "/" + id + "/visits/" + app: 404} {
		if code, _ := call("DELETE", path, "", token); code != want {
			t.Errorf("DELETE %s: %d, want %d", path, code, want)
		}
	}
	for range 2 {
		if code, _ := call("DELETE", "/"+id, "", token); code != 204 {
			t.Errorf("the end: %d", code)
		}
	}
	if strings.Contains(log.String(), reference) {
		t.Error("the secret of a link is in the log")
	}
}

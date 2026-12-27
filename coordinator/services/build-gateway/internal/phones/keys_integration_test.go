//go:build integration

package phones

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/server"
)

// program is one that shows a key of a workspace.
type program struct {
	e         *env
	base, key string
}

// programs is the service with these keys: two of our workspace, of two people, and one of another workspace. A key that is not on the ring
// was revoked.
func (e *env) programs() (keyring *auth.StaticValidator, first, second, foreign program) {
	e.t.Helper()
	keyring = auth.NewStaticValidator()
	keyring.Add("iog_first", auth.Identity{WorkspaceID: ours, UserID: "maker", KeyName: "settings:first"})
	keyring.Add("iog_second", auth.Identity{WorkspaceID: ours, UserID: "colleague", KeyName: "settings:second"})
	keyring.Add("iog_foreign", auth.Identity{WorkspaceID: theirs, UserID: "stranger", KeyName: "settings:foreign"})
	r := chi.NewRouter()
	server.New(server.Deps{Service: e.builds, Validator: keyring, Logger: slog.New(slog.DiscardHandler)})(r)
	demos.HTTP{Service: e.demos(), Validator: keyring}.Mount(r)
	HTTP{Service: e.pod(), Token: "the token of gateway-bff", Keys: keyring, Base: "https://builds.example"}.Mount(r)
	web := httptest.NewServer(r)
	e.t.Cleanup(web.Close)
	return keyring, program{e, web.URL, "iog_first"}, program{e, web.URL, "iog_second"}, program{e, web.URL, "iog_foreign"}
}

func (p program) call(method, path, body string) reply {
	p.e.t.Helper()
	req, err := http.NewRequest(method, p.base+path, strings.NewReader(body))
	if err != nil {
		p.e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+p.key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		p.e.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	got, err := io.ReadAll(res.Body)
	if strings.HasPrefix(path, "/v1/phones") && res.Header.Get("Cache-Control") != "no-store" {
		p.e.t.Errorf("%s %s may be stored on the way", method, path)
	}
	return reply{res.StatusCode, string(got), res.Header, err}
}

func (p program) make(body string) *Phone {
	p.e.t.Helper()
	made := p.call("POST", "/v1/phones", body).must(p.e.t, "a phone of a program", 201, "")
	var phone Phone
	if err := json.Unmarshal([]byte(made.body), &phone); err != nil || !phone.WithKey {
		p.e.t.Fatalf("%v: %s", err, made.body)
	}
	return &phone
}

func (p program) names() (all []string) {
	p.e.t.Helper()
	var answer struct{ Phones []Phone }
	if err := json.Unmarshal([]byte(p.call("GET", "/v1/phones", "").must(p.e.t, "the list", 200, "").body), &answer); err != nil {
		p.e.t.Fatal(err)
	}
	for _, one := range answer.Phones {
		all = append(all, one.Name)
	}
	return all
}

// about are all calls about one phone.
var about = []struct{ method, path, body string }{
	{"GET", "", ""}, {"POST", "/apps", `{"build_id":"b"}`}, {"POST", "/open", ""}, {"POST", "/open", `{"now":true}`}, {"POST", "/pause", ""}, {"DELETE", "", ""},
}

// A person's phone has the sign-ins of that person in it. For a key it is not there, whoever has made the key, and a phone of another workspace
// is not there either. Nothing of it changes.
func TestKeys_NoPhoneOfAPerson(t *testing.T) {
	e := newEnv(t)
	keys, first, second, foreign := e.programs()
	persons, err := e.pod().Make(bg, ours, NewPhone{Platform: builds.PlatformAndroid, Name: "With my sign-ins", User: "maker"})
	if err != nil || persons.WithKey {
		t.Fatalf("%+v, %v", persons, err)
	}
	opening := e.open(persons)
	of := first.make(`{"platform":"android","name":"For the tests"}`)

	for _, one := range []struct {
		what  string
		who   program
		phone string
	}{
		{"the phone of a person, with a key of the same person", first, persons.ID},
		{"the phone of a person, with a key of another member", second, persons.ID},
		{"the phone of another workspace", foreign, of.ID},
		{"a phone that is none", first, strings.Repeat("0", 32)},
	} {
		for _, c := range about {
			one.who.call(c.method, "/v1/phones/"+one.phone+c.path, c.body).must(t, one.what+": "+c.method+" "+c.path, 404, "not_found")
		}
	}
	if now := e.get(persons); now.State != Running || now.Opening == nil || len(now.Apps) != 0 {
		t.Errorf("the phone of the person: %+v", now)
	}
	if is := one[string](e, `SELECT status FROM build_gateway_demos WHERE id = $1`, opening.ID); is == string(demos.Ended) {
		t.Error("its opening has ended")
	}
	if a, b, c := first.names(), second.names(), foreign.names(); !slices.Equal(a, []string{"For the tests"}) || !slices.Equal(b, a) || len(c) != 0 {
		t.Errorf("the lists: %q, %q, %q", a, b, c)
	}
	// People of the workspace see both, and which is which.
	if all := e.list(ours); len(all) != 2 || !all[0].WithKey || all[1].WithKey {
		t.Errorf("the page of the workspace: %+v", all)
	}

	keys.Add("iog_first", auth.Identity{}) // so that a mistake here would find a phone without a workspace
	first.call("GET", "/v1/phones/"+of.ID, "").must(t, "a key that belongs nowhere", 404, "not_found")
	for _, key := range []string{"iog_revoked", ""} {
		revoked := program{e, first.base, key}
		revoked.call("GET", "/v1/phones", "").must(t, "the list with a revoked key", 401, map[bool]string{true: "missing_api_key", false: "invalid_api_key"}[key == ""])
		revoked.call("POST", "/v1/phones", `{"platform":"android"}`).must(t, "a phone with a revoked key", 401, map[bool]string{true: "missing_api_key", false: "invalid_api_key"}[key == ""])
	}
	// The key is good for these routes only, and the token of gateway-bff not for them.
	second.call("GET", "/internal/v1/workspaces/"+ours+"/phones", "").must(t, "the inside with a key", 401, "")
	program{e, first.base, "the token of gateway-bff"}.call("GET", "/v1/phones", "").must(t, "the token as a key", 401, "invalid_api_key")
}

// What the body says about the person does not count: the one who made the key pays nothing for a Mac of his own, and nobody else's.
func TestKeys_TheKeySaysWho(t *testing.T) {
	e := newEnv(t)
	_, first, second, _ := e.programs()
	p := first.make(`{"platform":"android","user":"somebody else"}`)
	if by := one[string](e, `SELECT made_by FROM build_gateway_demo_links l JOIN build_gateway_phones p ON p.link_id = l.id WHERE p.id = $1`, p.ID); by != "maker" {
		t.Errorf("made by %q", by)
	}
	second.call("POST", "/v1/phones/"+p.ID+"/open", `{"user":"maker"}`).must(t, "who opens it", 400, "invalid_body")
	second.call("POST", "/v1/phones/"+p.ID+"/open", "").must(t, "open", 201, "")
	if who := one[string](e, `SELECT person FROM build_gateway_demos WHERE phone_id = $1`, p.ID); who != "colleague" {
		t.Errorf("opened by %q", who)
	}
	permit := first.call("POST", "/v1/phones/apps", `{"file_name":"cinema.apk","bytes":1000}`).must(t, "a permit", 201, "")
	if url, _ := permit.field("url").(string); !strings.HasPrefix(url, "https://builds.example/v1/phones/apps/") {
		t.Errorf("the file goes to %q", url)
	}
}

// A program that asks for it reads what its phone costs, and what it has cost since its day began, while it is open and after that. And the name
// with which an app is opened.
func TestKeys_WhatItHasCostToday(t *testing.T) {
	e := newEnv(t)
	_, first, _, _ := e.programs()
	e.credit.Grant(ours, 100*credittest.Price)
	p := first.make(`{"platform":"android"}`)
	if _, err := e.add(p, "books.apk", apkOf("Books", "1")); err != nil {
		t.Fatal(err)
	}
	list := func(path string) *Phone {
		t.Helper()
		var answer struct{ Phones []Phone }
		if err := json.Unmarshal([]byte(first.call("GET", path, "").must(t, "the list", 200, "").body), &answer); err != nil || len(answer.Phones) != 1 {
			t.Fatalf("%v %+v", err, answer)
		}
		return &answer.Phones[0]
	}
	if now := list("/v1/phones"); now.Cost != nil || len(now.Apps) != 1 || !strings.Contains(now.Apps[0].AppID, ".") {
		t.Errorf("without a question about it: %+v", now)
	}
	if c := list("/v1/phones?cost=1").Cost; c == nil || c.Price != credittest.Price || c.DayMinutes != 0 || c.Day != 0 || c.DayEnds != nil {
		t.Errorf("before its first opening: %+v", c)
	}
	e.builds.AskAboutPhones(e.demos()) // as in the program
	m := e.opened(p, e.serve(e.pod()), Choice{})
	e.sql(`UPDATE build_gateway_demos SET status = 'running', picture_at = now(), device_at = now() WHERE id = $1`, m.demo.ID)
	if c := list("/v1/phones?cost=1").Cost; c == nil || c.DayMinutes != 1 || c.Day != credittest.Price || c.UsedMinutes != 1 {
		t.Errorf("in its first minute: %+v", c)
	}
	m.save(1, "his notes").must(t, "save", 200, "")
	first.call("POST", "/v1/phones/"+p.ID+"/pause", "").must(t, "pause", 204, "")
	m.done(1, "").must(t, "done", 204, "")
	m.gone()
	if h := e.credit.Hold(m.order); h == nil || h.Open {
		t.Fatalf("the opening is not booked: %+v", h)
	}
	if c := list("/v1/phones?cost=1").Cost; c == nil || c.DayMinutes != 1 || c.Day != credittest.Price || c.UsedMinutes != 0 || c.Left != 19 {
		t.Errorf("after it: %+v", c)
	}
	// billing-svc is away: the phones are there, and nothing is said about a price.
	e.credit.Away(true)
	if now := list("/v1/phones?cost=1"); now.Cost != nil {
		t.Errorf("without billing-svc: %+v", now.Cost)
	}
}

// An app that the phone does not take is told as soon as the phone knows it, with the reason, and not only when it is paused.
func TestKeys_AnAppThatThePhoneDoesNotTake(t *testing.T) {
	e := newEnv(t)
	_, first, _, _ := e.programs()
	e.credit.Grant(ours, 100*credittest.Price)
	p := first.make(`{"platform":"android"}`)
	e.added(p, "books.apk", apkOf("Books", "1"))
	base := e.serve(e.pod())
	m := e.opened(p, base, Choice{})
	listed := func(what string) demos.OwnedApp {
		t.Helper()
		var answer struct{ Phones []Phone }
		if err := json.Unmarshal([]byte(first.call("GET", "/v1/phones", "").must(t, "the list", 200, "").body), &answer); err != nil || len(answer.Phones) != 1 || len(answer.Phones[0].Apps) == 0 {
			t.Fatalf("%s: %v %+v", what, err, answer)
		}
		return answer.Phones[0].Apps[0]
	}
	const reason = "Android does not take this app (INSTALL_FAILED_INVALID_APK: code is missing)"
	says := func(key, more string) reply {
		return m.post("/apps", key, `{"not_installed":{"com.example.books":"`+reason+more+`","com.example.other":"nobody has sent it"}}`)
	}
	says(m.key, "").must(t, "with the key of the order", 401, "bad_key")
	says(p.ID, "").must(t, "with no key of ours", 401, "bad_key")
	m.post("/apps", m.own, `[]`).must(t, "no list", 400, "invalid_body")
	if a := listed("before"); a.NotInstalled || a.Why != "" {
		t.Errorf("before: %+v", a)
	}
	says(m.own, `\n`+strings.Repeat("x", 1000)).must(t, "the word", 204, "")
	if a := listed("a long one"); !a.NotInstalled || !strings.HasPrefix(a.Why, reason+" xx") || len([]rune(a.Why)) > 400 {
		t.Errorf("a long reason: %+v", a)
	}
	says(m.own, "").must(t, "the word", 204, "")
	if a := listed("open"); !a.NotInstalled || a.Why != reason || a.Waits {
		t.Errorf("open: %+v", a)
	}
	// Its next build waits, and no older one of it runs. The word about the one before does not touch it.
	next := func(what string, now demos.OwnedApp) {
		t.Helper()
		if now.NotInstalled || now.Why != "" || !now.Waits || now.Runs != nil {
			t.Errorf("%s: %+v", what, now)
		}
	}
	next("the next build", e.added(p, "books.apk", apkOf("Books", "2")).Apps[0])
	says(m.own, "").must(t, "once more", 204, "")
	next("after another word", listed("another word"))
	m.save(1, "his notes").must(t, "save", 200, "")
	first.call("POST", "/v1/phones/"+p.ID+"/pause", "").must(t, "pause", 204, "")
	m.post("/done", m.own, `{"last_save":1,"apps":{"com.example.books":"not_installed"}}`).must(t, "done", 204, "")
	m.gone()
	says(m.own, "").must(t, "after the end", 401, "bad_key")
	if a := listed("paused"); a.NotInstalled || a.Waits {
		t.Errorf("paused: %+v", a)
	}

	// This one is refused as well, and with the end its reason stays. When the phone has taken it there is none.
	m = e.opened(p, base, Choice{})
	says(m.own, "").must(t, "the word", 204, "")
	m.save(1, "his notes").must(t, "save", 200, "")
	first.call("POST", "/v1/phones/"+p.ID+"/pause", "").must(t, "pause", 204, "")
	m.post("/done", m.own, `{"last_save":1,"apps":{"com.example.books":"not_installed"}}`).must(t, "done", 204, "")
	m.gone()
	if a := listed("paused"); !a.NotInstalled || a.Why != reason {
		t.Errorf("paused after it was refused: %+v", a)
	}
	m = e.opened(p, base, Choice{})
	m.post("/apps", m.own, `{"not_installed":{}}`).must(t, "all are there", 204, "")
	if a := listed("open again"); a.NotInstalled || a.Why != "" {
		t.Errorf("it is there now: %+v", a)
	}
}

// The open phone goes on with the build that it was opened with. Whoever has sent a newer one reads which of them runs, and since when both are
// there, for their files have the same name.
func TestKeys_AnOlderBuildRuns(t *testing.T) {
	e := newEnv(t)
	_, first, _, foreign := e.programs()
	e.credit.Grant(ours, 100*credittest.Price)
	p := first.make(`{"platform":"android"}`)
	before := e.added(p, "app.apk", apkOf("Books", "1")).Apps[0]
	m := e.opened(p, e.serve(e.pod()), Choice{})
	books := func(what string, now *Phone) demos.OwnedApp {
		t.Helper()
		for _, a := range now.Apps {
			if a.App == "Books" {
				return a
			}
		}
		t.Fatalf("%s: %+v", what, now.Apps)
		return demos.OwnedApp{}
	}
	listed := func() *Phone {
		t.Helper()
		var answer struct{ Phones []Phone }
		if err := json.Unmarshal([]byte(first.call("GET", "/v1/phones", "").must(t, "the list", 200, "").body), &answer); err != nil || len(answer.Phones) != 1 {
			t.Fatalf("%v %+v", err, answer)
		}
		return &answer.Phones[0]
	}
	if a := books("nothing new", listed()); a.Waits || a.Runs != nil || a.At != nil {
		t.Errorf("nothing new: %+v", a)
	}
	older := func(what string, now *Phone) {
		t.Helper()
		a := books(what, now)
		if !a.Waits || a.Runs == nil || a.Runs.BuildID != before.BuildID || a.Runs.Artifact != "app.apk" || a.BuildID == before.BuildID {
			t.Fatalf("%s: %+v, runs %+v", what, a, a.Runs)
		}
		if a.At == nil || a.Runs.At == nil || !a.Runs.At.Before(*a.At) {
			t.Errorf("%s: since %v, and before %v", what, a.At, a.Runs.At)
		}
	}
	older("the answer to it", e.added(p, "app.apk", apkOf("Books", "2")))
	older("the list", listed())
	older("two later", e.added(p, "app.apk", apkOf("Books", "3")))
	if now := e.added(p, "notes.apk", apkOf("Notes", "1")); !now.Apps[1].Waits || now.Apps[1].Runs != nil || now.Apps[1].At != nil {
		t.Errorf("one that the open phone does not have: %+v", now.Apps[1])
	}
	if _, err := e.pod().RemoveApp(bg, ours, p.ID, books("before it goes", e.get(p)).ID); err != nil {
		t.Fatal(err)
	}
	older("taken off and sent again", e.added(p, "app.apk", apkOf("Books", "4")))
	foreign.call("GET", "/v1/phones/"+p.ID, "").must(t, "for another workspace", 404, "not_found")

	m.save(1, "his notes").must(t, "save", 200, "")
	first.call("POST", "/v1/phones/"+p.ID+"/pause", "").must(t, "pause", 204, "")
	m.done(1, "").must(t, "done", 204, "")
	m.gone()
	if a := books("paused", listed()); a.Waits || a.Runs != nil {
		t.Errorf("paused: %+v", a)
	}
	e.opened(p, e.serve(e.pod()), Choice{})
	if a := books("open again", listed()); a.Waits || a.Runs != nil {
		t.Errorf("open again: %+v", a)
	}
}

// A program opens its phone, comes back to it with the same key for the picture, and nobody has to remember to close it. A person has no
// such limit, also not for a phone that a program has made.
func TestKeys_AForgottenPhonePauses(t *testing.T) {
	e := newEnv(t)
	_, first, second, _ := e.programs()
	p := first.make(`{"platform":"android"}`)
	idle := func() (seconds *int) {
		return one[*int](e, `SELECT idle_seconds FROM build_gateway_demo_links l JOIN build_gateway_phones p ON p.link_id = l.id WHERE p.id = $1`, p.ID)
	}
	open := "/v1/phones/" + p.ID + "/open"
	for _, bad := range []string{"0", "59", "7201", "-1"} {
		first.call("POST", open, `{"idle_seconds":`+bad+`}`).must(t, "a limit of "+bad, 400, ErrIdle.Code)
	}
	if e.get(p).State != Paused {
		t.Error("a refused call has opened it")
	}
	opened := first.call("POST", open, "").must(t, "open", 201, "")
	if is := idle(); is == nil || *is != 600 {
		t.Errorf("it stands untouched for %v", is)
	}
	again := second.call("POST", open, `{"idle_seconds":1800}`).must(t, "open again", 200, "")
	if opened.field("id") != again.field("id") || opened.field("viewer_key") != again.field("viewer_key") || again.field("viewer_key") == "" {
		t.Errorf("%s, then %s", opened.body, again.body)
	}
	if is := idle(); is == nil || *is != 1800 {
		t.Errorf("now it stands untouched for %v", is)
	}

	// The pod that has the phone hears it.
	var d demos.Started
	if err := json.Unmarshal([]byte(again.body), &d); err != nil {
		t.Fatal(err)
	}
	if a := e.hold(&d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)}); a.IdleSeconds != 1800 || a.State.Idle != 1800 {
		t.Errorf("the pod hears %d seconds, and has %d for the page", a.IdleSeconds, a.State.Idle)
	}
	// And so does everybody who sees the phone in a list.
	if now := e.get(p); now.Opening == nil || now.Opening.Idle != 1800 {
		t.Errorf("the phone says %+v", now.Opening)
	}

	// Then a person looks at it on the website. The program may be gone by then, and nobody would think of its phone.
	if _, fresh, err := e.pod().Open(bg, ours, p.ID, Choice{User: "owner"}); err != nil || fresh {
		t.Errorf("fresh %v, %v", fresh, err)
	}
	if is := idle(); is == nil || *is != 1800 {
		t.Errorf("after a look on the website it stands untouched for %v", is)
	}
	first.call("POST", "/v1/phones/"+p.ID+"/pause", "").must(t, "pause", 204, "")
	if now := e.get(p); now.State == Running {
		t.Errorf("after the pause: %+v", now)
	}
	if _, fresh, err := e.pod().Open(bg, ours, p.ID, Choice{User: "owner", Now: true}); err != nil || !fresh || idle() != nil {
		t.Errorf("a new opening by a person: fresh %v, %v, limit %v", fresh, err, idle())
	}
	first.call("DELETE", "/v1/phones/"+p.ID, "").must(t, "delete", 204, "")
	first.call("POST", open, "").must(t, "open a deleted one", 409, ErrDeleted.Code)
	if back, err := e.pod().BringBack(bg, ours, p.ID); err != nil || !back.WithKey {
		t.Errorf("a person brings it back: %+v, %v", back, err)
	}
}

// The doors from before know nothing of whose phone it is: a phone runs there as an order among the builds, and as a demo. The phone of a
// person is not there for a key, and nothing that a key says there reaches it. A demo of a link is there as always, for its maker has the key.
func TestKeys_NoPhoneAtTheOlderDoors(t *testing.T) {
	e := newEnv(t)
	_, first, _, _ := e.programs()
	persons, err := e.pod().Make(bg, ours, NewPhone{Platform: builds.PlatformAndroid, Name: "With my sign-ins", User: "maker"})
	if err != nil {
		t.Fatal(err)
	}
	m := e.opened(persons, e.serve(e.pod()), Choice{User: "maker"})
	m.save(1, "the first minutes").must(t, "save", 200, "")
	e.sql(`UPDATE build_gateway_demos SET status = 'running', picture_at = now(), device_at = now() WHERE id = $1`, m.demo.ID)
	built := e.built(builds.PlatformAndroid, ours)

	for _, path := range []string{"/v1/builds", "/v1/builds?status=running", "/v1/demos"} {
		if list := first.call("GET", path, "").must(t, path, 200, ""); strings.Contains(list.body, m.order) || strings.Contains(list.body, m.demo.ID) {
			t.Errorf("GET %s has the phone of a person: %s", path, list.body)
		}
	}
	if list := first.call("GET", "/v1/builds?limit=1", ""); !strings.Contains(list.body, built) {
		t.Errorf("the newest build is not the only one: %s", list.body)
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/v1/builds/" + m.order}, {"GET", "/v1/builds/" + m.order + "/logs"}, {"DELETE", "/v1/builds/" + m.order},
		{"DELETE", "/v1/builds/" + m.order + "/lease"}, {"GET", "/v1/builds/" + m.order + "/artifacts/app.apk"}, {"PUT", "/v1/builds/" + m.order + "/source"},
		{"DELETE", "/v1/demos/" + m.demo.ID},
	} {
		if is := first.call(c.method, c.path, ""); is.status != 404 {
			t.Errorf("%s %s: %d %s", c.method, c.path, is.status, is.body)
		}
	}
	// A link belongs to a result, and a phone has none. Whatever a key says there, the phone goes on (looked at below).
	for _, method := range []string{"POST", "GET", "DELETE"} {
		if is := first.call(method, "/v1/builds/"+m.order+"/install-links", ""); is.status == 201 || strings.Contains(is.body, m.demo.ID) {
			t.Errorf("%s of install links: %d %s", method, is.status, is.body)
		}
	}
	first.call("GET", "/v1/builds/"+built, "").must(t, "a build", 200, "")
	if err := e.demos().Round(bg); err != nil {
		t.Fatal(err)
	}
	if b, err := e.builds.Get(bg, ours, m.order); err != nil || b.Status != builds.StatusRunning {
		t.Errorf("the machine of the phone: %+v, %v", b, err)
	}
	if now := e.get(persons); now.State != Running {
		t.Errorf("the phone: %+v", now)
	}
	// His minutes are in the balance all the same: they are the workspace's credit.
	if b := first.call("GET", "/v1/builds/credit", "").must(t, "the balance", 200, ""); !strings.Contains(b.body, `"phone":true`) {
		t.Errorf("the balance: %s", b.body)
	}
}

// A program that makes a phone for each run and deletes it uses up no phone of a person.
func TestKeys_CountApart(t *testing.T) {
	e := newEnv(t)
	_, first, _, _ := e.programs()
	e.sql(`INSERT INTO build_gateway_phones (id, workspace_id, name, app, platform, build_id, link_id, stays, with_key, deleted_at)
SELECT lpad(n::text, 32, '0'), $1, 'run ' || n, '', 'android', '', 'none' || n, TRUE, TRUE, now() FROM generate_series(1, $2) n`, ours, 5*mostPhones)
	first.call("POST", "/v1/phones", `{"platform":"android"}`).must(t, "one more of a program", 409, ErrMany.Code)
	e.bare(builds.PlatformAndroid)
}

// Programs and people of a workspace share its limits and its credit.
func TestKeys_LimitsAndCredit(t *testing.T) {
	e := newEnv(t)
	_, first, _, foreign := e.programs()
	a, b := first.make(`{"platform":"android"}`), first.make(`{"platform":"android"}`)
	foreign.call("POST", "/v1/phones", `{"platform":"ios"}`).must(t, "an iPhone where none are open", 403, ErrIPhone.Code)
	first.make(`{"platform":"ios"}`)

	// A person has one open, and there is room for no other one: the same for a key.
	persons := e.bare(builds.PlatformAndroid)
	e.open(persons)
	first.call("POST", "/v1/phones/"+a.ID+"/open", "").must(t, "one too many", 429, demos.ErrWorkspace.Code)
	if err := e.pod().Pause(bg, ours, persons.ID); err != nil {
		t.Fatal(err)
	}
	first.call("POST", "/v1/phones/"+a.ID+"/open", "").must(t, "there is room again", 201, "")
	first.call("POST", "/v1/phones/"+b.ID+"/open", "").must(t, "two of the program", 429, demos.ErrWorkspace.Code)
	first.call("POST", "/v1/phones/"+a.ID+"/pause", "").must(t, "pause", 204, "")

	e.credit.Freeze(ours, true)
	var d demos.Started
	if err := json.Unmarshal([]byte(first.call("POST", "/v1/phones/"+b.ID+"/open", "").must(t, "open without credit", 201, "").body), &d); err != nil {
		t.Fatal(err)
	}
	e.hold(&d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
	e.round(&d)
	if now := e.get(b); now.State != Paused || now.Last == nil || now.Last.Reason != demos.NoCredit {
		t.Errorf("without credit: %+v", now)
	}
	e.credit.Freeze(ours, false)
	e.credit.Grant(ours, 100*credit.Grid)
}

// A pod of the release before writes a phone without the new column, and reads one that has it.
func TestKeys_BesideThePodsOfBefore(t *testing.T) {
	e := newEnv(t)
	_, first, _, _ := e.programs()
	p := e.bare(builds.PlatformAndroid)
	e.sql(`ALTER TABLE build_gateway_phones DROP COLUMN with_key`)
	if err := e.pod().EnsureSchema(bg); err != nil {
		t.Fatal(err)
	}
	e.sql(`INSERT INTO build_gateway_phones (id, workspace_id, name, app, platform, build_id, link_id, stays) VALUES ($1, $2, 'Of before', '', 'android', '', 'none', TRUE)`,
		strings.Repeat("a", 32), ours)
	if e.get(p).WithKey || len(e.list(ours)) != 2 {
		t.Errorf("the phones of before: %+v", e.list(ours))
	}
	if all := first.names(); len(all) != 0 {
		t.Errorf("a key sees %q", all)
	}
}

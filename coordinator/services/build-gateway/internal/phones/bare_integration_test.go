//go:build integration

package phones

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// bare makes a phone without any app, that stays.
func (e *env) bare(platform string) *Phone {
	e.t.Helper()
	p, err := e.pod().Make(bg, ours, NewPhone{Platform: platform, User: "somebody"})
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// none says that a phone has no app, for its page and in each table.
func (e *env) none(what string, p *Phone) {
	e.t.Helper()
	now := e.get(p)
	raw, _ := json.Marshal(now)
	if len(now.Apps) != 0 || now.App != "" || now.BuildID != "" || !strings.Contains(string(raw), `"apps":[]`) {
		e.t.Errorf("%s: %s", what, raw)
	}
	if n := one[int](e, `
SELECT count(*)::int FROM build_gateway_demo_links l JOIN build_gateway_phones p ON p.link_id = l.id
 WHERE p.id = $1 AND (l.build_id <> '' OR l.artifact <> '' OR l.app <> '' OR EXISTS (SELECT FROM build_gateway_demo_link_apps a WHERE a.link_id = l.id AND a.build_id <> ''))`, p.ID); n != 0 {
		e.t.Errorf("%s: its link still has one", what)
	}
}

// listOf is the list of apps in the order of an opening.
func (e *env) listOf(d *demos.Started) (list string, files int) {
	e.t.Helper()
	env, all := e.sent(d)
	if env["DEMO_HOME"] != "1" || env["DEMO_APPS"] != "app/apps.json" {
		e.t.Errorf("it is locked to an app: %v", env)
	}
	return all["app/apps.json"], len(all)
}

// Without a file: it has a name, and opens with a home screen and an empty list. Its first app comes later, and is there the next time.
func TestBare_OpensAtItsHomeScreen(t *testing.T) {
	for platform, want := range map[string]struct{ name, app, file, body string }{
		builds.PlatformAndroid: {"My Android phone", "app/1.apk", "cinema.apk", apkOf("Cinema", "1")},
		builds.PlatformIOS:     {"My iPhone", "app/1.zip", "Cinema.zip", iosNamed("Cinema", "com.example.cinema")},
	} {
		t.Run(platform, func(t *testing.T) {
			e := newEnv(t)
			base := e.serve(e.pod())
			p := e.bare(platform)
			if p.Name != want.name || p.State != Paused || !p.Stays || !p.Whole || !p.Keeps || p.Platform != platform {
				t.Errorf("%+v", p)
			}
			e.none("a new one", p)

			m := e.opened(p, base, Choice{})
			if list, files := e.listOf(m.demo); list != "[]" || files != 2 { // the kit, which has one, and the list
				t.Errorf("the list is %s, with %d files", list, files)
			}
			if env, _ := e.sent(m.demo); env["DEMO_APP"] != want.app || env["PHONE_DATA_URL"] == "" {
				t.Errorf("the order: %v", env)
			}
			p = e.added(p, want.file, want.body)
			if len(p.Apps) != 1 || !p.Apps[0].Waits || p.App != "Cinema" || p.BuildID != p.Apps[0].BuildID {
				t.Errorf("its first app, while it is open: %+v", p)
			}
			m.save(1, "what he has done without any app").must(t, "save", 200, "")
			e.pause(p)
			m.done(1, "").must(t, "done", 204, "")
			m.gone()
			if now := e.get(p); now.Data == nil || now.Trouble != "" || len(now.Apps) != 1 || now.Apps[0].Waits {
				t.Errorf("after it: %+v", now)
			}
			if !e.keptUntil(p.Apps[0].BuildID) {
				t.Error("its first app is not kept")
			}
			if list, files := e.listOf(e.opened(p, base, Choice{}).demo); !strings.Contains(list, `"name":"Cinema"`) || files != 3 {
				t.Errorf("the next time: %s, %d files", list, files)
			}
		})
	}
}

// The last app goes like every other one, on the page or on the phone itself, and the phone stays with all that is saved of it.
func TestBare_TheLastAppGoes(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	takes := map[string]func(p *Phone){
		"on the page": func(p *Phone) {
			if now, err := e.pod().RemoveApp(bg, ours, p.ID, p.Apps[0].ID); err != nil || len(now.Apps) != 0 {
				t.Errorf("%+v, %v", now, err)
			}
		},
		"on the page, made by a pod of the release before": func(p *Phone) {
			e.sql(`DELETE FROM build_gateway_demo_link_apps WHERE id = $1`, p.Apps[0].ID)
			if now, err := e.pod().RemoveApp(bg, ours, p.ID, e.get(p).Apps[0].ID); err != nil || len(now.Apps) != 0 {
				t.Errorf("%+v, %v", now, err)
			}
		},
		"on the phone": func(p *Phone) {
			m := e.opened(p, base, Choice{})
			m.save(1, "without the app").must(t, "save", 200, "")
			e.pause(p)
			m.post("/done", m.own, `{"last_save":1,"apps":{"com.example.shop":"removed"}}`).must(t, "done", 204, "")
			m.gone()
		},
	}
	for what, take := range takes {
		p := e.android()
		e.closed(p, base, "with the app")
		take(p)
		e.none(what, p)
		if e.keptUntil(p.Apps[0].BuildID) {
			t.Errorf("%s: its file is kept for nobody", what)
		}
		for range 2 { // what looks after phones from before gives it no app back
			if err := e.demos().Round(bg); err != nil {
				t.Fatal(err)
			}
		}
		e.sql(`UPDATE build_gateway_phones SET created_at = now() - interval '2 minutes', app_kept = FALSE`)
		e.sweep()
		e.none(what+", later", p)
		if now := e.get(p); now.Data == nil || now.State != Paused {
			t.Errorf("%s: %+v", what, now)
		}
		if n := one[int](e, `SELECT count(*)::int FROM build_gateway_phones WHERE NOT app_kept`); n != 0 {
			t.Errorf("%s: %d phones are looked at again and again", what, n)
		}
		m := e.opened(p, base, Choice{})
		if list, _ := e.listOf(m.demo); list != "[]" {
			t.Errorf("%s: the next opening has %s", what, list)
		}
		// And the same app may come back.
		if now := e.added(p, "shop.apk", apkOf("Shop", "2")); len(now.Apps) != 1 || !now.Apps[0].Waits {
			t.Errorf("%s: %+v", what, now.Apps)
		}
		e.pause(p)
		m.done(0, "").must(t, "done", 204, "")
		m.gone()
	}
}

// During the roll-out, or after a step back, a pod of the release before looks after such a phone, too. It puts an app without a name and
// without a build on its list. That is none, and it is in nobody's way.
func TestBare_APodOfTheReleaseBefore(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.bare(builds.PlatformAndroid)
	e.sql(`INSERT INTO build_gateway_demo_link_apps (id, link_id, build_id, artifact, app, app_id, bytes) SELECT link_id, link_id, '', '', '', '', 0 FROM build_gateway_phones`)
	e.none("with its row", p)
	m := e.opened(p, base, Choice{})
	if list, _ := e.listOf(m.demo); list != "[]" {
		t.Errorf("the list is %s", list)
	}
	e.pause(p)
	m.done(0, "").must(t, "done", 204, "")
	m.gone()
	p = e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_demo_link_apps`); n != 1 || len(p.Apps) != 1 {
		t.Errorf("%d rows, %+v", n, p.Apps)
	}
	if _, err := e.pod().RemoveApp(bg, ours, p.ID, p.Apps[0].ID); err != nil {
		t.Fatal(err)
	}
	e.none("again", p)
	if err := e.pod().EraseWorkspace(bg, ours); err != nil {
		t.Error(err)
	}
}

// Its first app cannot be kept: then it has none, as before.
func TestBare_AFirstAppThatCannotBeKept(t *testing.T) {
	e := newEnv(t)
	p := e.bare(builds.PlatformAndroid)
	sent, err := e.send(ours, "cinema.apk", apkOf("Cinema", "1"))
	if err != nil {
		t.Fatal(err)
	}
	e.noKeep = true
	_, err = e.pod().AddApp(bg, ours, p.ID, NewApp{BuildID: sent.BuildID})
	e.noKeep = false
	if err == nil {
		t.Error("it was added")
	}
	e.none("after it", p)
	_, err = e.add(p, "Cinema.zip", iosNamed("Cinema", "com.example.cinema"))
	e.refusedAs(err, "other_phone")
	e.none("after an app of the other kind", p)
}

// An order without any app, that has not got its files yet, stays one, whatever comes in between.
func TestBare_TheListOfAnOrderStays(t *testing.T) {
	e := newEnv(t)
	p := e.bare(builds.PlatformAndroid)
	d := e.open(p)
	e.come(d)
	e.files.FailPuts(errors.New("the store is away"))
	_ = e.demos().Round(bg)
	e.eventually("the order, given back for a second try", func() bool {
		return one[bool](e, `SELECT order_id IS NOT NULL AND ordered_at IS NULL AND claimed_until < now() + interval '11 seconds' FROM build_gateway_demos`)
	})
	e.files.FailPuts(nil)
	e.added(p, "cinema.apk", apkOf("Cinema", "1"))
	e.sql(`UPDATE build_gateway_demos SET claimed_until = now() - interval '1 second'`)
	e.round(d)
	if list, files := e.listOf(d); list != "[]" || files != 2 {
		t.Errorf("%s, %d files", list, files)
	}
	if now := e.get(p); !now.Apps[0].Waits {
		t.Error("the new app does not wait for the next opening")
	}
}

// Who may not have such a phone gets none, and nothing of it stays.
func TestBare_Refusals(t *testing.T) {
	e := newEnv(t)
	refuse := func(what, code, workspace string, n NewPhone) {
		t.Helper()
		_, err := e.pod().Make(bg, workspace, n)
		e.refusedAs(err, code)
		if n := one[int](e, `SELECT (SELECT count(*) FROM build_gateway_phones)::int + (SELECT count(*) FROM build_gateway_demo_links)::int`); n != 0 {
			t.Errorf("%s: something is there", what)
		}
	}
	refuse("an iPhone for others", "iphone_not_open", theirs, NewPhone{Platform: builds.PlatformIOS})
	refuse("a kind that nobody knows", "switched_off", ours, NewPhone{Platform: "windows"})
	refuse("a bad name", "wrong_name", ours, NewPhone{Platform: builds.PlatformAndroid, Name: "\u202e"})
	if _, err := e.pod().Make(bg, ours, NewPhone{Name: "of no kind"}); err == nil {
		t.Error("a phone of no kind is there")
	}
	e.whole = []string{builds.PlatformIOS}
	refuse("one that is locked to its app", "app_needed", ours, NewPhone{Platform: builds.PlatformAndroid})
	e.off = true
	refuse("switched off", "switched_off", ours, NewPhone{Platform: builds.PlatformAndroid})
}

// The switch back to phones that are locked to one app: a phone without any does not open, and holds up nobody. Its data stays.
func TestBare_SwitchedOffAgain(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p, other := e.bare(builds.PlatformAndroid), e.android()
	e.closed(p, base, "what he has done")
	e.whole = nil
	d := e.open(p)
	e.come(d)
	_ = e.demos().Round(bg)
	e.eventually("the end of the opening", func() bool {
		return one[bool](e, `SELECT status = 'ended' AND reason = 'start_failed' FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
	if now := e.get(p); now.Data == nil || now.State != Paused {
		t.Errorf("%+v", now)
	}
	_, err := e.pod().RemoveApp(bg, ours, other.ID, other.Apps[0].ID)
	e.refusedAs(err, "last_app")
	m := e.opened(other, base, Choice{})
	if env, files := e.sent(m.demo); env["DEMO_HOME"] != "" || files["app/app.apk"] == "" {
		t.Errorf("the other one: %v", env)
	}
	e.pause(other)
	m.done(0, "").must(t, "done", 204, "")
	m.gone()
	e.whole = []string{builds.PlatformAndroid}
	if list, _ := e.listOf(e.opened(p, base, Choice{}).demo); list != "[]" {
		t.Errorf("switched on again: %s", list)
	}
}

// One for a single time needs no app either, and is gone after its opening.
func TestBare_ForOneTime(t *testing.T) {
	e := newEnv(t)
	p, err := e.pod().Make(bg, ours, NewPhone{Platform: builds.PlatformAndroid, Temporary: true, Name: "Once", User: "somebody"})
	if err != nil || p.Stays || p.Whole || p.Name != "Once" {
		t.Fatalf("%+v, %v", p, err)
	}
	d := e.open(p)
	e.come(d)
	e.round(d)
	e.eventually("the source of the order", func() bool {
		return one[bool](e, `SELECT ordered_at IS NOT NULL FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
	if list, _ := e.listOf(d); list != "[]" {
		t.Errorf("the list is %s", list)
	}
	if env, _ := e.sent(d); env["PHONE_DATA_URL"] != "" {
		t.Errorf("it keeps something: %v", env)
	}
	e.pause(p)
	e.mac(one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID), builds.StatusSucceeded)
	if err := e.demos().Round(bg); err != nil {
		t.Fatal(err)
	}
	e.sweep()
	if all := e.list(ours); len(all) != 0 {
		t.Errorf("%+v", all)
	}
}

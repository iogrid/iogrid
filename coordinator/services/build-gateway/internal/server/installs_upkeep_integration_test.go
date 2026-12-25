//go:build integration

package server_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/archive/apptest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/install"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
)

// What a maker and we do with the apps on iPhones after the first link: rights, room, new
// versions, and taking something back.

// appWith is an app with a film of so many MB, which cannot be packed.
func appWith(bundleID, version string, mb int) map[string][]byte {
	return map[string][]byte{"Demo.xcarchive.zip": apptest.Archive("Big", bundleID, version, map[string][]byte{"film": randomBytes(mb << 20)})}
}

const app, look, use = "/v1/installs/current/app", "/v1/install-links/lookup", "/v1/installs"

func linksOf(build string) string { return "/v1/builds/" + build + "/install-links" }

// --- rights -----------------------------------------------------------------------

func TestInstalls_RightsByProgram(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	widget := map[string][]byte{
		"PlugIns/Widget.appex/Info.plist": []byte(apptest.List("CFBundleIdentifier", apptest.Text("org.example.demo.widget"), "CFBundleExecutable", apptest.Text("Widget"))),
		"PlugIns/Widget.appex/Widget":     apptest.Program(apptest.ARM64, apptest.ForPhone),
	}
	push, none := []byte(apptest.List("aps-environment", apptest.Text("production"))), []byte(apptest.List())
	of := func(id string, list ...install.Right) install.ProgramRights {
		return install.ProgramRights{BundleID: id, List: append([]install.Right{}, list...)}
	}
	for what, c := range map[string]struct {
		files map[string][]byte
		want  install.Rights
	}{
		"no file":              {nil, install.Rights{Programs: []install.ProgramRights{}}},
		"an empty foreign one": {map[string][]byte{"nothing-to-do-with-the-app": none}, install.Rights{Programs: []install.ProgramRights{}}},
		"names that are none":  {map[string][]byte{"Demo": []byte(apptest.List("a right with spaces", "<true/>"))}, install.Rights{Programs: []install.ProgramRights{}}},
		"only that of the app": {map[string][]byte{"Demo": push}, install.Rights{Programs: []install.ProgramRights{of("org.example.demo", install.Right{Name: "aps-environment"})}}},
		"each has its own": {map[string][]byte{"Demo": push, "org.example.demo.widget": none},
			install.Rights{Known: true, Programs: []install.ProgramRights{of("org.example.demo", install.Right{Name: "aps-environment"}), of("org.example.demo.widget")}}},
	} {
		results := map[string][]byte{"Demo.xcarchive.zip": apptest.Archive("My Demo", "org.example.demo", "1.0", widget)}
		for name, content := range c.files {
			results[name+".entitlements"] = content
		}
		l := p.linkAnswer("key-of-ada", p.build("key-of-ada", results), "")
		if !reflect.DeepEqual(l.Rights, c.want) {
			t.Errorf("%s: the maker reads %+v, want %+v", what, l.Rights, c.want)
		}
		var got install.Rights
		raw := p.wants(what, 200, "", "GET", "/v1/installs/current/rights", p.redeem(l.reference(t)).Key, "")
		if err := json.Unmarshal(raw, &got); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: the iPhone reads %s, %v", what, raw, err)
		}
	}
}

// names is a list with n rights, each with a name of so many letters.
func names(n, letters, first int) []byte {
	var all []string
	for i := range n {
		all = append(all, fmt.Sprintf("r%0*d", letters-1, first+i), "<true/>")
	}
	return []byte(apptest.List(all...))
}

func TestInstalls_TooManyRights(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	for what, c := range map[string]struct {
		files map[string][]byte
		few   bool
	}{
		"as many as there may be":   {map[string][]byte{"Demo": names(250, 100, 0), "Other": names(250, 100, 250)}, true},
		"one more, in all together": {map[string][]byte{"Demo": names(250, 100, 0), "Other": names(251, 100, 250)}, false},
		"long names":                {map[string][]byte{"Demo": names(330, 199, 0)}, false},
		"long files":                {map[string][]byte{"Demo": names(1, 9, 0), "Other": make([]byte, 600<<10), "More": make([]byte, 600<<10)}, false},
	} {
		results := demoApp("org.example.demo", "1.0")
		for name, content := range c.files {
			results[name+".entitlements"] = content
		}
		path := linksOf(p.build("key-of-ada", results))
		if c.few {
			p.wants(what, 201, "", "POST", path, "key-of-ada", "")
			continue
		}
		for range 2 {
			if raw := p.wants(what, 422, "package_too_many_rights", "POST", path, "key-of-ada", ""); !strings.Contains(string(raw), ".entitlements") {
				t.Errorf("%s: %s", what, raw)
			}
		}
	}
}

// The list of rights comes from a build and is long. A look at a link, its use and a download
// need no account, and none of them may read it: here it is not even there.
func TestInstalls_OnlyWhoShowsTheRightsReadsThem(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	results := demoApp("org.example.demo", "1.0")
	results["Demo.entitlements"] = names(400, 60, 0)
	ref := p.link("key-of-ada", p.build("key-of-ada", results))
	if _, err := p.pool.Exec(context.Background(), `ALTER TABLE build_gateway_install_files RENAME rights TO rights_away`); err != nil {
		t.Fatal(err)
	}
	p.wants("look", 200, "", "POST", look, "", refBody(ref))
	key := p.redeem(ref).Key
	p.wants("the file", 200, "", "GET", app, key, "")
	p.wants("the rights", 500, "internal_error", "GET", "/v1/installs/current/rights", key, "")
	// The rest of the row has nothing that a build can make long.
	if n := p.count(`build_gateway_install_files f WHERE length((to_jsonb(f) - 'rights_away')::text) > 2000`); n != 0 {
		t.Error("there is something else that is long")
	}
}

// --- room -------------------------------------------------------------------------

func TestInstalls_Room(t *testing.T) {
	p := newPhones(t, install.Limits{CustomerBytes: 5 << 20}, nil)
	first, second := p.build("key-of-ada", appWith("org.example.one", "1.0", 2)), p.build("key-of-ada", appWith("org.example.two", "1.0", 2))
	p.link("key-of-ada", first)
	p.link("key-of-ada", first) // the same file
	// That it is for a simulator is seen while it is packed, and its room is kept by then.
	simulator := map[string][]byte{"Demo.xcarchive.zip": apptest.Archive("Big", "org.example.simulator", "1.0", map[string][]byte{
		"film": randomBytes(2 << 20), "Demo": apptest.Program(apptest.ARM64, apptest.Command(0x32, 7, 0x00110000, 0x001a0000, 0))})}
	p.wants("one that is refused gives its room back", 422, "package_for_simulator", "POST", linksOf(p.build("key-of-ada", simulator)), "key-of-ada", "")
	p.wants("a second app", 201, "", "POST", linksOf(second), "key-of-ada", "")
	third := linksOf(p.build("key-of-ada", appWith("org.example.three", "1.0", 2)))
	for range 5 { // no try takes room itself
		raw := p.wants("a third one", 413, "too_much_stored", "POST", third, "key-of-ada", "")
		if !strings.Contains(string(raw), first) || !strings.Contains(string(raw), second) || !strings.Contains(string(raw), "Big 1.0") {
			t.Errorf("it does not say what takes the room: %s", raw)
		}
	}
	p.wants("a small one", 201, "", "POST", linksOf(p.build("key-of-ada", demoApp("org.example.demo", "1.0"))), "key-of-ada", "")
	p.link("key-of-bob", p.build("key-of-bob", appWith("org.example.one", "1.0", 2)))
	p.later(25 * time.Hour)
	p.sweep()
	p.wants("when the links have expired", 201, "", "POST", third, "key-of-ada", "")

	// The files for iPhones count for the builds as well. ada's builds have returned four apps of
	// 2 MB and a small one; beside them lie bob's, and the file made of the third one.
	u, err := store.NewPostgres(p.pool, nil).Usage(context.Background(), "ada")
	if err != nil || u.Customer < 8<<20 || u.Customer > 9<<20 || u.All < u.Customer+4<<20 {
		t.Errorf("usage %+v, %v", u, err)
	}
}

// With a store of 100 MB each maker has 2 MB for sure, and all together have 30 MB more.
func TestInstalls_NobodyTakesTheRoomOfAnother(t *testing.T) {
	p := newPhones(t, install.Limits{StoredBytes: 100 << 20}, nil)
	for i := range 4 {
		p.link("key-of-ada", p.build("key-of-ada", appWith(fmt.Sprintf("org.example.a%d", i), "1.0", 7)))
	}
	large := appWith("org.example.large", "1.0", 8)
	p.wants("ada, more than all have together", 507, "store_full", "POST", linksOf(p.build("key-of-ada", large)), "key-of-ada", "")
	p.wants("bob, a large one", 507, "store_full", "POST", linksOf(p.build("key-of-bob", large)), "key-of-bob", "")
	p.wants("bob, a small one", 201, "", "POST", linksOf(p.build("key-of-bob", appWith("org.example.b", "1.0", 1))), "key-of-bob", "")
	p.wants("ada, another version of the same size", 201, "", "POST", linksOf(p.build("key-of-ada", appWith("org.example.a1", "2.0", 7))), "key-of-ada", "")

	// The results of builds have taken all the rest.
	if _, err := p.pool.Exec(context.Background(), `UPDATE build_gateway_files SET bytes = 200 << 20 WHERE key = (SELECT min(key) FROM build_gateway_files)`); err != nil {
		t.Fatal(err)
	}
	p.wants("bob, a new version of his small one", 201, "", "POST", linksOf(p.build("key-of-bob", appWith("org.example.b", "2.0", 1))), "key-of-bob", "")
	p.wants("bob, a second one above his part", 507, "store_full", "POST", linksOf(p.build("key-of-bob", appWith("org.example.c", "1.0", 1))), "key-of-bob", "")
}

func TestInstalls_ANewVersion(t *testing.T) {
	p := newPhones(t, install.Limits{CustomerBytes: 11 << 19}, nil) // 5.5 MB
	files := func(when string, want int) {
		t.Helper()
		if n := len(p.files.Keys("installs/")); n != want {
			t.Errorf("%s: %d files, want %d", when, n, want)
		}
	}
	one := p.redeem(p.link("key-of-ada", p.build("key-of-ada", appWith("org.example.one", "1.0", 2))))
	two := p.redeem(p.link("key-of-ada", p.build("key-of-ada", appWith("org.example.two", "1.0", 2))))
	files("two apps", 2)
	p.later(100 * 24 * time.Hour)

	// It takes the place of the one before it: 6 MB are there, and 4 MB count.
	next := p.link("key-of-ada", p.build("key-of-ada", appWith("org.example.One", "2.0", 2)))
	p.sweep()
	files("a new version beside the one on the iPhone", 3)
	p.wants("the old one goes on until then", 200, "", "GET", app, one.Key, "")
	// Only what is more than before counts: 3 MB of one and 2 MB of the other are 5 MB.
	last := p.link("key-of-ada", p.build("key-of-ada", appWith("org.example.one", "3.0", 3)))
	files("one more, and nobody has used the link before it", 3)
	for _, path := range []string{look, use} {
		p.wants("the link before it", 410, "link_replaced", "POST", path, "", refBody(next))
	}
	p.wants("much larger", 413, "too_much_stored", "POST", linksOf(p.build("key-of-ada", appWith("org.example.one", "4.0", 4))), "key-of-ada", "")
	p.wants("the link still works", 200, "", "POST", look, "", refBody(last))
	broken := demoApp("org.example.one", "5.0")
	broken["Demo.xcarchive.zip"] = apptest.Archive("Big", "org.example.one", "5.0", map[string][]byte{"_CodeSignature/CodeResources": []byte("x")})
	p.wants("one that no iPhone takes", 422, "package_already_signed", "POST", linksOf(p.build("key-of-ada", broken)), "key-of-ada", "")

	p.redeem(last)
	p.wants("the version before", 410, "replaced", "GET", app, one.Key, "")
	p.wants("the other app", 200, "", "GET", app, two.Key, "")
	p.later(2 * time.Hour)
	p.sweep()
	files("when the new one is on the iPhone", 2)

	// The same app of another maker is another app.
	bobs := p.link("key-of-bob", p.build("key-of-bob", demoApp("org.example.one", "9.0")))
	p.link("key-of-ada", p.build("key-of-ada", appWith("org.example.one", "6.0", 2)))
	p.redeem(bobs)
}

// --- taking something back ----------------------------------------------------------

func (p *phones) states(key, build string) (all []string) {
	p.Helper()
	var got struct {
		Links []struct {
			ID, State string
			UsedAt    *time.Time `json:"used_at"`
		}
	}
	if err := json.Unmarshal(p.wants("the links", 200, "", "GET", linksOf(build), key, ""), &got); err != nil {
		p.Fatal(err)
	}
	for _, l := range got.Links {
		all = append(all, l.State)
	}
	return all
}

func TestInstalls_WithdrawALink(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build, other := p.build("key-of-ada", demoApp("org.example.demo", "1.0")), p.build("key-of-ada", demoApp("org.example.other", "1.0"))
	var ls []linkBody
	for range 4 {
		ls = append(ls, p.linkAnswer("key-of-ada", build, ""))
		p.later(time.Second)
	}
	used, back, good := ls[0], ls[1], ls[2]
	in := p.redeem(used.reference(t))
	path := func(build, id string) string { return linksOf(build) + "/" + id }

	for what, c := range map[string][2]string{"somebody else": {path(build, back.ID), "key-of-bob"}, "of another build": {path(other, back.ID), "key-of-ada"},
		"no such link": {path(build, strings.Repeat("0", 32)), "key-of-ada"}, "no such build": {path(strings.Repeat("0", 32), back.ID), "key-of-ada"}} {
		p.wants(what, 404, "link_unknown", "DELETE", c[0], c[1], "")
	}
	p.wants("without a key", 401, "missing_api_key", "DELETE", path(build, back.ID), "", "")
	for range 2 { // the second time it changes nothing
		p.wants("a link", 204, "", "DELETE", path(build, back.ID), "key-of-ada", "")
		for _, way := range []string{look, use} {
			p.wants("a withdrawn link", 410, "link_withdrawn", "POST", way, "", refBody(back.reference(t)))
		}
	}
	p.wants("the installation goes on", 200, "", "GET", app, in.Key, "")
	p.wants("the installation", 204, "", "DELETE", path(build, used.ID), "key-of-ada", "")
	for _, way := range []string{app, "/v1/installs/current/rights"} {
		p.wants("a withdrawn installation", 410, "withdrawn", "GET", way, in.Key, "")
	}
	p.wants("its link stays used", 410, "link_used", "POST", use, "", refBody(used.reference(t)))
	next := p.redeem(good.reference(t)) // the others are not touched
	p.wants("a link that ended is not used by taking it back", 204, "", "DELETE", path(build, used.ID), "key-of-ada", "")
	p.wants("the new installation", 200, "", "GET", app, next.Key, "")
	if got, want := p.states("key-of-ada", build), []string{"open", "installed", "withdrawn", "withdrawn"}; !reflect.DeepEqual(got, want) {
		t.Errorf("states %v, want %v", got, want)
	}
	last := p.redeem(p.link("key-of-ada", build))
	p.later(install.LinkLife)
	if got, want := p.states("key-of-ada", build), []string{"installed", "expired", "replaced", "withdrawn", "withdrawn"}; !reflect.DeepEqual(got, want) {
		t.Errorf("a day later: states %v, want %v", got, want)
	}
	p.wants("the links of others", 404, "not_found", "GET", linksOf(build), "key-of-bob", "")

	// By its link the maker can end an installation as long as it goes on, also after years.
	for range 5 {
		p.later(300 * 24 * time.Hour)
		p.wants("a sign of life", 200, "", "GET", app, last.Key, "")
		p.sweep()
	}
	if got := p.states("key-of-ada", build); !reflect.DeepEqual(got, []string{"installed"}) {
		t.Errorf("after years: %v", got)
	}
}

func TestInstalls_WithdrawTheFile(t *testing.T) {
	p := newPhones(t, install.Limits{CustomerBytes: 5 << 20}, nil)
	full, other := p.build("key-of-ada", appWith("org.example.one", "1.0", 4)), p.build("key-of-ada", appWith("org.example.two", "1.0", 4))
	in, open := p.redeem(p.link("key-of-ada", full)), p.link("key-of-ada", full)
	p.wants("a result that never had a link", 204, "", "DELETE", linksOf(other)+"?file=Demo.xcarchive.zip", "key-of-ada", "")
	p.wants("no room", 413, "too_much_stored", "POST", linksOf(other), "key-of-ada", "")
	p.wants("somebody else", 404, "not_found", "DELETE", linksOf(full), "key-of-bob", "")
	for query, why := range map[string]string{
		"?file=Other.ipa": "unknown_result", "?file=demo.xcarchive.zip": "unknown_result", "?file=Demo.xcarchive": "unknown_result",
		"?flie=Demo.xcarchive.zip": "invalid_query", "?file=": "invalid_query", "?file": "invalid_query", "?file=Demo.xcarchive.zip&x=1": "invalid_query",
		"?file=Demo.xcarchive.zip&file=Other.ipa": "invalid_query", "?file=%zz": "invalid_query", "?file=Demo.xcarchive.zip&%zz": "invalid_query",
	} {
		raw := p.wants("a slip: "+query, 400, why, "DELETE", linksOf(full)+query, "key-of-ada", "")
		if !strings.Contains(string(raw), "nothing was taken back") {
			t.Errorf("%s: it does not say that nothing has happened: %s", query, raw)
		}
	}
	p.wants("nothing has changed", 200, "", "GET", app, in.Key, "")
	p.wants("nor for the link", 200, "", "POST", look, "", refBody(open))
	for range 2 {
		p.wants("the file", 204, "", "DELETE", linksOf(full), "key-of-ada", "")
	}
	if keys := p.files.Keys("installs/"); len(keys) != 0 {
		t.Errorf("it is still there: %v", keys)
	}
	p.wants("the iPhone that has the app", 410, "withdrawn", "GET", app, in.Key, "")
	p.wants("a link to it", 410, "link_withdrawn", "POST", use, "", refBody(open))
	p.wants("the room is free at once", 201, "", "POST", linksOf(other), "key-of-ada", "")
	p.wants("take that back too", 204, "", "DELETE", linksOf(other)+"?file=Demo.xcarchive.zip", "key-of-ada", "")
	p.wants("a new link makes it anew", 201, "", "POST", linksOf(full), "key-of-ada", "")

	// The store does not answer. The maker has withdrawn it all the same, and the sweep goes on.
	p.files.Fail(errors.New("the store is away"))
	p.wants("without the store", 204, "", "DELETE", linksOf(full), "key-of-ada", "")
	p.wants("the same once more", 204, "", "DELETE", linksOf(full), "key-of-ada", "")
	p.files.Fail(nil)
	p.wants("its room, until it is deleted", 413, "too_much_stored", "POST", linksOf(other), "key-of-ada", "")
	p.sweep()
	if keys := p.files.Keys("installs/"); len(keys) != 0 {
		t.Errorf("the sweep has left %v", keys)
	}

	// The build has no results any more, and what was made of one of them is still here.
	p.wants("one more", 201, "", "POST", linksOf(other), "key-of-ada", "")
	p.exec(`UPDATE build_gateway_builds SET job = job - 'artifacts'`)
	p.wants("a slip", 400, "unknown_result", "DELETE", linksOf(other)+"?file=Other.ipa", "key-of-ada", "")
	for range 2 {
		p.wants("without the results", 204, "", "DELETE", linksOf(other)+"?file=Demo.xcarchive.zip", "key-of-ada", "")
	}
	if n := len(p.files.Keys("installs/")); n != 0 {
		t.Errorf("%d files are left", n)
	}
}

// The file is ready, and goes in the moment before the link for it is stored. The maker hears
// why.
func TestInstalls_GoneBeforeTheLink(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	for how, want := range map[string]error{"refusal_code = 'withdrawn'": install.ErrWithdrawn, "refusal_code = 'replaced'": install.ErrFileReplaced, "refusal_code = ''": install.ErrMaking} {
		p.link("key-of-ada", build)
		ctx := context.Background()
		tx, err := p.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM build_gateway_makers FOR UPDATE`); err != nil { // whoever stores a link needs it
			t.Fatal(err)
		}
		answer := make(chan error, 1)
		go func() { _, err := p.installs[0].NewLink(ctx, "ada", build, "", 5*time.Second); answer <- err }()
		p.soon("the link waits", func() bool {
			return p.count("pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()") > 0
		})
		if _, err := tx.Exec(ctx, `UPDATE `+filesTable+` SET state = 'gone', `+how+` WHERE state = 'ready'`); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-answer; !errors.Is(err, want) {
			t.Errorf("%s: %v", how, err)
		}
	}
}

// The maker takes a link back while somebody uses it. Whoever comes first: at the end neither
// the link nor an installation from it is of any use.
func TestInstalls_WithdrawWhileItIsUsed(t *testing.T) {
	p := newPhones(t, install.Limits{DailyLinks: 1000}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	used := 0
	for i := range 60 {
		l := p.linkAnswer("key-of-ada", build, "")
		path := linksOf(build) + "/" + l.ID
		if i%2 == 0 {
			path = linksOf(build)
		}
		var both sync.WaitGroup
		start := make(chan struct{})
		var in installed
		both.Go(func() {
			<-start
			status, _, raw, _ := p.ask(0, "POST", use, "", refBody(l.reference(t)))
			if _ = json.Unmarshal(raw, &in); status != 201 && status != 410 {
				t.Errorf("use: %d %s", status, raw)
			}
		})
		both.Go(func() {
			<-start
			if status, _, raw, _ := p.ask(1, "DELETE", path, "key-of-ada", ""); status != 204 {
				t.Errorf("withdraw: %d %s", status, raw)
			}
		})
		close(start)
		both.Wait()
		if in.Key != "" {
			used++
			p.wants("the key", 410, "withdrawn", "GET", app, in.Key, "")
		}
		if n := p.count(activeOwn); n != 0 {
			t.Fatalf("%d installations go on", n)
		}
	}
	t.Logf("%d of 60 came first", used)
}

// The same at the end of the 24 hours: the link was used in time, its installation is not there
// yet, and whoever takes it back finds a link that has expired.
func TestInstalls_WithdrawAtTheLastMoment(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	l := p.linkAnswer("key-of-ada", build, "")
	p.later(install.LinkLife)
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE build_gateway_install_links SET redeemed_at = created_at WHERE id = $1`, l.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		status, _, _, _ := p.ask(0, "DELETE", linksOf(build)+"/"+l.ID, "key-of-ada", "")
		done <- status
	}()
	select {
	case status := <-done:
		t.Fatalf("it does not wait for who uses the link: %d", status)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO build_gateway_installations (key_hash, kind, maker_id, bundle_id, file_id, link_id, created_at, last_seen_at)
SELECT 'a key', kind, maker_id, 'org.example.demo', file_id, id, created_at, created_at FROM build_gateway_install_links WHERE id = $1`, l.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if status := <-done; status != 204 {
		t.Errorf("withdraw: %d", status)
	}
	if n := p.count(activeOwn); n != 0 {
		t.Error("the installation goes on")
	}
}

// --- what is not our fault, and what nobody may keep -----------------------------------

func TestInstalls_NoErrorForWhatACustomerDid(t *testing.T) {
	var log syncBuffer
	p := newPhones(t, install.Limits{CustomerBytes: 1 << 20}, slog.New(slog.NewJSONHandler(&log, nil)))
	behind := demoApp("org.example.demo", "1.0")["Demo.xcarchive.zip"]
	for at := range behind { // the place of the first file, in the list at the end
		if string(behind[at:min(at+4, len(behind))]) == "PK\x01\x02" {
			binary.LittleEndian.PutUint32(behind[at+42:], uint32(len(behind)+1000))
			break
		}
	}
	long := "org." + strings.Repeat("example.", 700) + "demo"
	inside := apptest.Archive("Demo", "org.example.demo", "1.0", map[string][]byte{
		"PlugIns/W.appex/Info.plist": []byte(apptest.List("CFBundleIdentifier", apptest.Text("org.example.demo."+long), "CFBundleExecutable", apptest.Text("W"))),
		"PlugIns/W.appex/W":          apptest.Program(apptest.ARM64, apptest.ForPhone)})
	for what, c := range map[string]struct {
		results map[string][]byte
		status  int
		reason  string
		body    string
	}{
		"a list that points behind the end": {map[string][]byte{"x.bin": behind}, 422, "package_ambiguous", `{"file":"x.bin"}`},
		"a long identifier":                 {demoApp(long, "1.0"), 422, "package_not_an_app", ""},
		"a long identifier inside":          {map[string][]byte{"x.ipa": inside}, 422, "package_not_an_app", ""},
		"no room":                           {appWith("org.example.large", "1.0", 2), 413, "too_much_stored", ""},
		"the longest identifier":            {demoApp("org."+strings.Repeat("a", 151), "1.0"), 201, "", ""},
	} {
		path := linksOf(p.build("key-of-ada", c.results))
		for range 2 {
			raw := p.wants(what, c.status, c.reason, "POST", path, "key-of-ada", c.body)
			if c.status == 201 {
				var l linkBody
				_ = json.Unmarshal(raw, &l)
				p.redeem(l.reference(t))
			}
		}
	}
	if s := log.String(); strings.Contains(s, `"level":"ERROR"`) || !strings.Contains(s, "cannot be installed on an iPhone") {
		t.Errorf("the log: %s", s)
	}

	// This one is ours: the store has another file than the Mac delivered.
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	key := p.files.Keys("builds/" + build + "/results/")[0]
	was := demoApp("org.example.demo", "1.0")["Demo.xcarchive.zip"]
	was[len(was)/2] ^= 1
	if err := p.files.Put(context.Background(), key, "", strings.NewReader(string(was))); err != nil {
		t.Fatal(err)
	}
	p.wants("another file in the store", 422, "package_damaged", "POST", linksOf(build), "key-of-ada", "")
	if !strings.Contains(log.String(), `"level":"ERROR"`) {
		t.Error("nobody of us hears of it")
	}
}

// Every answer below the paths of this module, also when no route or no key fits.
func TestInstalls_NoCacheKeepsAnything(t *testing.T) {
	p := newPhones(t, install.Limits{}, nil)
	build := p.build("key-of-ada", demoApp("org.example.demo", "1.0"))
	front := "/internal/v1/workspaces/ada/builds/" + build + "/install-links"
	paths := []string{linksOf(build), linksOf(build) + "/x", front, front + "/x", look, use, app, "/v1/installs/current/rights", current, events, current + "/", "/v1/installs/", "/v1/install-links"}
	seen := map[int]int{}
	for _, path := range paths {
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD"} {
			for _, key := range []string{"", "a-wrong-key", "key-of-ada", serviceToken} {
				status, _, _, h := p.ask(0, method, path, key, "")
				if seen[status]++; h.Get("Cache-Control") != "no-store" {
					t.Errorf("%s %s with %q: %d, Cache-Control %q", method, path, key, status, h.Get("Cache-Control"))
				}
			}
		}
	}
	for _, status := range []int{401, 404, 405} {
		if seen[status] == 0 {
			t.Errorf("no answer was a %d: %v", status, seen)
		}
	}
}

// Whoever hangs up is no error of ours.
func TestInstalls_AClientGoesAway(t *testing.T) {
	var log syncBuffer
	p := newPhones(t, install.Limits{}, slog.New(slog.NewJSONHandler(&log, nil)))
	ref := p.link("key-of-ada", p.build("key-of-ada", demoApp("org.example.demo", "1.0")))
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE build_gateway_install_links IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	req, err := http.NewRequestWithContext(short, "POST", p.pods[0].URL+look, strings.NewReader(refBody(ref)))
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := http.DefaultClient.Do(req); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("an answer: %d", resp.StatusCode)
	}
	if err := tx.Rollback(ctx); err != nil { // the question goes on without its caller
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(log.String(), "a client went away"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("nothing about it: %s", log.String())
		}
	}
	time.Sleep(50 * time.Millisecond)
	if s := log.String(); strings.Contains(s, "request failed") {
		t.Errorf("an error as well: %s", s)
	}
}

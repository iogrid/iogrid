//go:build integration

package phones

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// ordered is the word for its size that a Mac gets with an opening.
func (e *env) ordered(d *demos.Started) string {
	e.t.Helper()
	env, _ := e.sent(d)
	return env["DEMO_SIZE"]
}

func (e *env) sized(size demos.Size) *Phone { e.t.Helper(); return e.of(builds.PlatformAndroid, size) }

func (e *env) of(platform string, size demos.Size) *Phone {
	e.t.Helper()
	p, err := e.pod().Make(bg, ours, NewPhone{Platform: platform, User: "somebody", Size: size})
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// Each word of the contract goes with the order. Whoever says nothing gets the usual one.
func TestSizes_FromTheChoiceToTheOrder(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/contracts/demo-v1/sizes.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract map[string][]struct{ Size demos.Size }
	if err := json.Unmarshal(raw, &contract); err != nil || len(contract) != len(demos.Sizes) {
		t.Fatalf("%v: %+v", err, contract)
	}
	e := newEnv(t)
	e.places = 10
	base := e.serve(e.pod())
	for platform, sizes := range contract {
		if len(sizes) != len(demos.Sizes[platform]) {
			t.Fatalf("the contract has %+v for %s", sizes, platform)
		}
		for i, c := range sizes {
			if demos.Sizes[platform][i] != c.Size {
				t.Errorf("the contract has %s in place %d for %s", c.Size, i, platform)
			}
			p := e.of(platform, c.Size)
			if p.Size != c.Size || e.get(p).Size != c.Size {
				t.Errorf("%s %s: made as %q, and now it is %q", platform, c.Size, p.Size, e.get(p).Size)
			}
			if word := e.ordered(e.opened(p, base, Choice{}).demo); word != string(c.Size) {
				t.Errorf("%s %s: the order says %q", platform, c.Size, word)
			}
			if now := e.get(p); now.Opening == nil || now.Opening.Size != c.Size {
				t.Errorf("%s %s: open as %+v", platform, c.Size, now.Opening)
			}
		}
		if p := e.of(platform, ""); p.Size != demos.Normal {
			t.Errorf("%s: without a word it is %q", platform, p.Size)
		}
	}
}

// Another size is for the next opening. The one that is open keeps its own, and says so.
func TestSizes_ChangedLater(t *testing.T) {
	e := newEnv(t)
	e.resizeKept = true // changing the size of a phone that stays is on once the Mac trial has passed
	base := e.serve(e.pod())
	p := e.sized(demos.Small)
	m := e.opened(p, base, Choice{})
	now, err := e.pod().Change(bg, ours, p.ID, "", demos.Tablet)
	if err != nil || now.Size != demos.Tablet || now.Name != p.Name || now.Opening == nil || now.Opening.Size != demos.Small {
		t.Fatalf("%v: %+v", err, now)
	}
	m.save(1, "what was done last").must(t, "save", 200, "")
	e.pause(p)
	m.done(1, "").must(t, "done", 204, "")
	m.gone()
	if word := e.ordered(e.opened(p, base, Choice{}).demo); word != "tablet" {
		t.Errorf("the next opening: %q", word)
	}
	if now, err := e.pod().Change(bg, ours, p.ID, "Emma", ""); err != nil || now.Name != "Emma" || now.Size != demos.Tablet {
		t.Errorf("another name alone: %v, %+v", err, now)
	}
	if now, err := e.pod().Change(bg, ours, p.ID, "Otto", demos.Large); err != nil || now.Name != "Otto" || now.Size != demos.Large {
		t.Errorf("both: %v, %+v", err, now)
	}
}

// The size of a phone that stays is withheld until the Mac trial: a kept phone keeps its size, while a name alone and the
// same size still go through, and a temporary phone, which has no kept home screen to reshape, still changes.
func TestSizes_KeptResizeWithheld(t *testing.T) {
	e := newEnv(t) // e.resizeKept stays false: the trial has not passed
	kept := e.sized(demos.Small)
	if _, err := e.pod().Change(bg, ours, kept.ID, "", demos.Large); !errors.Is(err, ErrResizeKept) {
		t.Errorf("a kept phone to another size: %v", err)
	}
	if now := e.get(kept); now.Size != demos.Small {
		t.Errorf("after the refusal it is %q", now.Size)
	}
	if now, err := e.pod().Change(bg, ours, kept.ID, "", demos.Small); err != nil || now.Size != demos.Small {
		t.Errorf("the same size is no change: %v, %+v", err, now)
	}
	if now, err := e.pod().Change(bg, ours, kept.ID, "Emma", ""); err != nil || now.Name != "Emma" || now.Size != demos.Small {
		t.Errorf("a name alone: %v, %+v", err, now)
	}
	tmp, err := e.pod().Make(bg, ours, NewPhone{Platform: builds.PlatformAndroid, User: "somebody", Size: demos.Small, Temporary: true})
	if err != nil {
		t.Fatal(err)
	}
	if now, err := e.pod().Change(bg, ours, tmp.ID, "", demos.Large); err != nil || now.Size != demos.Large {
		t.Errorf("a temporary phone still changes: %v, %+v", err, now)
	}
}

// What was there before there were sizes stays as large as it was, also what a pod of the release before makes during the roll-out.
func TestSizes_FromBefore(t *testing.T) {
	e := newEnv(t)
	p := e.sized(demos.Large)
	e.sql(`ALTER TABLE build_gateway_phones DROP COLUMN size`)
	e.sql(`ALTER TABLE build_gateway_demo_links DROP COLUMN size`)
	e.sql(`ALTER TABLE build_gateway_demos DROP COLUMN size`)
	for range 2 { // a second pod starts, too
		if err := e.demos().EnsureSchema(bg); err != nil {
			t.Fatal(err)
		}
		if err := e.pod().EnsureSchema(bg); err != nil {
			t.Fatal(err)
		}
	}
	if now := e.get(p); now.Size != demos.Small {
		t.Errorf("it is %q", now.Size)
	}
	if word := e.ordered(e.opened(p, e.serve(e.pod()), Choice{}).demo); word != "small" {
		t.Errorf("it opens as %q", word)
	}
}

// An iPhone from before it had a choice is normal, whatever its row says: small, as every row did, or nothing, as the last release wrote. So is the
// one that a pod of that release opens or makes during the roll-out. Whoever chooses small after that gets the small one.
func TestSizes_IPhonesFromBefore(t *testing.T) {
	e := newEnv(t)
	e.resizeKept = true // this test changes the size of a phone that stays, which is on once the Mac trial has passed
	e.places = 5
	base := e.serve(e.pod())
	first, second := e.of(builds.PlatformIOS, demos.Tablet), e.of(builds.PlatformIOS, demos.Tablet)
	e.sql(`ALTER TABLE build_gateway_phones DROP COLUMN sized`)
	e.sql(`ALTER TABLE build_gateway_demos DROP COLUMN sized`)
	e.sql(`UPDATE build_gateway_phones SET size = CASE id WHEN '` + first.ID + `' THEN 'small' ELSE '' END`)
	for range 2 { // a second pod starts, too
		if err := e.demos().EnsureSchema(bg); err != nil {
			t.Fatal(err)
		}
		if err := e.pod().EnsureSchema(bg); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []*Phone{first, second} {
		if now := e.get(p); now.Size != demos.Normal {
			t.Errorf("it is %q", now.Size)
		}
	}
	m := e.opened(first, base, Choice{})
	if word := e.ordered(m.demo); word != "normal" {
		t.Errorf("it opens as %q", word)
	}
	e.sql(`UPDATE build_gateway_demos SET size = 'small', sized = FALSE`) // as the release before writes it
	if now := e.get(first); now.Opening == nil || now.Opening.Size != demos.Normal {
		t.Errorf("opened by the release before it is %+v", now.Opening)
	}
	if now, err := e.pod().Change(bg, ours, second.ID, "Emma", ""); err != nil || now.Size != demos.Normal {
		t.Errorf("another name alone: %v, %+v", err, now)
	}
	if now, err := e.pod().Change(bg, ours, second.ID, "", demos.Small); err != nil || now.Size != demos.Small || e.get(second).Size != demos.Small {
		t.Errorf("small by choice: %v, %+v", err, now)
	}
	if word := e.ordered(e.opened(second, base, Choice{}).demo); word != "small" {
		t.Errorf("small by choice opens as %q", word)
	}
}

func TestSizes_OfALink(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	app := e.built(builds.PlatformAndroid, ours)
	for said, want := range map[demos.Size]demos.Size{"": demos.Normal, demos.Tablet: demos.Tablet} {
		l, err := e.pod().MakeLink(bg, ours, NewLink{BuildID: app, User: "somebody", Size: said})
		if err != nil {
			t.Fatal(err)
		}
		_, reference, _ := strings.Cut(l.URL, "#")
		d := e.visit(reference)
		e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
		e.round(d)
		if word := e.ordered(d); word != string(want) || l.Size != want {
			t.Errorf("said %q: the link is %q, and its phone %q", said, l.Size, word)
		}
	}
}

// Nothing is taken silently for something else, and an iPhone behind a link has no choice.
func TestSizes_Refused(t *testing.T) {
	e := newEnv(t)
	iphone, android := e.of(builds.PlatformIOS, demos.Small), e.sized(demos.Large)
	if l, err := e.pod().MakeLink(bg, ours, NewLink{BuildID: e.built(builds.PlatformIOS, ours), User: "u"}); err != nil || l.Size != "" {
		t.Errorf("a link to an app for an iPhone: %v, %+v", err, l)
	}
	for what, c := range map[string]struct {
		does func() error
		want error
	}{
		"another word": {func() error {
			_, err := e.pod().Make(bg, ours, NewPhone{Platform: builds.PlatformAndroid, User: "u", Size: "watch"})
			return err
		}, demos.ErrSize},
		"an iPhone": {func() error {
			_, err := e.pod().Make(bg, ours, NewPhone{Platform: builds.PlatformIOS, User: "u", Size: "ipad"})
			return err
		}, demos.ErrSize},
		"an iPhone later": {func() error { _, err := e.pod().Change(bg, ours, iphone.ID, "", "ipad"); return err }, demos.ErrSize},
		"a link to an app for an iPhone": {func() error {
			_, err := e.pod().MakeLink(bg, ours, NewLink{BuildID: e.built(builds.PlatformIOS, ours), User: "u", Size: demos.Large})
			return err
		}, demos.ErrOneSize},
		"another word later": {func() error { _, err := e.pod().Change(bg, ours, android.ID, "Emma", "watch"); return err }, demos.ErrSize},
		"the phone of others": {func() error {
			_, err := e.pod().Change(bg, theirs, android.ID, "", demos.Small)
			return err
		}, ErrNoPhone},
		"a link": {func() error {
			_, err := e.pod().MakeLink(bg, ours, NewLink{BuildID: e.built(builds.PlatformAndroid, ours), User: "u", Size: "watch"})
			return err
		}, demos.ErrSize},
	} {
		if err := c.does(); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", what, err, c.want)
		}
	}
	if now := e.get(android); now.Size != demos.Large || now.Name == "Emma" {
		t.Errorf("after it: %+v", now)
	}
	if n := one[int](e, `SELECT count(*)::int FROM build_gateway_phones`); n != 2 {
		t.Errorf("%d phones", n)
	}
}

// A program and the website read which sizes there are, and say one of them.
func TestSizes_HTTP(t *testing.T) {
	e := newEnv(t)
	_, first, _, _ := e.programs()
	if all := first.call("GET", "/v1/phones", "").body; !strings.Contains(all, `"sizes":{"android":["small","normal","large","tablet"],"ios":["small","normal","large","tablet"]}`) {
		t.Errorf("the list: %s", all)
	}
	if p := first.make(`{"platform":"android","size":"tablet"}`); p.Size != demos.Tablet {
		t.Errorf("made %+v", p)
	}
	first.call("POST", "/v1/phones", `{"platform":"android","size":"watch"}`).must(t, "another word", 400, "wrong_size")
	first.call("POST", "/v1/phones", `{"platform":"ios","size":"ipad"}`).must(t, "a model of an iPhone", 400, "wrong_size")
}

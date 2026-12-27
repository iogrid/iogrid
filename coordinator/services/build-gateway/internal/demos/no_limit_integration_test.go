//go:build integration

package demos

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
)

// A phone runs until its owner ends it. Its times move back past everything that once ended one:
// 2 minutes without a touch, 10 minutes, the two hours of its order, a day, the 7 days of its
// link, the 90 days after which demos are deleted, a year. All the time nobody is on the page.
func TestPhone_NoLimit(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	d := e.start(reference)
	epoch := e.running(d)
	for _, more := range []time.Duration{3 * time.Minute, 8 * time.Minute, 2 * time.Hour, 22 * time.Hour, 7 * 24 * time.Hour, 90 * 24 * time.Hour, 366 * 24 * time.Hour} {
		e.ago(d.ID, more)
		e.sql(`UPDATE build_gateway_demo_links SET created_at = created_at - $1::interval`, more)
		// The pod that has the line to the phone says so every 10 s, and nobody is on the page.
		a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
		e.round()
		if a.State.State != Running || a.IdleSeconds != builds.NoTimeLimit || a.RunSeconds != builds.NoTimeLimit || a.State.Away != 0 {
			t.Fatalf("%s later: %+v", more, a)
		}
		if st := e.state(d); st.State != Running || st.Away != 0 {
			t.Fatalf("%s later: %+v", more, st)
		}
	}
	if len(e.macs.Cancels()) != 0 {
		t.Fatal("its order was cancelled")
	}
	// Its place is taken, however old it is.
	e.limits.OpenPerSpace, e.limits.Open = 1, 1
	_, another := e.link(maker)
	_, err := e.pod().Start(bg, another)
	refused(t, "a second one", err, ErrWorkspace)
	_, foreign := e.link(other)
	_, err = e.pod().Start(bg, foreign)
	refused(t, "too many in all", err, ErrBusy)

	// Its owner sees it, and nobody else does.
	phones, err := e.pod().Phones(bg, maker)
	if err != nil || len(phones) != 1 {
		t.Fatalf("%v, %v", phones, err)
	}
	if p := phones[0]; p.ID != d.ID || p.LinkID != l.ID || p.BuildID != l.BuildID || p.App != "Shop" || p.Platform != builds.PlatformIOS || p.State != Running ||
		p.PictureAt == nil || time.Since(*p.PictureAt) < 400*24*time.Hour {
		t.Errorf("%+v", p)
	}
	if theirs, err := e.pod().Phones(bg, other); err != nil || len(theirs) != 0 {
		t.Errorf("another workspace sees %v, %v", theirs, err)
	}
	refused(t, "ended by another workspace", e.pod().EndPhone(bg, other, d.ID), ErrNoDemo)
	refused(t, "one that is not there", e.pod().EndPhone(bg, maker, strings.Repeat("0", 32)), ErrNoDemo)
	if e.state(d).State != Running {
		t.Fatal("somebody else has ended it")
	}
	e.off = true // it can be ended all the same
	for range 2 {
		if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	e.ended(d, EndedByMaker)
	e.round()
	if c := e.macs.Cancels(); len(c) != 1 || c[0] != e.order(d.ID) {
		t.Errorf("cancelled: %v", c)
	}
	if phones, err := e.pod().Phones(bg, maker); err != nil || len(phones) != 0 {
		t.Errorf("still there: %v, %v", phones, err)
	}
}

// Whoever makes a link may set what it allows, and only that is in force.
func TestLink_OwnLimits(t *testing.T) {
	e := newEnv(t)
	app := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator")).ID
	last := time.Now().Add(400 * 24 * time.Hour).Truncate(time.Second)
	l, err := e.pod().CreateLink(bg, by(maker, "maker"), app, "", "", OwnLimits{IdleSeconds: 90, Starts: 2, ExpiresAt: &last})
	if err != nil {
		t.Fatal(err)
	}
	if *l.IdleSeconds != 90 || *l.StartsLeft != 2 || !l.ExpiresAt.Equal(last) {
		t.Errorf("%+v", l)
	}
	_, reference, _ := strings.Cut(l.URL, "#")
	d := e.start(reference)
	epoch := e.running(d)
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true}); a.IdleSeconds != 90 || a.RunSeconds != builds.NoTimeLimit {
		t.Errorf("%+v", a)
	}
	b, err := e.builds.Get(bg, maker, app)
	if err != nil {
		t.Fatal(err)
	}
	if v := e.builds.Views(bg, b)[0]; v.ExpiresAt == nil || !v.ExpiresAt.Equal(last) {
		t.Errorf("the app is kept until %v, want %v", v.ExpiresAt, last)
	}
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, End: Idle}); a.State.Reason != Idle {
		t.Errorf("%+v", a)
	}
	for e.round(); e.order(d.ID) != "" && !one[bool](e, `SELECT order_done FROM build_gateway_demos WHERE id = $1`, d.ID); e.round() {
		e.mac(e.order(d.ID), builds.StatusCancelled)
	}
	d = e.start(reference)
	if err := e.pod().EndPhone(bg, maker, d.ID); err != nil {
		t.Fatal(err)
	}
	links, err := e.pod().Links(bg, maker, app)
	if err != nil || len(links) != 1 || *links[0].IdleSeconds != 90 || !links[0].ExpiresAt.Equal(last) {
		t.Fatalf("%+v, %v", links, err)
	}
	if left := *links[0].StartsLeft; left != 0 {
		t.Errorf("%d starts left", left)
	}
	_, err = e.pod().Start(bg, reference)
	refused(t, "a third start of two", err, ErrLinkUsedUp)

	// Each limit stands alone, and the others are not there.
	for name, own := range map[string]OwnLimits{"idle": {IdleSeconds: maxIdle}, "starts": {Starts: maxStarts}, "the last day": {ExpiresAt: &last}, "none": {}} {
		l, err := e.pod().CreateLink(bg, by(maker, "maker"), app, "", "", own)
		if err != nil {
			t.Fatal(err)
		}
		if (l.IdleSeconds != nil) != (name == "idle") || (l.StartsLeft != nil) != (name == "starts") || (l.ExpiresAt != nil) != (name == "the last day") {
			t.Errorf("%s: %+v", name, l)
		}
	}
	past, never := time.Now().Add(-time.Second), builds.KeepForGood
	for name, own := range map[string]OwnLimits{"59 seconds": {IdleSeconds: minIdle - 1}, "-1 seconds": {IdleSeconds: -1}, "more than a week": {IdleSeconds: maxIdle + 1},
		"-1 starts": {Starts: -1}, "too many starts": {Starts: maxStarts + 1}, "a day that is over": {ExpiresAt: &past}, "the year 9999": {ExpiresAt: &never}} {
		_, err := e.pod().CreateLink(bg, by(maker, "maker"), app, "", "", own)
		refused(t, name, err, errOwnLimits)
	}
}

// The maker of a link gives it other limits while a phone of it runs, and takes them back.
func TestLink_OtherLimits(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	kept := func() *time.Time {
		t.Helper()
		b, err := e.builds.Get(bg, maker, l.BuildID)
		if err != nil {
			t.Fatal(err)
		}
		return b.KeepUntil
	}
	d := e.start(reference)
	epoch := e.running(d)
	renewed := func() int {
		t.Helper()
		a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
		if a.State.State != Running {
			t.Fatalf("%+v", a)
		}
		return a.IdleSeconds
	}
	if idle := renewed(); idle != builds.NoTimeLimit {
		t.Fatalf("ends without a touch after %d seconds, and nobody has said so", idle)
	}
	last := time.Now().Add(48 * time.Hour).Truncate(time.Second)
	for range 2 { // the answer can be lost
		n, err := e.pod().SetLimits(bg, maker, l.BuildID, l.ID, OwnLimits{IdleSeconds: 900, Starts: 1, ExpiresAt: &last})
		if err != nil || *n.IdleSeconds != 900 || *n.StartsLeft != 1 || !n.ExpiresAt.Equal(last) || n.App != l.App || n.URL != "" {
			t.Fatalf("%+v, %v", n, err)
		}
	}
	if idle := renewed(); idle != 900 {
		t.Errorf("the phone that runs ends after %d seconds without a touch, want 900", idle)
	}
	if at := kept(); at == nil || !at.Equal(last) {
		t.Errorf("the app is kept until %v, want %v", at, last)
	}
	n, err := e.pod().SetLimits(bg, maker, l.BuildID, l.ID, OwnLimits{})
	if err != nil || n.IdleSeconds != nil || n.StartsLeft != nil || n.ExpiresAt != nil {
		t.Errorf("%+v, %v", n, err)
	}
	if idle := renewed(); idle != builds.NoTimeLimit {
		t.Errorf("still ends after %d seconds without a touch", idle)
	}
	if at := kept(); at == nil || !at.Equal(builds.KeepForGood) {
		t.Errorf("the app is kept until %v", at)
	}

	_, err = e.pod().SetLimits(bg, maker, l.BuildID, l.ID, OwnLimits{IdleSeconds: minIdle - 1})
	refused(t, "59 seconds", err, errOwnLimits)
	_, err = e.pod().SetLimits(bg, other, l.BuildID, l.ID, OwnLimits{IdleSeconds: 900})
	refused(t, "the link of somebody else", err, ErrNoLink)
	if idle := renewed(); idle != builds.NoTimeLimit {
		t.Errorf("a refused call has set %d seconds", idle)
	}
	e.sql(`UPDATE build_gateway_demo_links SET expires_at = now() - interval '1 second'`)
	_, err = e.pod().SetLimits(bg, maker, l.BuildID, l.ID, OwnLimits{})
	refused(t, "a link whose last day is over", err, ErrNoLink)
	e.sql(`UPDATE build_gateway_demo_links SET expires_at = $1`, builds.KeepForGood)
	if err := e.pod().EndLink(bg, maker, l.BuildID, l.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.pod().SetLimits(bg, maker, l.BuildID, l.ID, OwnLimits{})
	refused(t, "a link that has ended", err, ErrNoLink)
}

// What the link of the release before had, it keeps: its maker was told so. Its phone has no
// limit all the same.
func TestLink_OfTheReleaseBefore(t *testing.T) {
	e := newEnv(t)
	l, reference := e.link(maker)
	e.sql(`UPDATE build_gateway_demo_links SET expires_at = created_at + interval '7 days', starts_left = 20, idle_seconds = NULL`)
	links, err := e.pod().Links(bg, maker, l.BuildID)
	if err != nil || len(links) != 1 || *links[0].StartsLeft != 20 || !links[0].ExpiresAt.Equal(l.CreatedAt.Add(7*24*time.Hour)) || links[0].IdleSeconds != nil {
		t.Fatalf("%+v, %v", links, err)
	}
	d := e.start(reference)
	epoch := e.running(d)
	e.sql(`UPDATE build_gateway_demo_links SET expires_at = now() - interval '1 day'`)
	e.ago(d.ID, 6*24*time.Hour)
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
	e.round()
	if st := e.state(d); st.State != Running {
		t.Errorf("the last day is that of the link, not of its phone: %+v", st)
	}
	_, err = e.pod().Start(bg, reference)
	refused(t, "a start after the last day", err, ErrLinkExpired)
}

// A link without a last day keeps its app, and one that ended by itself lets go of it after a week.
func TestLink_LetsGoOfItsApp(t *testing.T) {
	e := newEnv(t)
	l, _ := e.link(maker)
	until := func() *time.Time {
		t.Helper()
		if err := e.pod().letGo(bg); err != nil {
			t.Fatal(err)
		}
		b, err := e.builds.Get(bg, maker, l.BuildID)
		if err != nil {
			t.Fatal(err)
		}
		return b.KeepUntil
	}
	if at := until(); at == nil || !at.Equal(builds.KeepForGood) {
		t.Errorf("kept until %v", at)
	}
	e.sql(`UPDATE build_gateway_demo_links SET ended_at = now(), ended_why = 'start_failed'`)
	if at := until(); at == nil || time.Until(*at) < 167*time.Hour || time.Until(*at) > 168*time.Hour {
		t.Errorf("a link that has just ended keeps it until %v", at)
	}
	e.sql(`UPDATE build_gateway_demo_links SET ended_at = now() - interval '8 days'`)
	if at := until(); at != nil && at.After(time.Now()) {
		t.Errorf("a week later it is kept until %v", at)
	}
	// Its build is gone since: nothing is left to do.
	e.sql(`DELETE FROM build_gateway_builds`)
	if err := e.pod().letGo(bg); err != nil && !errors.Is(err, builds.ErrNoSuchFile) {
		t.Error(err)
	}
}

// From the order on the phone starts and runs without anybody on the page: he who closed it
// before the first picture finds it running when he opens it again.
func TestPhone_StartsWithAClosedPage(t *testing.T) {
	e := newEnv(t)
	_, reference := e.link(maker)
	d := e.start(reference)
	e.hold(d.ID, HoldRequest{Relay: "a:1", As: AsViewer, KeySHA256: hexHash(d.ViewerKey)}) // then he closed it
	e.round()
	e.ago(d.ID, 14*time.Minute)
	e.round()
	if st := e.state(d); st.State != Waiting || st.Away != 0 {
		t.Fatalf("%+v", st)
	}
	epoch := e.running(d)
	e.ago(d.ID, time.Hour)
	e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, Device: true, Picture: true})
	e.round()
	if st := e.state(d); st.State != Running {
		t.Fatalf("%+v", st)
	}
	// He is back.
	if a := e.hold(d.ID, HoldRequest{Relay: "a:1", Epoch: epoch, As: AsViewer, KeySHA256: hexHash(d.ViewerKey)}); a.State.State != Running {
		t.Errorf("%+v", a)
	}
}

func sameTime(got any, want string) bool {
	text, _ := got.(string)
	a, err := time.Parse(time.RFC3339Nano, text)
	b, _ := time.Parse(time.RFC3339, want)
	return err == nil && a.Equal(b)
}

func TestHTTP_Phones(t *testing.T) {
	e := newEnv(t)
	h := e.api()
	b := e.built(maker, "Shop.app.zip", appZip("iPhoneSimulator"))
	links := "/v1/builds/" + b.ID + "/demo-links"
	if code, no, _ := (call{"POST", links, `{"idle_seconds":5}`, bearer("key-of-maker")}).to(h); code != 400 || no["error"] != "wrong_limit" {
		t.Errorf("%d %v", code, no)
	}
	code, link, _ := call{"POST", links, `{"idle_seconds":600,"starts":3,"expires_at":"2099-01-02T03:04:05Z"}`, bearer("key-of-maker")}.to(h)
	if code != 201 || link["idle_seconds"] != 600.0 || link["starts_left"] != 3.0 || !sameTime(link["expires_at"], "2099-01-02T03:04:05Z") {
		t.Fatalf("%d %v", code, link)
	}
	_, reference, _ := strings.Cut(link["url"].(string), "#")
	d := e.start(reference)
	mine, foreign := bearer("key-of-maker"), bearer("key-of-other")
	one := links + "/" + link["id"].(string)
	for name, c := range map[string]struct {
		body   string
		header map[string]string
		want   int
	}{
		"other limits without a key":              {`{}`, nil, 401},
		"other limits with somebody else's key":   {`{}`, foreign, 404},
		"other limits without a body":             {``, mine, 400},
		"other limits with a word nobody knows":   {`{"idle":900}`, mine, 400},
		"other limits, one of them out of bounds": {`{"idle_seconds":5}`, mine, 400},
	} {
		if code, no, _ := (call{"PUT", one, c.body, c.header}).to(h); code != c.want {
			t.Errorf("%s: %d %v, want %d", name, code, no, c.want)
		}
	}
	if code, l, _ := (call{"PUT", one, `{"idle_seconds":900}`, mine}).to(h); code != 200 || l["idle_seconds"] != 900.0 || l["starts_left"] != nil || l["expires_at"] != nil || l["url"] != nil {
		t.Errorf("%d %v", code, l)
	}
	if code, _, _ := (call{"GET", "/v1/demos", "", nil}).to(h); code != 401 {
		t.Errorf("the list without a key: %d", code)
	}
	if code, all, _ := (call{"GET", "/v1/demos", "", foreign}).to(h); code != 200 || len(all["demos"].([]any)) != 0 {
		t.Errorf("the list of somebody else: %d %v", code, all)
	}
	code, all, _ := call{"GET", "/v1/demos", "", mine}.to(h)
	if code != 200 || len(all["demos"].([]any)) != 1 || strings.Contains(mustJSON(all), d.ViewerKey) {
		t.Fatalf("%d %v", code, all)
	}
	if p := all["demos"].([]any)[0].(map[string]any); p["id"] != d.ID || p["state"] != "waiting" || p["app"] != "Shop" || p["platform"] != "ios" || p["picture_at"] != nil {
		t.Errorf("%v", p)
	}
	for name, c := range map[string]struct {
		header map[string]string
		id     string
		want   int
	}{"without a key": {nil, d.ID, 401}, "with the key of somebody else": {foreign, d.ID, 404}, "no such phone": {mine, "x", 404},
		"an id with a zero in it": {mine, "%00", 404}, "an id that is no text": {mine, "%ff", 404}} {
		if code, _, _ := (call{"DELETE", "/v1/demos/" + c.id, "", c.header}).to(h); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	for range 2 {
		if code, _, _ := (call{"DELETE", "/v1/demos/" + d.ID, "", mine}).to(h); code != 204 {
			t.Errorf("%d", code)
		}
	}
	e.ended(d, EndedByMaker)
}

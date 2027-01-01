package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

const admin = "88888888-8888-4888-8888-888888888888"

// releasedHere: 0.1.8 and 0.1.9 are there, 0.1.10 is not, and of the rest nobody knows.
func releasedHere(_ context.Context, version string) (bool, error) {
	switch version {
	case "0.1.8", "0.1.9":
		return true, nil
	case "0.1.10":
		return false, nil
	}
	return false, errors.New("the releases are away")
}

func TestOrderFor(t *testing.T) {
	mac := func(version string) store.Program {
		return store.Program{ProviderID: "mac", Platform: store.PlatformMacOS, Word: store.ProgramWord{Version: version}}
	}
	order := func(version, way string, share int, machines ...string) store.ProgramOrder {
		out := store.ProgramOrder{Version: version, Way: way, Share: share, Machines: machines}
		if way == store.WayMust {
			out.Due = new(time.Now())
		}
		return out
	}
	linux := mac("0.1.7")
	linux.Platform = store.PlatformLinux
	everywhere := order("0.1.8", store.WayOffer, 100)
	everywhere.EverySystem = true
	always := mac("0.1.7")
	always.Always = true
	all := func(o ...store.ProgramOrder) []store.ProgramOrder { return o }
	for name, c := range map[string]struct {
		orders []store.ProgramOrder // the newest first
		of     store.Program
		want   string
	}{
		"nothing is ordered":     {nil, mac("0.1.7"), ""},
		"for all":                {all(order("0.1.8", "offer", 100)), mac("0.1.7"), "0.1.8 offer"},
		"it has it":              {all(order("0.1.8", "must", 100)), mac("0.1.8"), ""},
		"it has a trial of it":   {all(order("0.1.8", "must", 100)), mac("0.1.8-rc1"), ""},
		"it has a newer one":     {all(order("0.1.8", "must", 100)), mac("0.1.9"), ""},
		"it says no version":     {all(order("0.1.8", "must", 100)), mac(""), "0.1.8 must"},
		"it says nonsense":       {all(order("0.1.8", "must", 100)), mac("99"), "0.1.8 must"},
		"it is named":            {all(order("0.1.8", "self", 0, "other", "mac")), mac("0.1.7"), "0.1.8 self"},
		"another is named":       {all(order("0.1.8", "self", 0, "other")), mac("0.1.7"), ""},
		"taken back":             {all(order("0.1.8", "offer", 0), order("0.1.8", "offer", 100)), mac("0.1.7"), ""},
		"one way taken back":     {all(order("0.1.8", "self", 0), order("0.1.8", "self", 100), order("0.1.8", "offer", 100)), mac("0.1.7"), "0.1.8 offer"},
		"the higher one":         {all(order("0.1.8", "offer", 100), order("0.1.9", "offer", 100)), mac("0.1.7"), "0.1.9 offer"},
		"the stronger one first": {all(order("0.1.9", "offer", 100), order("0.1.8", "must", 100)), mac("0.1.7"), "0.1.8 must"},
		"a repaired one, to who must have the one before": {all(order("0.1.9", "self", 100), order("0.1.8", "must", 100)), mac("0.1.7"), "0.1.9 must"},
		"an older one does not hold it back":              {all(order("0.1.8", "must", 100), order("0.1.9", "self", 100)), mac("0.1.7"), "0.1.9 must"},
		"it does not reach this one":                      {all(order("0.1.9", "self", 0, "other"), order("0.1.8", "must", 100)), mac("0.1.7"), "0.1.8 must"},
		"what comes before what is offered":               {all(order("0.1.9", "offer", 100), order("0.1.8", "self", 100)), mac("0.1.7"), "0.1.8 self"},
		"its owner wants each one":                        {all(order("0.1.9", "offer", 100), order("0.1.8", "self", 100)), always, "0.1.9 offer"},
		"then the other":                                  {all(order("0.1.9", "offer", 100), order("0.1.8", "must", 100)), mac("0.1.8"), "0.1.9 offer"},
		"Linux waits for its own yes":                     {all(order("0.1.8", "offer", 100)), linux, ""},
		"for every system":                                {all(everywhere), linux, "0.1.8 offer"},
		"a named one, whatever it is":                     {all(order("0.1.8", "offer", 0, "mac")), linux, "0.1.8 offer"},
		"a share that does not reach it":                  {all(order("0.1.8", "offer", place("mac"))), mac("0.1.7"), ""},
		"the smallest that does reach it":                 {all(order("0.1.8", "offer", place("mac")+1)), mac("0.1.7"), "0.1.8 offer"},
	} {
		got := ""
		if o := orderFor(c.orders, c.of, time.Now()); o != nil {
			got = o.Version + " " + o.Way
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// A tenth is about a tenth.
	reached := 0
	for i := range 10_000 {
		if place(strconv.Itoa(i)) < 10 {
			reached++
		}
	}
	if reached < 850 || reached > 1150 {
		t.Errorf("10 of 100 are %d of 10,000 machines", reached)
	}
}

func TestMustHaveAVersion(t *testing.T) {
	now := time.Now()
	order := func(way string, due time.Duration, atOnce bool) *store.ProgramOrder {
		at := now.Add(due)
		return &store.ProgramOrder{At: now.Add(-24 * time.Hour), Version: "0.1.8", Way: way, Due: &at, Now: atOnce}
	}
	late := order("must", -time.Hour, true)
	late.At = now.Add(-9 * time.Minute)
	for name, c := range map[string]struct {
		order *store.ProgramOrder
		must  string
		cut   bool
	}{
		"nothing":            {nil, "", false},
		"by itself":          {order("self", -time.Hour, false), "", false},
		"not due yet":        {order("must", time.Minute, true), "", false},
		"due":                {order("must", -24*time.Hour, false), "0.1.8", false},
		"at once, it ends":   {order("must", -time.Minute, true), "0.1.8", false},
		"at once, it stands": {order("must", -11*time.Minute, true), "0.1.8", true},
		// Nobody has heard of it before we said so.
		"ordered for an hour ago": {late, "0.1.8", false},
	} {
		if must, cut := refused(c.order, now); must != c.must || cut != c.cut {
			t.Errorf("%s: %q %v, want %q %v", name, must, cut, c.must, c.cut)
		}
	}
}

// A machine that must have several versions gets the highest one, in the time of the one that is
// due first, or that ends what runs there by now.
func TestTheTimeOfWhatMustBeStands(t *testing.T) {
	now := time.Now()
	order := func(version, way string, due time.Duration, atOnce bool) store.ProgramOrder {
		return store.ProgramOrder{At: now.Add(-24 * time.Hour), Version: version, Way: way, Share: 100, Due: new(now.Add(due)), Now: atOnce}
	}
	p := store.Program{ProviderID: "mac", Platform: store.PlatformMacOS, Word: store.ProgramWord{Version: "0.1.7"}}
	for name, c := range map[string]struct {
		orders []store.ProgramOrder
		must   string
		cut    bool
	}{
		"a repaired one comes by itself": {[]store.ProgramOrder{order("0.1.9", "self", 0, false), order("0.1.8", "must", -time.Hour, true)}, "0.1.9", true},
		"the next one is not due yet":    {[]store.ProgramOrder{order("0.1.9", "must", time.Hour, true), order("0.1.8", "must", -time.Hour, false)}, "0.1.9", false},
		"the older one ends what runs":   {[]store.ProgramOrder{order("0.1.9", "must", -2*time.Hour, false), order("0.1.8", "must", -time.Hour, true)}, "0.1.9", true},
		"none of them is due":            {[]store.ProgramOrder{order("0.1.9", "must", 2*time.Hour, false), order("0.1.8", "must", time.Hour, true)}, "", false},
	} {
		if must, cut := refused(orderFor(c.orders, p, now), now); must != c.must || cut != c.cut {
			t.Errorf("%s: %q %v, want %q %v", name, must, cut, c.must, c.cut)
		}
	}
}

// A version goes to a Mac by name, then to a few of 100, then to all. Whoever wants it otherwise
// has to insist, and that stays in the log.
func TestFirstOneThenAFewThenAll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, st := context.Background(), store.NewInMemory()
		var ids []string
		for i := byte(0); len(ids) < 5; i++ {
			id := uuid.NewSHA1(uuid.Nil, []byte{i}).String()
			if len(ids) == 0 && place(id) >= firstShare {
				continue // the first one is in every share
			}
			ids = append(ids, id)
			if err := st.CreateProvider(ctx, &store.Provider{ID: id, OwnerUserID: admin, HostInfo: store.HostInfo{Platform: store.PlatformMacOS}}); err != nil {
				t.Fatal(err)
			}
		}
		// Each of them says once more which version it has.
		say := func(versions ...string) {
			t.Helper()
			for i, version := range versions {
				if _, err := st.ProgramSays(ctx, ids[i], store.ProgramWord{Version: version, Can: true, State: "current"}); err != nil {
					t.Fatal(err)
				}
			}
		}
		say("0.1.7", "0.1.7", "0.1.7", "0.1.7", "0.1.7")
		order := func(way string, share int, insist bool, machines ...string) error {
			in := store.ProgramOrder{By: admin, Reason: "the plan", What: "New.", Version: "0.1.8", Way: way, Share: share, Machines: machines, Insist: insist}
			if way == store.WayMust {
				in.Due = new(time.Now().Add(-time.Hour))
				in.Now = true
			}
			_, err := OrderProgram(ctx, st, releasedHere, in)
			return err
		}
		taken := func(err error) {
			t.Helper()
			if err != nil {
				t.Errorf("not taken: %v", err)
			}
		}
		doubted := func(err error, words ...string) {
			t.Helper()
			no := NoOrder{}
			if !errors.As(err, &no) || no.Code != "insist" || no.Status != http.StatusConflict {
				t.Errorf("not doubted: %v", err)
				return
			}
			for _, w := range words {
				if !strings.Contains(no.Why, w) {
					t.Errorf("%q does not say %q", no.Why, w)
				}
			}
		}
		const never, few = "no Mac has run 0.1.8", "no Mac of a small share has run 0.1.8 for 15 minutes yet: give it to up to 10 of 100 Macs first, which are "
		for _, way := range []string{store.WayOffer, store.WaySelf, store.WayMust} {
			doubted(order(way, 1, false), never)
			doubted(order(way, 100, false), never, few)
		}
		taken(order(store.WaySelf, 0, false, ids[0]))
		say("0.1.8")
		time.Sleep(tried - time.Minute)
		say("0.1.8")
		doubted(order(store.WaySelf, 10, false, ids[0]), never) // it may go back yet
		time.Sleep(time.Minute)
		taken(order(store.WaySelf, 10, false, ids[0]))
		doubted(order(store.WayMust, 100, false), few)
		time.Sleep(tried)
		doubted(order(store.WayMust, 100, false), never) // nobody has heard of that Mac since
		say("0.1.8")
		taken(order(store.WayMust, 100, false))

		// For one Mac: the others would not have to have it any more.
		doubted(order(store.WayMust, 0, false, ids[1]), "takes the place of the order for 0.1.8, must", "100 of 100 Macs", "3 machines")
		if log, _ := st.ProgramOrders(ctx); len(log) != 3 || log[0].Insist {
			t.Errorf("the log: %+v", log)
		}
		taken(order(store.WayMust, 0, true, ids[1]))
		// Who insists where nothing is against it, is not noted. And what is stopped is stopped.
		taken(order(store.WayMust, 0, true, ids[1], ids[2]))
		taken(order(store.WayMust, 0, false))
		log, _ := st.ProgramOrders(ctx)
		if len(log) != 6 || log[0].Insist || log[1].Insist || !log[2].Insist {
			t.Errorf("the log: %+v", log)
		}
	})
}

// How a version did counts, and not only for how long it has been there.
func TestABadVersionGoesNoFurther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		say := func(st store.Store, id, version, state, wanted string) {
			t.Helper()
			if _, err := st.ProgramSays(ctx, id, store.ProgramWord{Version: version, Can: true, State: state, Wanted: wanted}); err != nil {
				t.Fatal(err)
			}
		}
		order := func(st store.Store, way string, share int, machines ...string) error {
			in := store.ProgramOrder{By: admin, Reason: "it loses the network", Version: "0.1.8", Way: way, Share: share, Machines: machines}
			if !off(in) {
				in.What = "New."
			}
			_, err := OrderProgram(ctx, st, releasedHere, in)
			return err
		}
		says := func(err error, words string) {
			t.Helper()
			if no := (NoOrder{}); words == "" && err != nil || words != "" && (!errors.As(err, &no) || no.Code != "insist" || !strings.Contains(no.Why, words)) {
				t.Errorf("%v, want %q", err, words)
			}
		}
		// 0.1.8 has run on ids[0] and has had its share of ten for 15 minutes. few are the Macs of it.
		var few []string
		share := func(state, version string) (st store.Store, ids []string) {
			t.Helper()
			st, few = store.NewInMemory(), nil
			for i := range 60 {
				id := uuid.NewSHA1(uuid.Nil, []byte{byte(i + 1)}).String()
				if ids = append(ids, id); place(id) < firstShare {
					few = append(few, id)
				}
				if err := st.CreateProvider(ctx, &store.Provider{ID: id, OwnerUserID: admin, HostInfo: store.HostInfo{Platform: store.PlatformMacOS}}); err != nil {
					t.Fatal(err)
				}
				say(st, id, "0.1.7", "current", "")
			}
			says(order(st, "self", 0, ids[0]), "")
			say(st, ids[0], "0.1.8", "current", "")
			time.Sleep(tried)
			say(st, ids[0], "0.1.8", "current", "")
			says(order(st, "self", 10), "")
			for _, id := range few {
				say(st, id, version, state, "0.1.8")
			}
			time.Sleep(tried)
			say(st, ids[0], "0.1.8", "current", "")
			return st, ids
		}
		world := func() (store.Store, []string) {
			t.Helper()
			st, ids := share("current", "0.1.8")
			say(st, few[0], "0.1.8", "current", "0.1.8")
			return st, ids
		}

		st, ids := world()
		say(st, ids[1], "0.1.7", "failed", "0.1.8")
		says(order(st, "self", 100), "it has failed on 1 Macs, 0 have said nothing since they began to install it, and it runs on 2")
		says(order(st, "offer", 0, ids[1]), "") // to look at it there

		st, ids = world()
		says(order(st, "self", 0), "")
		time.Sleep(24 * time.Hour)
		say(st, ids[0], "0.1.8", "current", "")
		says(order(st, "self", 10), "because: it loses the network")
		says(order(st, "self", 0, ids[1]), "")
		time.Sleep(tried)
		say(st, ids[0], "0.1.8", "current", "")
		says(order(st, "self", 100), "because: it loses the network") // a trial by name is no share

		// The Macs of the share have not got it yet, or began with it and never spoke again.
		if place(ids[0]) < firstShare || len(few) < 2 {
			t.Fatal("the machines are no example")
		}
		st, _ = share("fetching", "0.1.7")
		says(order(st, "self", 100), fmt.Sprintf("which are %d of ours", len(few)))
		st, _ = share("installing", "0.1.7")
		silent := fmt.Sprintf("%d have said nothing since they began to install it, and it runs on 1", len(few))
		says(order(st, "self", 100), silent)
		says(order(st, "self", 9), silent)

		// Many by name are a share, whatever it is called.
		st, ids = world()
		says(order(st, "offer", 0, ids...), "")
		st = store.NewInMemory()
		for _, id := range ids {
			if err := st.CreateProvider(ctx, &store.Provider{ID: id, OwnerUserID: admin, HostInfo: store.HostInfo{Platform: store.PlatformMacOS}}); err != nil {
				t.Fatal(err)
			}
		}
		says(order(st, "self", 0, ids[:byName]...), "")
		says(order(st, "offer", 0, ids[:byName+1]...), "no Mac has run 0.1.8")
		says(order(st, "offer", 0, ids...), "no Mac of a small share has run 0.1.8")
	})
}

// blind is a store that cannot read the machines.
type blind struct{ store.Store }

func (blind) Programs(context.Context, string) ([]store.Program, error) {
	return nil, errors.New("the machines cannot be read")
}

func TestAStopIsNeverRefused(t *testing.T) {
	ctx, st := context.Background(), store.NewInMemory()
	stop := store.ProgramOrder{By: admin, Reason: "it is bad", Version: "0.1.8", Way: store.WaySelf}
	if _, err := OrderProgram(ctx, blind{st}, releasedHere, stop); err != nil {
		t.Errorf("while the machines cannot be read: %v", err)
	}
	if log, _ := st.ProgramOrders(ctx); len(log) != 1 {
		t.Errorf("the log: %+v", log)
	}
}

// From the offer to a Mac that has to have the version, over the calls of everybody who takes part.
func TestAVersionComesToAMac(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	id, cred := pair(t, base, st, "mac")
	other, otherCred := pair(t, base, st, "other")
	for _, it := range []string{id, other} {
		p, err := st.GetProvider(context.Background(), it)
		if err != nil {
			t.Fatal(err)
		}
		p.HostInfo.Platform = store.PlatformMacOS
		if err := put(context.Background(), st, p); err != nil {
			t.Fatal(err)
		}
	}
	read := func(when string, code int, body string, want int) map[string]any {
		t.Helper()
		var out map[string]any
		if err := json.Unmarshal([]byte(body), &out); code != want || err != nil && body != "" {
			t.Fatalf("%s: %d %s, want %d", when, code, body, want)
		}
		return out
	}
	says := func(id, cred, body string, want int) map[string]any {
		t.Helper()
		code, answer := call(t, http.MethodPost, base+"/api/v1/providers/"+id+"/program", cred, body)
		return read("the program says "+body, code, answer, want)
	}
	orders := func(body string, want int) map[string]any {
		t.Helper()
		code, answer := call(t, http.MethodPost, base+"/internal/v1/programs/orders", svcToken, `{"by":"`+admin+`","reason":"the plan",`+body+`}`)
		return read("order "+body, code, answer, want)
	}
	wants := func(by, body string, want int) {
		t.Helper()
		code, answer := call(t, http.MethodPost, base+"/internal/v1/providers/"+id+"/program", svcToken, `{"by":"`+by+`",`+body+`}`)
		read("the owner wants "+body, code, answer, want)
	}
	trust := func() map[string]any {
		t.Helper()
		code, answer := call(t, http.MethodGet, base+"/internal/v1/providers/"+id+"/build-trust", svcToken, "")
		return read("may it have orders", code, answer, http.StatusOK)
	}
	const quiet = `{"version":"0.1.7","can":true,"state":"current","customers":0,"why":"","os":"macos"}`

	// Who may say what.
	says(id, "", quiet, http.StatusUnauthorized)
	// So a Mac sees whether we are there (daemon/crates/platform-mac/src/update_host.rs).
	says("00000000-0000-0000-0000-000000000000", "", "", http.StatusUnauthorized)
	says(id, otherCred, quiet, http.StatusForbidden)
	for _, bad := range []string{`{}`, `{"version":"0.1.7","state":"dancing"}`, `{"version":"0.1.7","state":"current","asked":"the newest"}`, `[`} {
		says(id, cred, bad, http.StatusBadRequest)
	}
	for path, method := range map[string]string{
		"/internal/v1/programs": http.MethodGet, "/internal/v1/programs/orders": http.MethodPost, "/internal/v1/providers/" + id + "/program": http.MethodPost,
	} {
		if code, _ := call(t, method, base+path, cred, `{}`); code != http.StatusUnauthorized {
			t.Errorf("a program reaches %s: %d", path, code)
		}
	}
	if got := says(id, cred, quiet, http.StatusOK); got["version"] != "" || got["go"] != false {
		t.Errorf("nothing is ordered: %v", got)
	}

	// Orders that nobody can mean.
	for body, want := range map[string]int{
		`"version":"0.1.8","way":"offer","share":100`:                                              http.StatusBadRequest, // nothing for the owner
		`"version":"0.1.8","way":"push","share":100,"what":"New."`:                                 http.StatusBadRequest,
		`"version":"0.1.8","way":"offer","share":101,"what":"New."`:                                http.StatusBadRequest,
		`"version":"0.1.8-rc1","way":"offer","share":1,"what":"New."`:                              http.StatusBadRequest,
		`"version":"0.1.8","way":"must","share":100,"what":"New."`:                                 http.StatusBadRequest, // from when on?
		`"version":"0.1.8","way":"self","share":100,"what":"New.","now":true`:                      http.StatusBadRequest,
		`"version":"0.1.8","way":"self","what":"New.","machines":["` + admin + `"]`:                http.StatusBadRequest,
		`"version":"0.1.10","way":"offer","share":100,"what":"New."`:                               http.StatusConflict,
		`"version":"0.1.11","way":"offer","share":100,"what":"New."`:                               http.StatusServiceUnavailable,
		`"version":"0.1.8","way":"offer","share":100,"what":"Two` + `\n` + `lines"`:                http.StatusBadRequest,
		`"version":"0.1.8","way":"offer","share":100,"what":"` + strings.Repeat("long ", 70) + `"`: http.StatusBadRequest,
		`"version":"0.1.8","way":"must","share":100,"what":"New.","due":"tomorrow"`:                http.StatusBadRequest,
	} {
		orders(body, want)
	}
	if list, _ := st.ProgramOrders(context.Background()); len(list) != 0 {
		t.Fatalf("kept: %+v", list)
	}

	// An offer to one Mac. The other one hears nothing.
	named := `"machines":["` + strings.ToUpper(id) + `"]`
	if got := orders(`"version":"0.1.8","way":"offer","what":"Phones start faster.",`+named, http.StatusOK); got["machines"] != 1.0 {
		t.Errorf("reached: %v", got)
	}
	if got := says(other, otherCred, quiet, http.StatusOK); got["version"] != "" {
		t.Errorf("the other Mac: %v", got)
	}
	if got := says(id, cred, quiet, http.StatusOK); got["version"] != "0.1.8" || got["go"] != false || got["what"] != "Phones start faster." || got["by"] != nil {
		t.Errorf("the offer: %v", got)
	}
	wants(stranger, `"version":"0.1.8"`, http.StatusNotFound)
	wants(owner, `"version":""`, http.StatusBadRequest)
	wants(owner, `"version":"0.1.9"`, http.StatusNoContent)
	if got := says(id, cred, quiet, http.StatusOK); got["go"] != false {
		t.Errorf("he wanted another one: %v", got)
	}
	wants(owner, `"version":"0.1.8"`, http.StatusNoContent)
	if got := says(id, cred, quiet, http.StatusOK); got["go"] != true || got["asked"] != true {
		t.Errorf("he pressed the button: %v", got)
	}
	wants(owner, `"always":true`, http.StatusNoContent)
	all100 := `"version":"0.1.9","way":"offer","what":"More.","share":100`
	if got := orders(all100, http.StatusConflict); got["code"] != "insist" {
		t.Errorf("all at once: %v", got)
	}
	orders(all100+`,"insist":true`, http.StatusOK)
	if got := says(id, cred, quiet, http.StatusOK); got["version"] != "0.1.9" || got["go"] != true || got["asked"] != nil {
		t.Errorf("he wants each one, and waits for none: %v", got)
	}
	if got := says(other, otherCred, quiet, http.StatusOK); got["version"] != "0.1.9" || got["go"] != false {
		t.Errorf("the other owner decides himself: %v", got)
	}

	// From a time on it must have it.
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	orders(`"version":"0.1.9","way":"must","what":"More.","due":"`+later+`",`+named, http.StatusOK)
	if got := says(id, cred, quiet, http.StatusOK); got["go"] != true || got["by"] != later || got["now"] != false || trust()["must_have"] != nil {
		t.Errorf("before the time: %v, %v", got, trust())
	}
	before := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	orders(`"version":"0.1.9","way":"must","what":"More.","due":"`+before+`",`+named, http.StatusOK)
	if got := trust(); got["must_have"] != "0.1.9" || got["cut"] != nil {
		t.Errorf("after the time: %v", got)
	}
	orders(`"version":"0.1.9","way":"must","what":"More.","now":true,"due":"`+before+`",`+named, http.StatusOK)
	if got := says(id, cred, `{"version":"0.1.7","can":true,"state":"waiting","wanted":"0.1.9","customers":2}`, http.StatusOK); got["now"] != true || trust()["cut"] != nil {
		t.Errorf("at once: %v, %v", got, trust())
	}

	// What we see.
	view := func(query string) (machines map[string]map[string]any, all map[string]any) {
		t.Helper()
		code, answer := call(t, http.MethodGet, base+"/internal/v1/programs"+query, svcToken, "")
		all, machines = read("the view", code, answer, http.StatusOK), map[string]map[string]any{}
		for _, it := range all["machines"].([]any) {
			machine := it.(map[string]any)
			machines[machine["provider_id"].(string)] = machine
		}
		return machines, all
	}
	machines, all := view("")
	it := machines[id]
	if len(machines) != 2 || it["state"] != "waiting" || it["customers"] != 2.0 || it["refused"] != true || it["always"] != true || it["silent"] != false || it["name"] != "mac" {
		t.Errorf("the Mac: %v", it)
	}
	if wanted := it["wanted"].(map[string]any); wanted["version"] != "0.1.9" || wanted["way"] != "must" {
		t.Errorf("wanted there: %v", wanted)
	}
	if all["versions"].(map[string]any)["0.1.7"] != 2.0 || len(all["orders"].([]any)) != 3 || len(all["log"].([]any)) != 5 {
		t.Errorf("all: %v", all)
	}
	if _, his := view("?owner=" + stranger); len(his["machines"].([]any)) != 0 || his["log"] != nil {
		t.Errorf("a stranger: %v", his)
	}
	// It has it now, and works again.
	if got := says(id, cred, strings.Replace(quiet, "0.1.7", "0.1.9", 1), http.StatusOK); got["version"] != "" || trust()["must_have"] != nil {
		t.Errorf("with the new version: %v, %v", got, trust())
	}
	// Taking an order back asks nobody whether it is released.
	orders(`"version":"0.1.11","way":"offer"`, http.StatusOK)
}

func TestReleasedAt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method != http.MethodHead:
			t.Errorf("%s", r.Method)
		case r.URL.Path == "/provider-v0.1.8/iogrid.pkg":
			http.Redirect(w, r, "/file", http.StatusFound)
		case r.URL.Path == "/provider-v0.1.9/iogrid.pkg":
			http.NotFound(w, r)
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	released := ReleasedAt(srv.URL + "/provider-v")
	for version, want := range map[string]string{"0.1.8": "true <nil>", "0.1.9": "false <nil>", "0.2.0": "false the releases answered 502 Bad Gateway"} {
		there, err := released(context.Background(), version)
		got := strconv.FormatBool(there) + " <nil>"
		if err != nil {
			got = strconv.FormatBool(there) + " " + err.Error()
		}
		if got != want {
			t.Errorf("%s: %s, want %s", version, got, want)
		}
	}
	srv.Close()
	if _, err := released(context.Background(), "0.1.8"); err == nil {
		t.Error("nobody answers, and it is no error")
	}
}

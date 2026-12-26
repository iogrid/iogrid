//go:build integration

package phones

import (
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

const gbDay = credit.Amount(credittest.GBDay)

// today is the day of the database, some days on.
func (e *env) today(more int) string {
	e.t.Helper()
	return one[string](e, `SELECT ((now() AT TIME ZONE 'utc')::date + $1::int)::text`, more)
}

// saved is a phone that is paused and has data.
func (e *env) saved(base, content string) *Phone {
	e.t.Helper()
	p := e.android()
	e.closed(p, base, content)
	return p
}

// later lets the time pass after which somebody asks again.
func (e *env) later() {
	e.t.Helper()
	e.sql(`UPDATE build_gateway_phones SET stored_asked_at = stored_asked_at - interval '6 minutes'`)
}

// paid demands what the data of a phone has cost, by the day.
func (e *env) paid(p *Phone, want map[string]credit.Amount) {
	e.t.Helper()
	if got := e.credit.Stored(p.ID); !maps.Equal(got, want) {
		e.t.Errorf("the data of %s has cost %v, want %v", p.Name, got, want)
	}
}

// One day costs once: with two pods that sweep at the same time, after a restart, and also when a pod stopped before it could
// write down that it was paid.
func TestStorage_CostsOnceADay(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	base := e.serve(e.pod())
	all := []*Phone{e.saved(base, "one"), e.saved(base, "two"), e.saved(base, "three")}
	e.credit.Grant(ours, credittest.Price)
	day := map[string]credit.Amount{e.today(0): gbDay}

	sweeps := func() {
		var some sync.WaitGroup
		for range 6 {
			pod := e.pod()
			some.Go(func() {
				if err := pod.Sweep(bg); err != nil {
					t.Error(err)
				}
			})
		}
		some.Wait()
	}
	sweeps()
	if n := e.credit.Calls(credittest.Storage); n != len(all) {
		t.Errorf("%d calls for %d phones", n, len(all))
	}
	e.later()
	sweeps()
	if n := e.credit.Calls(credittest.Storage); n != len(all) {
		t.Errorf("%d calls: what is paid is asked for again", n)
	}
	e.sql(`UPDATE build_gateway_phones SET stored_on = NULL, stored_asked_at = NULL`) // no pod could write it down
	sweeps()
	if n := e.credit.Calls(credittest.Storage); n != 2*len(all) {
		t.Errorf("%d calls, want each asked for once more", n)
	}
	for _, p := range all {
		e.paid(p, day)
	}
	if got, want := e.credit.Available(ours), credit.Amount(credittest.Price)-3*gbDay; got != want {
		t.Errorf("%s GRID are left, want %s", got, want)
	}
}

// The ledger has booked it, and its answer is lost. Or it does not answer at all.
func TestStorage_WithoutAnAnswer(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.saved(base, "one")
	e.credit.Grant(ours, credittest.Price)

	e.credit.Away(true)
	if err := e.pod().Sweep(bg); err == nil {
		t.Error("nobody says that billing-svc is away")
	}
	e.paid(p, nil)
	e.credit.Lose(func(step, _ string, done bool) error {
		if step == credittest.Storage && done {
			return errors.New("EOF")
		}
		return nil
	})
	e.later()
	if err := e.pod().Sweep(bg); err == nil {
		t.Error("nobody says that the answer was lost")
	}
	e.credit.Away(false)
	calls := e.credit.Calls(credittest.Storage)
	e.sweep()
	if n := e.credit.Calls(credittest.Storage); n != calls {
		t.Error("it is asked again at once")
	}
	if e.get(p).UnpaidSince != nil {
		t.Error("the page says that the credit is not enough, and nobody knows that")
	}
	for range 3 {
		e.later()
		e.sweep()
	}
	if n := e.credit.Calls(credittest.Storage); n != calls+1 {
		t.Errorf("%d calls after the answer was lost, want 1", n-calls)
	}
	e.paid(p, map[string]credit.Amount{e.today(0): gbDay})
	if got, want := e.credit.Available(ours), credit.Amount(credittest.Price)-gbDay; got != want {
		t.Errorf("%s GRID are left, want %s", got, want)
	}
}

// A day costs what is there when it is charged: each GB that began of the present version. The next day costs again.
func TestStorage_ByTheGBAndTheDay(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.saved(base, "one")
	e.closed(p, base, "two")
	e.sql(`UPDATE build_gateway_phone_files f SET size = CASE WHEN f.version = p.version THEN (1::bigint << 30) + 1 ELSE 9::bigint << 30 END
		FROM build_gateway_phones p WHERE p.id = f.phone_id`)
	e.sql(`UPDATE build_gateway_phones SET stored_on = $1::date`, e.today(-1))
	e.sweep()
	e.paid(p, map[string]credit.Amount{e.today(0): 2 * gbDay})
	// It is larger an hour later. This day is paid.
	e.sql(`UPDATE build_gateway_phone_files SET size = 5::bigint << 30`)
	e.later()
	e.sweep()
	e.paid(p, map[string]credit.Amount{e.today(0): 2 * gbDay})
	// No pod ran for a week: those days are a gift.
	e.sql(`UPDATE build_gateway_phones SET stored_on = $1::date`, e.today(-7))
	e.later()
	e.sweep()
	e.paid(p, map[string]credit.Amount{e.today(0): 2 * gbDay})
}

// Nothing is saved: nothing is paid.
func TestStorage_OnlyWhatIsSaved(t *testing.T) {
	e := newEnv(t)
	e.places = 9
	base := e.serve(e.pod())
	e.android() // was never open
	e.make(ours, e.built(builds.PlatformAndroid, ours), NewPhone{Temporary: true})
	e.opened(e.android(), base, Choice{}) // is open and has saved nothing yet
	deleted := e.saved(base, "deleted")
	if err := e.pod().Delete(bg, ours, deleted.ID); err != nil {
		t.Fatal(err)
	}
	e.sweep()
	if n := e.credit.Calls(credittest.Storage); n != 0 {
		t.Errorf("%d calls, and nothing is saved", n)
	}
	kept := e.saved(base, "kept")
	e.free = true
	e.sweep()
	e.free, e.kept = false, []string{builds.PlatformIOS} // data of Android phones is not kept any more
	e.sweep()
	if n := e.credit.Calls(credittest.Storage); n != 0 {
		t.Errorf("%d calls, and nobody charges for data here", n)
	}
	e.kept = []string{builds.PlatformAndroid}
	if _, err := e.pod().BringBack(bg, ours, deleted.ID); err != nil {
		t.Fatal(err)
	}
	e.sweep()
	e.paid(kept, map[string]credit.Amount{e.today(0): gbDay})
	e.paid(deleted, map[string]credit.Amount{e.today(0): gbDay})
}

// Without credit nothing is deleted and no debt grows. His phones say since when it is so, and one day later all is as before.
func TestStorage_WithoutCreditNothingIsDeleted(t *testing.T) {
	for name, state := range map[string]struct{ stop, start func(*env) }{
		"no credit": {func(e *env) { e.credit.Grant(ours, gbDay-1) }, func(e *env) { e.credit.Grant(ours, gbDay) }},
		"frozen": {func(e *env) { e.credit.Grant(ours, gbDay); e.credit.Freeze(ours, true) },
			func(e *env) { e.credit.Freeze(ours, false) }},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			base := e.serve(e.pod())
			p := e.saved(base, "his photos")
			state.stop(e)
			had := e.credit.Available(ours)
			files, place := len(e.data.Keys("phones/"+p.ID+"/")), e.current(p)
			e.sweep()
			since := e.get(p).UnpaidSince
			if since == nil {
				t.Fatal("his phone does not say that the credit is not enough")
			}
			e.sql(`UPDATE build_gateway_phones SET unpaid_since = unpaid_since - interval '40 days', created_at = created_at - interval '50 days'`)
			for range 3 {
				e.later()
				e.sweep()
			}
			now := e.get(p)
			if now.State != Paused || now.UnpaidSince == nil || !now.UnpaidSince.Equal(since.Add(-40*24*time.Hour)) || e.current(p) != place {
				t.Errorf("after 40 days: %+v", now)
			}
			e.stored(p, files)
			e.paid(p, nil)
			if got := e.credit.Available(ours); got != had {
				t.Errorf("%s GRID, want still %s", got, had)
			}
			state.start(e)
			e.later()
			e.sweep()
			e.paid(p, map[string]credit.Amount{e.today(0): gbDay}) // and not for the 40 days
			if e.get(p).UnpaidSince != nil {
				t.Error("it is paid, and his phone still says it is not")
			}
			if got := e.credit.Available(ours); got != 0 {
				t.Errorf("%s GRID, want 0", got)
			}
			e.stored(p, files)
		})
	}
}

// A phone with several apps is saved as one, and one save counts, however many there were: the last one, whole and once.
func TestStorage_OncePerPhoneNotPerApp(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.added(e.added(e.android(), "cinema.apk", apkOf("Cinema", "1")), "books.apk", apkOf("Books", "1"))
	e.closed(p, base, "of three apps")
	e.closed(p, base, "of three apps, and more")
	if apps := len(e.get(p).Apps); apps != 3 {
		t.Fatalf("%d apps", apps)
	}
	e.credit.Grant(ours, credittest.Price)
	e.sweep()
	e.later()
	e.sweep()
	e.paid(p, map[string]credit.Amount{e.today(0): gbDay})
}

// The page of My phones gets each price in full, and the hold of an opening knows its phone.
func TestList_SaysThePrice(t *testing.T) {
	e := newEnv(t)
	e.places = 5
	base := e.serve(e.pod())
	kept := e.saved(base, "his photos")
	e.credit.Grant(ours, 100*credittest.Price)
	open := e.android()
	m := e.opened(open, base, Choice{})
	h := e.credit.Hold(m.order)
	if h == nil || h.PhoneID == "" || h.PhoneID != one[string](e, `SELECT phone_id FROM build_gateway_demos WHERE id = $1`, m.demo.ID) {
		t.Fatalf("the hold does not name the phone: %+v", h)
	}

	type cost struct {
		Price, Low, StoragePerDay, GBDay string
		First, FirstLeft, Minutes        int
		GB                               int64
	}
	read := func(v map[string]any) cost {
		t.Helper()
		text := func(name string) string { s, _ := v[name].(string); return s }
		number := func(name string) int { n, _ := v[name].(float64); return int(n) }
		return cost{text("price_per_minute"), text("low_price_per_minute"), text("storage_per_day"), text("gb_day"),
			number("first_minutes"), number("first_minutes_left"), number("minutes"), int64(number("storage_gb"))}
	}
	r := chi.NewRouter()
	HTTP{Service: e.pod(), Token: "the token", Callers: workload.NewReceiver(workload.BuildGateway, slog.New(slog.DiscardHandler))}.Mount(r)
	list := func() (answer struct {
		Phones   []map[string]any
		NewPhone map[string]map[string]any `json:"new_phone"`
		Together map[string]any
		Credit   map[string]any
	}) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/internal/v1/workspaces/"+ours+"/phones", nil)
		req.Header.Set("Authorization", "Bearer the token")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || w.Code != 200 {
			t.Fatalf("%d, %v", w.Code, err)
		}
		return answer
	}

	all := list()
	if len(all.Phones) != 2 || all.Credit == nil || all.Together["phones"] != 1.0 || all.Together["price_per_minute"] != "500000000" {
		t.Fatalf("%+v", all)
	}
	for _, p := range all.Phones {
		c, _ := p["cost"].(map[string]any)
		got := read(c)
		want := cost{Price: "500000000", Low: "10000000", GBDay: "100000000", StoragePerDay: "0", First: 20, FirstLeft: 20}
		if p["id"] == kept.ID {
			want.StoragePerDay, want.GB = "100000000", 1
			want.FirstLeft = 19 // the minute of the opening that saved it
		} else {
			want.FirstLeft = 19 // the one that runs
		}
		if got.Minutes < 1000 {
			t.Errorf("50 GRID are enough for %d minutes", got.Minutes)
		}
		if want.Minutes = got.Minutes; got != want {
			t.Errorf("%v: %+v, want %+v", p["name"], got, want)
		}
	}
	if fresh := read(all.NewPhone[builds.PlatformAndroid]); fresh.FirstLeft != 20 || fresh.Price != "500000000" || fresh.Low != "10000000" || fresh.Minutes < 1000 {
		t.Errorf("a new phone: %+v", fresh)
	}

	// Paused, it is saved for some time, and its order goes on so long. It is not open any more.
	e.builds.AskAboutPhones(e.demos()) // as in the program
	e.sql(`UPDATE build_gateway_demos SET picture_at = now() WHERE id = $1`, m.demo.ID)
	if all = list(); all.Together["phones"] != 1.0 {
		t.Errorf("one is open: %+v", all.Together)
	}
	m.save(1, "his notes").must(t, "save", 200, "")
	e.pause(open)
	if b, err := e.builds.Get(bg, ours, m.order); err != nil || b.FinishedAt != nil {
		t.Fatalf("its order has ended: %+v, %v", b, err)
	}
	all = list()
	if i := slices.IndexFunc(all.Phones, func(p map[string]any) bool { return p["id"] == open.ID }); i < 0 ||
		all.Phones[i]["state"] != string(Saving) || read(all.Phones[i]["cost"].(map[string]any)).FirstLeft != 19 {
		t.Errorf("while it is saved: %+v", all.Phones)
	}
	if all.Together != nil {
		t.Errorf("none is open: %+v", all.Together)
	}

	// Without billing-svc the phones are there, and nothing is said about a price.
	e.credit.Away(true)
	all = list()
	if len(all.Phones) != 2 || all.Credit != nil || all.NewPhone != nil || all.Phones[0]["cost"] != nil {
		t.Errorf("without billing-svc: %+v", all)
	}
}

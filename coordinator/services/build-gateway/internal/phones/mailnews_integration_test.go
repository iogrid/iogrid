//go:build integration

package phones

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

func (e *env) news(what string, look news.Look, want int) []news.Event {
	e.t.Helper()
	events, err := look(bg)
	if err != nil {
		e.t.Fatalf("%s: %v", what, err)
	}
	if len(events) != want {
		e.t.Fatalf("%s: %+v, want %d", what, events, want)
	}
	for _, n := range events {
		if n.Workspace.String() != ours || n.About != ours || n.Name == "" || n.At.IsZero() {
			e.t.Errorf("%s: %+v", what, n)
		}
		told, err := json.Marshal(n)
		if err != nil {
			e.t.Fatal(err)
		}
		var typed bool // the names of phones: they are nobody's in a mail
		if err := e.pool.QueryRow(e.t.Context(), `SELECT EXISTS (SELECT FROM build_gateway_phones WHERE name <> '' AND strpos($1, name) > 0)`, string(told)).Scan(&typed); err != nil || typed {
			e.t.Errorf("%s: %s has the name of a phone: %v", what, told, err)
		}
	}
	return events
}

// Somebody hears of it while there is time to do something, and not while there is plenty.
func TestNews_TheMinutesThatAreLeft(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	p := e.android()
	e.credit.Grant(ours, 4*credittest.Price)
	e.news("no phone is open", e.pod().low, 0)
	e.opened(p, base, Choice{})
	first := e.news("four minutes", e.pod().low, 1)[0]
	if f := first.Facts; f.Minutes < 1 || f.Minutes > lowAt || first.Kind != news.Low {
		t.Errorf("%+v", first)
	}
	if again := e.news("again, by another pod", e.pod().low, 1)[0]; again.Name != first.Name {
		t.Errorf("the same is called %q and %q", first.Name, again.Name)
	}
	e.credit.Grant(ours, 100*credittest.Price)
	e.news("there is plenty", e.pod().low, 0)
}

func TestNews_ThePhonesAreKept(t *testing.T) {
	e := newEnv(t)
	base := e.serve(e.pod())
	one, two := e.saved(base, "one"), e.saved(base, "two")
	e.news("paid", e.pod().unpaidNews, 0)
	e.sql(`UPDATE build_gateway_phones SET unpaid_since = now() - interval '2 minutes' WHERE id = $1`, one.ID)
	e.sql(`UPDATE build_gateway_phones SET unpaid_since = now() - interval '1 minute' WHERE id = $1`, two.ID)
	n := e.news("used up", e.pod().unpaidNews, 1)[0]
	if day := time.Now().Add(-2*time.Minute).UTC().AddDate(0, 0, 30).Format(time.DateOnly); n.Kind != news.Kept || n.Facts != (news.Facts{Day: day}) {
		t.Errorf("%+v, want both until %s", n, day)
	}
	e.sql(`UPDATE build_gateway_phones SET unpaid_since = now() - interval '2 days'`)
	e.news("long ago", e.pod().unpaidNews, 0)
}

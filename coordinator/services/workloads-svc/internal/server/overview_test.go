package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/goal"
)

type overseer struct{ asked store.WhichOrders }

func (*overseer) Offers(context.Context, time.Time) ([]store.Does, error) { return nil, nil }

func (o *overseer) Orders(_ context.Context, w store.WhichOrders) ([]store.Order, error) {
	o.asked = w
	return make([]store.Order, w.Limit), nil
}

func (*overseer) ConnectionsKnownSince(context.Context) (*time.Time, error) {
	at := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	return &at, nil
}

func (*overseer) OrderDays(_ context.Context, days int) ([]store.OrderDay, error) {
	return make([]store.OrderDay, days), nil
}

func (*overseer) BuildHealth(_ context.Context, span time.Duration) ([]store.BuildHealth, error) {
	if span > 24*time.Hour {
		return nil, nil
	}
	return []store.BuildHealth{{Kind: "ios_build", Ordered: 2, Succeeded: 1, Ours: 1}}, nil
}

func (*overseer) BuildsDid(_ context.Context, since time.Time) ([]goal.Did, error) {
	if time.Since(since) > 25*time.Hour {
		return nil, nil
	}
	return []goal.Did{{Kind: "ios_build", Asked: 2, Answered: 1, Broken: 1, Misses: []string{"answered"}}}, nil
}

func (*overseer) Goal() goal.Service { return goal.Service{} }

func TestOverview(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	o := &overseer{}
	r := chi.NewRouter()
	mountOverview(r, o)
	ask := func(path string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/internal/v1/operator/"+path, nil))
		if w.Code != want {
			t.Errorf("%s: %d %s, want %d", path, w.Code, w.Body, want)
		}
		return w.Body.String()
	}
	if got := ask("offers", 200); !strings.Contains(got, `"offers":[]`) {
		t.Error(got)
	}
	if got := ask("orders?open=yes&customer="+id+"&before=2026-12-30T10:00:00Z", 200); !strings.Contains(got, `"more":true`) || strings.Count(got, `"ordered"`) != ordersShown {
		t.Error(got)
	}
	if o.asked.Customer != id || !o.asked.OnlyOpen || o.asked.Before == nil || o.asked.Machine != "" {
		t.Errorf("asked for %+v", o.asked)
	}
	if got := ask("orders?order="+id+"&since=2026-12-30T10:00:00Z", 200); !strings.Contains(got, `"connections_known_since":"2026-12-30T09:00:00Z"`) {
		t.Error(got)
	}
	if o.asked.Order != id || o.asked.Since == nil || o.asked.Before != nil || o.asked.Customer != "" {
		t.Errorf("asked for %+v", o.asked)
	}
	if got := ask("days?days=7", 200); strings.Count(got, `"day"`) != 7 {
		t.Error(got)
	}
	if got := ask("health", 200); !strings.Contains(got, `"spans":[{"hours":24,"kinds":[{"kind":"ios_build","ordered":2,"succeeded":1,"failed_theirs":0,"failed_ours":1,`) || !strings.Contains(got, `{"hours":168,"kinds":[],"did":[]}`) ||
		!strings.Contains(got, `"did":[{"kind":"ios_build","asked":2,"answered":1,`) || !strings.Contains(got, `"goals":[{"kind":"ios_build","answered_percent":95,"first_ms":600000}`) {
		t.Error(got)
	}
	for _, path := range []string{"orders?customer=x", "orders?machine=x", "orders?before=x", "orders?since=x", "orders?order=x", "days?days=0", "days?days=93", "days?days=x"} {
		ask(path, 400)
	}
}

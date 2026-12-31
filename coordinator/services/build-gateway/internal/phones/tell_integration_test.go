//go:build integration

package phones

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
	"github.com/iogrid/iogrid/coordinator/shared/news"
	"github.com/iogrid/iogrid/coordinator/shared/workload"
)

// No connected Mac can run his phone, and he does not want to look again and again: one mail says that it opens.
func TestNews_APhoneOpensThatNoneCouldRun(t *testing.T) {
	const ann = "7d1c0c1e-7f0b-4a53-9a86-3f1f0b9b7a11"
	e := newEnv(t)
	routes := chi.NewRouter()
	HTTP{Service: e.pod(), Token: "the token", Callers: workload.NewReceiver(workload.BuildGateway, slog.New(slog.DiscardHandler))}.Mount(routes)
	asks := func(p *Phone, body string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/internal/v1/workspaces/"+ours+"/phones/"+p.ID+"/tell", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer the token")
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, r)
		return w.Code
	}
	begin := func(want int) []news.Event {
		t.Helper()
		all, err := e.pod().begins(bg)
		if err != nil || len(all) != want {
			t.Fatalf("%+v, %v, want %d", all, err, want)
		}
		return all
	}
	p := e.android()
	d := e.open(p)
	e.round(d)
	e.eventually("the order is sent", func() bool {
		return one[bool](e, `SELECT ordered_at IS NOT NULL FROM build_gateway_demos WHERE id = $1`, d.ID)
	})
	order := one[string](e, `SELECT order_id FROM build_gateway_demos WHERE id = $1`, d.ID)
	const his = `{"user":"` + ann + `"}`
	if got := asks(p, his); got != http.StatusNotFound {
		t.Errorf("a Mac can run it, so he waits at the page: %d", got)
	}
	e.macs.SetState(order, workloadclient.State{Status: "queued", BuildsBefore: new(int), BuildsBeforeNext: new(int), NoneCan: true})
	e.round(d)
	if got := asks(p, `{"user":"somebody"}`); got != http.StatusBadRequest {
		t.Errorf("nobody has this name: %d", got)
	}
	if e.get(p).Opening.Tells {
		t.Error("nobody has asked")
	}
	if got := asks(p, his); got != http.StatusNoContent {
		t.Errorf("asked: %d", got)
	}
	if !e.get(p).Opening.Tells {
		t.Error("the page does not know it")
	}
	begin(0)
	e.mac(order, builds.StatusRunning)
	e.round(d)
	first := begin(1)[0]
	if first.Kind != news.Opens || first.User.String() != ann || first.Name != d.ID || first.About != d.ID || first.At.IsZero() || first.Facts != (news.Facts{}) {
		t.Errorf("%+v", first)
	}
	if again := begin(1)[0]; again.Name != first.Name {
		t.Error("another pod would send a second mail")
	}
	e.sql(`UPDATE build_gateway_demos SET begun_at = begun_at - interval '16 minutes' WHERE id = $1`, d.ID)
	begin(0)
}

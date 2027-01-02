package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/shared/badhosts"
)

// abuse stands in for antiabuse-svc.
type abuse struct {
	*httptest.Server
	list  badhosts.List
	away  bool
	asked []string
}

func newAbuse(t *testing.T) *abuse {
	a := &abuse{list: badhosts.New([]string{"evil.example"}, []string{"closed.example"})}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.asked = append(a.asked, r.URL.String())
		if a.away {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		a.list.Write(w, r)
	}))
	t.Cleanup(a.Close)
	return a
}

func TestAComputerGetsTheListOfBadHosts(t *testing.T) {
	antiabuse := newAbuse(t)
	antiabuse.list.AgeSecs = 100
	g := bootGuarded(t, nil, svcToken, func(a *Access) { a.BadHosts = NewBadHosts(antiabuse.URL, slog.New(slog.DiscardHandler)) })
	ask := func(provider, credential, query string) (int, badhosts.List) {
		code, body := g.call(t, "GET", "/v1/vpn/providers/"+provider+"/bad-hosts"+query, "Authorization", "Bearer "+credential, "")
		var got badhosts.List
		_ = json.Unmarshal([]byte(body), &got)
		return code, got
	}
	code, got := ask(g.provA.String(), g.credA, "")
	if code != 200 || !slices.Equal(got.Hosts, []string{"evil.example"}) || !slices.Equal(got.Domains, []string{"closed.example"}) || got.AgeSecs < 100 {
		t.Fatalf("%d %+v", code, got)
	}
	if code, again := ask(g.provA.String(), g.credA, "?have="+got.Hash); code != 200 || again.Hash != got.Hash || again.Hosts != nil || again.Domains != nil {
		t.Errorf("with the list: %d %+v", code, again)
	}
	if code, _ := ask(g.provA.String(), g.credB, ""); code != 403 {
		t.Errorf("another computer: %d, want 403", code)
	}
	if code, _ := ask(g.provA.String(), "nothing", ""); code != 401 {
		t.Errorf("without a credential: %d, want 401", code)
	}
	if len(antiabuse.asked) != 1 {
		t.Errorf("antiabuse-svc was asked %v, want once in a minute", antiabuse.asked)
	}
}

func TestTheListGrowsOldWhileAntiabuseIsAway(t *testing.T) {
	antiabuse := newAbuse(t)
	antiabuse.away = true
	b := NewBadHosts(antiabuse.URL, slog.New(slog.DiscardHandler))
	later := func(by time.Duration) { b.asked, b.at = b.asked.Add(-by), b.at.Add(-by) }
	if _, ok := b.now(t.Context()); ok {
		t.Fatal("there is a list, and nobody has given one")
	}
	antiabuse.away = false
	b.asked = b.asked.Add(-time.Hour)
	first, ok := b.now(t.Context())
	if !ok || len(first.Hosts) != 1 {
		t.Fatalf("got %+v, %v", first, ok)
	}

	antiabuse.away = true
	later(30 * time.Hour)
	if got, ok := b.now(t.Context()); !ok || got.Hash != first.Hash || got.AgeSecs < 30*3600 {
		t.Errorf("while it is away: %d seconds old, %v", got.AgeSecs, ok)
	}

	// An answer without a host would open everything that the last one has closed.
	antiabuse.away, antiabuse.list = false, badhosts.New(nil, nil)
	later(time.Hour)
	if got, _ := b.now(t.Context()); got.Hash != first.Hash || got.AgeSecs < 31*3600 {
		t.Errorf("after an empty answer: %+v", got)
	}

	// The same list as before, which its sources have just confirmed: the names do not come a second time and stay.
	antiabuse.list = badhosts.New([]string{"evil.example"}, []string{"closed.example"})
	later(time.Hour)
	got, _ := b.now(t.Context())
	if got.AgeSecs > 5 || len(got.Hosts) != 1 || len(got.Domains) != 1 || antiabuse.asked[len(antiabuse.asked)-1] != "/v1/bad-hosts?have="+first.Hash {
		t.Errorf("when it is back: %+v, asked %v", got, antiabuse.asked)
	}

	if _, ok := NewBadHosts("", slog.New(slog.DiscardHandler)).now(t.Context()); ok {
		t.Error("without an address there is a list")
	}
}

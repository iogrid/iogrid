package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/way"
	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
)

// anyExit is for the tests that are about something else.
func anyExit(context.Context, uuid.UUID) (bool, error) { return true, nil }

// Computer A is a stranger's. He has added it to ioGrid and says, in the words of our own machines, that it is an exit.
// It was one before that was asked, and is none any more by every way to a connection and in every list. B is ours.
func TestTheComputerOfAStrangerIsNoExit(t *testing.T) {
	const auth, own, phone = "Authorization", "Bearer " + svcToken, "/v1/vpn/sessions/mobile"
	const hello, healthy = `{"region":"us-east-1","wg_public_key":"its key"}`, `{"status":"healthy"}`
	boot := func(t *testing.T) (guardedVPN, string) {
		g := bootGuarded(t, twoKeys{}, svcToken)
		for _, id := range []uuid.UUID{g.provA, g.provB} {
			if err := g.st.RegisterProvider(t.Context(), &store.ProviderInfo{ID: id, Region: "us-east-1", Status: "healthy", LastSeenAt: time.Now(), WgPublicKey: "its key"}); err != nil {
				t.Fatal(err)
			}
			if err := g.st.RegisterCandidates(t.Context(), id, []*pb.IceCandidate{{ConnectionAddress: "203.0.113.7", ConnectionPort: 51820, CandidateType: "srflx"}}); err != nil {
				t.Fatal(err)
			}
		}
		g.strangers[g.provA] = true
		return g, "/v1/vpn/providers/" + g.provA.String()
	}
	connects := func(t *testing.T, g guardedVPN, path, region string, want int) {
		t.Helper()
		body := `{"customer_id":"` + g.one.String() + `","region":"` + region + `","client_public_key":"cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=","api_key":"` + keyOne + `"}`
		if code, answer := g.call(t, "POST", path, "", "", body); code != want {
			t.Errorf("%s in %s: %d %s, want %d", path, region, code, answer, want)
		}
		all, err := g.st.ListSessionsByCustomer(t.Context(), g.one)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range all {
			if s.ID != g.session && s.CurrentProvider == g.provA {
				t.Errorf("%s in %s: a person goes out through the computer of a stranger", path, region)
			}
		}
	}

	t.Run("it says that it is one", func(t *testing.T) {
		g, stranger := boot(t)
		for _, says := range []struct{ path, body string }{{"/register", hello}, {"/health", healthy}} {
			if code, answer := g.call(t, "POST", stranger+says.path, auth, "Bearer "+g.credA, says.body); code != http.StatusForbidden || !strings.Contains(answer, `"not_an_exit"`) {
				t.Errorf("%s: %d %s", says.path, code, answer)
			}
			if ids, err := g.st.HealthyProviders(t.Context()); err != nil || len(ids) != 1 || ids[0] != g.provB {
				t.Errorf("%s: it can be given to somebody: %v, %v", says.path, ids, err)
			}
			if code, answer := g.call(t, "POST", "/v1/vpn/providers/"+g.provB.String()+says.path, auth, "Bearer "+g.credB, says.body); code != http.StatusOK {
				t.Errorf("ours, %s: %d %s", says.path, code, answer)
			}
		}
	})
	// It is silent since then, so only the one who chooses can see it.
	t.Run("it was one before", func(t *testing.T) {
		for _, path := range []string{"/v1/vpn/sessions", phone} {
			for _, region := range []string{"us-east-1", "auto"} {
				g, _ := boot(t)
				connects(t, g, path, region, http.StatusCreated)
				connects(t, g, path, region, http.StatusCreated)
				g.strangers[g.provB] = true
				connects(t, g, path, region, http.StatusServiceUnavailable)
			}
		}
		g, _ := boot(t)
		lost := "/v1/vpn/sessions/" + g.session.String() + "/failover"
		if code, answer := g.call(t, "POST", lost, auth, own, `{}`); code != http.StatusOK {
			t.Fatalf("to ours: %d %s", code, answer)
		}
		if code, answer := g.call(t, "POST", lost, auth, own, `{}`); code != http.StatusServiceUnavailable {
			t.Errorf("back to the stranger's: %d %s", code, answer)
		}
	})
	t.Run("the lists", func(t *testing.T) {
		for path, want := range map[string]string{
			"/v1/vpn/regions":                             `"healthy_providers":1`,
			"/v1/vpn/regions/us-east-1/providers":         `"count":1`,
			"/v1/vpn/regions/us-east-1/providers?limit=9": `"count":1`,
		} {
			g, _ := boot(t)
			for _, who := range []string{"", own} {
				if code, answer := g.call(t, "GET", path, auth, who, ""); code != http.StatusOK || !strings.Contains(answer, want) || strings.Contains(answer, g.provA.String()) {
					t.Errorf("%s: %d %s, want %s", path, code, answer, want)
				}
			}
			g.strangers[g.provB] = true
			if code, answer := g.call(t, "GET", path, auth, own, ""); code != http.StatusOK || !strings.Contains(answer, `"count":0`) {
				t.Errorf("%s, both are strangers': %d %s", path, code, answer)
			}
		}
	})
}

// Without the setting, and also when the program forgets to hand it on, no computer is an exit.
func TestWithoutTheSettingNobodyIsAnExit(t *testing.T) {
	g := bootGuarded(t, nil, svcToken, func(a *Access) { a.IsExit = nil })
	if code, body := g.call(t, "POST", "/v1/vpn/providers/"+g.provA.String()+"/register", "Authorization", "Bearer "+g.credA, `{"region":"us-east-1"}`); code != http.StatusForbidden {
		t.Errorf("%d %s", code, body)
	}
}

func TestExits(t *testing.T) {
	ours, others, computer, strangers := uuid.NewString(), uuid.NewString(), uuid.New(), uuid.New()
	var (
		said  strings.Builder
		asked int
		away  error
		whose = map[string]ownhome.Computer{computer.String(): {Owner: ours}, strangers.String(): {Owner: others}}
	)
	start := func(of ...string) *Exits {
		said.Reset()
		return NewExits(of, func(_ context.Context, id string) (ownhome.Computer, error) {
			asked++
			return whose[id], away
		}, slog.New(slog.NewTextHandler(&said, nil)))
	}
	has := func(when string, e *Exits, id uuid.UUID, want bool) {
		t.Helper()
		if is, err := e.Has(t.Context(), id); is != want || err != nil {
			t.Errorf("%s: %v, %v, want %v", when, is, err, want)
		}
	}

	e := start(ours)
	if !strings.Contains(said.String(), "accounts=1") {
		t.Errorf("at the start: %s", &said)
	}
	before := testutil.ToFloat64(ExitsTurnedAway)
	has("ours", e, computer, true)
	has("a stranger's", e, strangers, false)
	has("nobody's any more", e, uuid.New(), false)
	has("a stranger's, again", e, strangers, false)
	if n := testutil.ToFloat64(ExitsTurnedAway) - before; n != 2 || strings.Count(said.String(), "no exit of the VPN") != 2 {
		t.Errorf("%v are counted, want each of the two once: %s", n, &said)
	}

	// providers-svc is away: what it said last counts, and it is not asked for each computer.
	away, asked = errors.New("no answer"), 0
	has("ours, no answer", e, computer, true)
	has("a stranger's, no answer", e, strangers, false)
	if is, err := e.Has(t.Context(), uuid.New()); is || !errors.Is(err, away) {
		t.Errorf("one that nobody knows: %v, %v", is, err)
	}
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
	// Ours is given to somebody else, and the answer comes back.
	away, e.until = nil, time.Time{}
	whose[computer.String()] = ownhome.Computer{Owner: others}
	has("it was ours", e, computer, false)

	asked = 0
	e = start()
	if !strings.Contains(said.String(), "level=WARN") || !strings.Contains(said.String(), "accounts=0") {
		t.Errorf("empty, at the start: %s", &said)
	}
	has("empty", e, computer, false)
	has("everybody's", start(way.Everybody), strangers, true)
	if asked != 0 {
		t.Errorf("asked %d times for nothing", asked)
	}
}

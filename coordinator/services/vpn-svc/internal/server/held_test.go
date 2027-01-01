package server

import (
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// A computer that an administrator has stopped gets no new connection, however healthy it says it is and
// also when it starts again. Its open connections stay, and it goes on when he lets it.
func TestAStoppedComputerGetsNoNewConnection(t *testing.T) {
	g := bootGuarded(t, nil, svcToken)
	ctx := context.Background()
	says := func(id uuid.UUID, cred, path, body string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, g.url+"/v1/vpn/providers/"+id.String()+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
	}
	// given is whether a new customer, and one whose computer went away, can get computer A.
	given := func(when string, want bool) {
		t.Helper()
		got := false
		for range 20 {
			id, err := g.st.SelectProviderForSession(ctx, "us-east-1", "")
			if err != nil {
				t.Fatal(err)
			}
			got = got || id == g.provA
		}
		if _, err := g.st.SelectAlternateProvider(ctx, "us-east-1", "", []uuid.UUID{g.provB}); got != want || (err == nil) != want {
			t.Errorf("%s: a new customer gets it: %v, one who lost another: %v; want %v", when, got, err, want)
		}
	}
	const healthy = `{"status":"healthy"}`
	given("at first", true)

	g.held[g.provA.String()] = true
	says(g.provA, g.credA, "/health", healthy)
	says(g.provB, g.credB, "/health", healthy)
	given("stopped", false)
	says(g.provA, g.credA, "/register", `{"region":"us-east-1"}`)
	given("it has started again", false)
	if s, err := g.st.GetSession(ctx, g.session); err != nil || s.CurrentProvider != g.provA || s.TerminatedAt != nil {
		t.Errorf("its open connection: %+v, %v", s, err)
	}

	delete(g.held, g.provA.String())
	says(g.provA, g.credA, "/health", healthy)
	given("it works again", true)
}

// A computer that takes nothing new since a moment ago has said before that it is healthy. From that moment
// on it gets no connection all the same, whichever way a customer comes, and gets them again without a restart.
func TestNoNewConnectionFromTheMomentOfThePauseOn(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	ctx := context.Background()
	const auth, own = "Authorization", "Bearer " + svcToken
	for _, id := range []uuid.UUID{g.provA, g.provB} { // a phone needs a key and an address of it
		if err := g.st.RegisterProvider(ctx, &store.ProviderInfo{ID: id, Region: "us-east-1", Status: "healthy", LastSeenAt: time.Now(), WgPublicKey: "its key"}); err != nil {
			t.Fatal(err)
		}
		if err := g.st.RegisterCandidates(ctx, id, []*pb.IceCandidate{{ConnectionAddress: "203.0.113.7", ConnectionPort: 51820, CandidateType: "srflx"}}); err != nil {
			t.Fatal(err)
		}
	}
	// has is whether computer A has other connections than the one that it had at first.
	has := func(when string, want bool) {
		t.Helper()
		all, err := g.st.(*store.Memory).ListSessionsByCustomer(ctx, g.one)
		if err != nil {
			t.Fatal(err)
		}
		got := false
		for _, s := range all {
			got = got || s.ID != g.session && s.CurrentProvider == g.provA
		}
		if got != want {
			t.Errorf("%s: a new connection at the paused computer: %v, want %v", when, got, want)
		}
	}
	comes := func(when, path, region string, want int) {
		t.Helper()
		body := `{"customer_id":"` + g.one.String() + `","region":"` + region + `","client_public_key":"cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=","api_key":"` + keyOne + `"}`
		if code, answer := g.call(t, "POST", path, "", "", body); code != want {
			t.Errorf("%s: %s in %s: %d %s, want %d", when, path, region, code, answer, want)
		}
	}
	const app, phone = "/v1/vpn/sessions", "/v1/vpn/sessions/mobile"

	g.held[g.provA.String()] = true
	for range 3 {
		comes("paused", app, "us-east-1", http.StatusCreated)
		comes("paused", app, "auto", http.StatusCreated)
		comes("paused", phone, "auto", http.StatusCreated)
	}
	has("paused", false)
	if s, err := g.st.GetSession(ctx, g.session); err != nil || s.CurrentProvider != g.provA || s.TerminatedAt != nil {
		t.Errorf("its open connection: %+v, %v", s, err)
	}
	// One who loses his computer does not get the paused one either.
	lost := "/v1/vpn/sessions/" + g.session.String() + "/failover"
	if code, answer := g.call(t, "POST", lost, auth, own, `{}`); code != http.StatusOK {
		t.Fatalf("to the other computer: %d %s", code, answer)
	}
	if code, answer := g.call(t, "POST", lost, auth, own, `{}`); code != http.StatusServiceUnavailable {
		t.Errorf("back to the paused one: %d %s", code, answer)
	}
	g.held[g.provB.String()] = true
	comes("all are paused", app, "us-east-1", http.StatusServiceUnavailable)
	comes("all are paused", app, "auto", http.StatusServiceUnavailable)

	delete(g.held, g.provA.String())
	if code, answer := g.call(t, "POST", "/v1/vpn/providers/"+g.provA.String()+"/health", auth, "Bearer "+g.credA, `{"status":"healthy"}`); code != http.StatusOK {
		t.Fatalf("its next report: %d %s", code, answer)
	}
	comes("it goes on", app, "us-east-1", http.StatusCreated)
	has("it goes on", true)
}

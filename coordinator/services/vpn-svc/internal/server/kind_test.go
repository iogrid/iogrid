package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// Computer A is in a home and computer B in a data center, as providers-svc has measured it. Whoever asks for one of the
// two gets that one or a plain no, by every way, and the list says what there is.
func TestWhoAsksForAKindGetsItOrANo(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	const auth, app, phone = "Authorization", "/v1/vpn/sessions", "/v1/vpn/sessions/mobile"
	for _, id := range []uuid.UUID{g.provA, g.provB} { // a phone needs a key and an address of it
		if err := g.st.RegisterProvider(t.Context(), &store.ProviderInfo{ID: id, Region: "us-east-1", Status: "healthy", LastSeenAt: time.Now(), WgPublicKey: "its key"}); err != nil {
			t.Fatal(err)
		}
		if err := g.st.RegisterCandidates(t.Context(), id, []*pb.IceCandidate{{ConnectionAddress: "203.0.113.7", ConnectionPort: 51820, CandidateType: "srflx"}}); err != nil {
			t.Fatal(err)
		}
	}
	report := func(id uuid.UUID, cred, path, body string) {
		t.Helper()
		if code, answer := g.call(t, "POST", "/v1/vpn/providers/"+id.String()+path, auth, "Bearer "+cred, body); code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, code, answer)
		}
	}
	listed := func(when, want string) {
		t.Helper()
		if code, body := g.call(t, "GET", "/v1/vpn/regions", "", "", ""); code != http.StatusOK || !strings.Contains(body, `"kinds":[`+want+`]`) {
			t.Errorf("%s: %d %s, want %s", when, code, body, want)
		}
	}
	// asks returns the session, or what was said instead.
	asks := func(path, region, kind string, want int) string {
		t.Helper()
		code, body := g.call(t, "POST", path, "", "", `{"customer_id":"`+g.one.String()+`","region":"`+region+`","kind":"`+kind+
			`","client_public_key":"cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=","api_key":"`+keyOne+`"}`)
		if code != want {
			t.Errorf("%s in %s, kind %q: %d %s, want %d", path, region, kind, code, body, want)
		}
		var said struct {
			ID   string `json:"session_id"`
			Code string `json:"code"`
			Text string `json:"message"`
		}
		_ = json.Unmarshal([]byte(body), &said)
		if want == http.StatusCreated {
			return said.ID
		}
		if want == http.StatusServiceUnavailable && said.Code != "no_provider" {
			t.Errorf("%s: a phone would not take it for an empty place", body)
		}
		return said.Text
	}
	at := func(session string) uuid.UUID {
		t.Helper()
		s, err := g.st.GetSession(t.Context(), uuid.MustParse(session))
		if err != nil {
			t.Fatal(err)
		}
		return s.CurrentProvider
	}

	// Nobody has measured anything, and what a computer says of itself is not taken.
	report(g.provA, g.credA, "/register", `{"region":"us-east-1","kind":"home","uplink":{"kind":"home","address":"fixed"}}`)
	listed("not measured", `{"kind":"unknown","address":"unknown","computers":2}`)
	asks(phone, "us-east-1", "home", http.StatusServiceUnavailable)

	g.uplinks[g.provA.String()] = uplink.Uplink{Kind: uplink.Home, Address: uplink.Changing}
	g.uplinks[g.provB.String()] = uplink.Uplink{Kind: uplink.DataCenter, Address: uplink.Fixed}
	report(g.provA, g.credA, "/register", `{"region":"us-east-1"}`)
	report(g.provB, g.credB, "/health", `{"status":"healthy"}`)
	if _, body := g.call(t, "GET", "/v1/vpn/regions", "", "", ""); !strings.Contains(body, `{"kind":"home","address":"changing","computers":1}`) ||
		!strings.Contains(body, `{"kind":"datacenter","address":"fixed","computers":1}`) || !strings.Contains(body, `"healthy_providers":2`) {
		t.Errorf("the list: %s", body)
	}

	for _, path := range []string{app, phone} {
		asks(path, "us-east-1", "castle", http.StatusBadRequest)
		asks(path, "us-east-1", "unknown", http.StatusBadRequest)
		asks(path, "us-east-1", "", http.StatusCreated)
		for _, region := range []string{"us-east-1", "auto"} {
			for range 3 {
				if got := at(asks(path, region, "home", http.StatusCreated)); got != g.provA {
					t.Errorf("%s in %s: a home was asked for, and it is another computer", path, region)
				}
			}
			if got := at(asks(path, region, "datacenter", http.StatusCreated)); got != g.provB {
				t.Errorf("%s in %s: a data center was asked for, and it is another computer", path, region)
			}
		}
	}

	// The change to another computer keeps what was asked for.
	fails := func(session string, want int) string {
		t.Helper()
		code, body := g.call(t, "POST", app+"/"+session+"/failover", auth, "Bearer "+svcToken, `{}`)
		if code != want {
			t.Errorf("another computer: %d %s, want %d", code, body, want)
		}
		return body
	}
	if said := fails(asks(app, "us-east-1", "home", http.StatusCreated), http.StatusServiceUnavailable); !strings.Contains(said, "no computer in a home") {
		t.Errorf("instead of another home: %s", said)
	}
	any := asks(app, "us-east-1", "", http.StatusCreated)
	was := at(any)
	if fails(any, http.StatusOK); at(any) == was {
		t.Error("who wants any computer did not get the other one")
	}

	// The home has moved to a network that nobody knows. An answer that says nothing about it changes nothing.
	delete(g.uplinks, g.provB.String())
	g.uplinks[g.provA.String()] = uplink.Uplink{Kind: uplink.Unknown, Address: uplink.Unknown}
	report(g.provA, g.credA, "/health", `{"status":"healthy"}`)
	report(g.provB, g.credB, "/health", `{"status":"healthy"}`)
	before := outcomeCount(t, store.RefusedNoKind)
	for _, path := range []string{app, phone} {
		for _, region := range []string{"us-east-1", "auto"} {
			if said := asks(path, region, "home", http.StatusServiceUnavailable); !strings.Contains(said, "no computer in a home") {
				t.Errorf("%s in %s: %q", path, region, said)
			}
			asks(path, region, "datacenter", http.StatusCreated)
		}
	}
	if got := outcomeCount(t, store.RefusedNoKind) - before; got != 2 {
		t.Errorf("%v phones counted that got no home, want 2", got)
	}
}

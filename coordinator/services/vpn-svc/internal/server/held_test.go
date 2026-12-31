package server

import (
	"bytes"
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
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
			id, err := g.st.SelectProviderForSession(ctx, "us-east-1")
			if err != nil {
				t.Fatal(err)
			}
			got = got || id == g.provA
		}
		if _, err := g.st.SelectAlternateProvider(ctx, "us-east-1", []uuid.UUID{g.provB}); got != want || (err == nil) != want {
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

package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

var me = auth.Identity{WorkspaceID: workspace, UserID: "u", KeyName: "ci"}

type standing = map[string]map[string]int

func stands(s standing) func(context.Context, []string) (standing, error) {
	return func(context.Context, []string) (standing, error) { return s, nil }
}

func providers(places []Place) (ids []string) {
	for _, at := range places {
		ids = append(ids, at.Provider)
	}
	return ids
}

// A customer is let to the same computers directly as over our server.
func TestPlaces(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", answers, answers, answers)
	refused := func(no *No, code string) {
		t.Helper()
		if no == nil {
			t.Errorf("there is a place, want %s", code)
			return
		}
		resp := httptest.NewRecorder()
		no.Write(resp)
		says(t, resp.Result(), http.StatusServiceUnavailable, code)
	}
	w.door.OnlyOn = map[string][]string{workspace: {"pc-1", "pc-2"}}
	w.homes[1].checked = false
	places, no := w.door.Places(t.Context(), me, "gpt-oss-20b", stands(nil))
	if want := (Place{Run: w.homes[0].run.ID, Provider: "pc-1", Owner: "owner of pc-1", For: mark(w.homes[0].run.ID, workspace)}); no != nil || !slices.Equal(places, []Place{want}) {
		t.Errorf("%+v, %+v", places, no)
	}
	for name, setting := range map[string]map[string][]string{"no setting": nil, "nobody in it": {}, "no computer beside it": {workspace: nil}, "somebody else's": {other: {"pc-1", "pc-3"}}} {
		t.Log(name)
		w.door.OnlyOn = setting
		_, no := w.door.Places(t.Context(), me, "gpt-oss-20b", stands(nil))
		refused(no, "model_not_ready")
	}
	w.door.OnlyOn = map[string][]string{workspace: {"pc-1"}}
	_, no = w.door.Places(t.Context(), me, "gpt-oss-20b", func(context.Context, []string) (standing, error) { return nil, errors.New("no database") })
	refused(no, "try_again_later")
	w.homes[0].gone = true
	_, no = w.door.Places(t.Context(), me, "gpt-oss-20b", stands(nil))
	refused(no, "model_not_ready")
	if _, no = w.door.Places(t.Context(), me, "another model", stands(nil)); no == nil || no.status == http.StatusServiceUnavailable {
		t.Errorf("a model that we do not have: %+v", no)
	}
	w.costs()
}

// A door with a pass counts like a call when the best computer is chosen, and it keeps nobody out.
func TestPlacesAndPasses(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", answers, answers, answers)
	id := func(n int) string { return w.homes[n-1].run.ID }
	all := standing{id(1): {other: 9}, id(2): {workspace: 1}}
	for range 8 { // without the passes the order is by chance
		places, no := w.door.Places(t.Context(), me, "gpt-oss-20b", stands(all))
		if got := providers(places); no != nil || !slices.Equal(got, []string{"pc-3", "pc-2", "pc-1"}) {
			t.Fatalf("%v, %+v", got, no)
		}
	}
	for run, s := range w.door.seats {
		if s.calls() != 0 {
			t.Errorf("the door counts %d calls at %s that nobody made", s.calls(), run)
		}
	}
	w.costs()
}

func TestWhoMayAskForAPass(t *testing.T) {
	w := newWorld(t, "gpt-oss-20b", answers)
	ask := func(key string) (auth.Identity, *No) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("Authorization", "Bearer "+key)
		return w.door.Caller(r)
	}
	if who, no := ask(aKey); no != nil || who != me {
		t.Errorf("%+v, %+v", who, no)
	}
	if _, no := ask("nobody"); no == nil || no.status != http.StatusUnauthorized {
		t.Errorf("%+v", no)
	}
	w = newWorld(t, "gpt-oss-20b", answers) // a yes counts for 30 seconds
	w.has = credit.Account{}
	if _, no := ask(aKey); no == nil || no.status != http.StatusPaymentRequired {
		t.Errorf("%+v", no)
	}
}

// What is said of one customer's way is not said to the next one.
func TestThrough(t *testing.T) {
	resp := httptest.NewRecorder()
	full.Through(true).Write(resp)
	if body := strings.TrimSpace(resp.Body.String()); !strings.HasSuffix(body, `},"through":true}`) {
		t.Errorf("%s", body)
	}
	if full.through {
		t.Error("every refusal says it now")
	}
}

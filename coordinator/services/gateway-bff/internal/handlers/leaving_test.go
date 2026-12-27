package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// world is every service that an account has something in. It writes down what it is asked, in
// order, and answers as says has it; a path without an answer says 204.
type world struct {
	t     *testing.T
	api   *API
	calls []string
	says  map[string]string // "DELETE /path" -> "409 {…}"; "*" in a path stands for the rest
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, says: map[string]string{}}
	raw := func(name string) clients.IdentityRawForwarder {
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			call := r.Method + " " + r.URL.RequestURI()
			w.calls = append(w.calls, strings.TrimSpace(name+" "+call+" "+string(body)))
			if r.Header.Get("Authorization") != "Bearer s3cret" {
				t.Errorf("%s: without the service token", call)
			}
			answer, ok := w.says[name+" "+call]
			if !ok {
				rw.WriteHeader(http.StatusNoContent)
				return
			}
			status, text, _ := strings.Cut(answer, " ")
			rw.WriteHeader(map[string]int{"200": 200, "201": 201, "404": 404, "409": 409, "403": 403, "503": 503}[status])
			_, _ = io.WriteString(rw, text)
		}))
		t.Cleanup(srv.Close)
		return clients.IdentityRawForwarder{BaseURL: srv.URL, ServiceToken: "s3cret", HTTPClient: srv.Client()}
	}
	w.api = newAPI(t, &clients.Set{IdentityRaw: raw("identity"), BillingRaw: raw("billing"), BuildsRaw: raw("builds"),
		WorkloadsRaw: raw("workloads"), ProvidersRaw: raw("providers")})
	w.api.VPNSvcBaseURL = "" // its calls go to billing's address with another base
	w.api.Workspaces = &stubWorkspaceClient{}
	w.says["identity GET /internal/v1/keys/to-end"] = `200 {"keys":[]}`
	return w
}

// round lets one account come up, and gives what was asked between that and the next look for one.
func (w *world) round(due string) []string {
	w.t.Helper()
	const take = "identity POST /internal/v1/leavings/take"
	w.calls, w.says[take] = nil, "200 "+due
	ctx := context.Background()
	var in struct {
		UserID     uuid.UUID      `json:"user_id"`
		GivesUp    int64          `json:"gives_up"`
		Begun      bool           `json:"begun"`
		Erased     bool           `json:"erased"`
		Workspaces []ownWorkspace `json:"workspaces"`
	}
	if err := json.Unmarshal([]byte(due), &in); err != nil {
		w.t.Fatal(err)
	}
	if step, err := w.api.leave(ctx, in.UserID, in.Workspaces, in.GivesUp, in.Begun, in.Erased); err != nil {
		w.calls = append(w.calls, "failed at "+step)
	}
	return w.calls
}

const (
	leaver    = "11111111-1111-4111-8111-111111111111"
	leaverOwn = "22222222-2222-4222-8222-222222222222"
	leaverMac = "33333333-3333-4333-8333-333333333333"
	theirKey  = "44444444-4444-4444-8444-444444444444"
)

// The steps of an account that goes: what comes before the point of no return, what after it, and
// that a step which fails stops the ones behind it.
func TestLeavingStepByStep(t *testing.T) {
	const (
		in    = `{"user_id":"` + leaver + `","workspace_ids":["` + leaverOwn + `"]}`
		look  = "billing POST /v1/accounts/open " + in
		begin = "identity POST /internal/v1/leavings/" + leaver + "/begin"
		erase = "identity POST /internal/v1/leavings/" + leaver + "/erase"
		gone  = "identity DELETE /internal/v1/leavings/" + leaver
	)
	hold := func(why string) string {
		return "identity POST /internal/v1/leavings/" + leaver + `/hold {"why":"` + why + `"}`
	}
	stop := []string{
		"billing POST /v1/accounts/close " + in,
		"identity GET /internal/v1/keys/to-end",
		"billing POST /v1/vpn/customers/" + leaver + `/sessions/terminate-all {"reason":"account_deleted"}`,
		"billing POST /v1/vpn/customers/" + leaverOwn + `/sessions/terminate-all {"reason":"account_deleted"}`,
		"builds DELETE /internal/v1/workspaces/" + leaverOwn,
		"workloads DELETE /internal/v1/workspaces/" + leaverOwn,
		"providers DELETE /internal/v1/owners/" + leaver,
		"workloads POST /internal/v1/providers/" + leaverMac + "/release",
	}
	due := func(more string) string {
		return `{"user_id":"` + leaver + `","gives_up":5,` + more + `"workspaces":[{"id":"` + leaverOwn + `"}]}`
	}
	nothing := `200 {"orders":0,"topups":0,"payouts":0,"subscription":false,"balance":"3","earned":"2"}`
	for name, c := range map[string]struct {
		due  string
		says map[string]string
		want []string
	}{
		"all is well":          {due(""), nil, slices.Concat([]string{look, begin}, stop, []string{erase})},
		"it has begun before":  {due(`"begun":true,`), nil, slices.Concat(stop, []string{erase})},
		"the last look":        {due(`"begun":true,"erased":true,`), nil, slices.Concat(stop, []string{gone})},
		"something runs":       {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"orders":1,"balance":"0","earned":"0"}`}, []string{look, hold("orders")}},
		"money comes in":       {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"topups":1,"balance":"0","earned":"0"}`}, []string{look, hold("topups")}},
		"money goes out":       {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"payouts":1,"balance":"0","earned":"0"}`}, []string{look, hold("payouts")}},
		"a card is charged":    {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"subscription":true,"balance":"0","earned":"0"}`}, []string{look, hold("subscription")}},
		"more than given up":   {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"balance":"3","earned":"3"}`}, []string{look, hold("balance")}},
		"somebody has joined":  {due(""), map[string]string{"identity POST /internal/v1/leavings/" + leaver + "/begin": `409 {"code":"others_in_team"}`}, []string{look, begin, hold("others_in_team")}},
		"kept a moment ago":    {due(""), map[string]string{"identity POST /internal/v1/leavings/" + leaver + "/begin": `404 {"code":"not_found"}`}, []string{look, begin, "failed at begin"}},
		"billing is away":      {due(""), map[string]string{"billing POST /v1/accounts/open": `503 `}, []string{look, "failed at look"}},
		"billing has no door":  {due(""), map[string]string{"billing POST /v1/accounts/open": `404 404 page not found`}, []string{look, "failed at look"}},
		"the builds are away":  {due(`"begun":true,`), map[string]string{"builds DELETE /internal/v1/workspaces/" + leaverOwn: `503 `}, slices.Concat(stop[:5], []string{"failed at stop"})},
		"the machines go last": {due(`"begun":true,`), map[string]string{"providers DELETE /internal/v1/owners/" + leaver: `503 `}, slices.Concat(stop[:7], []string{"failed at stop"})},
	} {
		w := newWorld(t)
		w.api.VPNSvcBaseURL = w.api.Clients.BillingRaw.BaseURL
		w.says["billing POST /v1/accounts/open"] = nothing
		w.says["providers DELETE /internal/v1/owners/"+leaver] = `200 {"machines":["` + leaverMac + `"]}`
		for call, answer := range c.says {
			w.says[call] = answer
		}
		if got := w.round(c.due); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
	w := newWorld(t)
	if got := w.round(`{"begun":true}`); !slices.Equal(got, []string{"failed at stop"}) {
		t.Errorf("nobody: %q", got)
	}
}

// What a person asks and hears at the website.
func TestLeavingAsked(t *testing.T) {
	const user, path = "/internal/v1/users/" + leaver + "/leaving", "/api/v1/me/leaving"
	w := newWorld(t)
	call := func(method, body string, signedIn time.Duration) (int, string) {
		c := &auth.Claims{SignedInAt: time.Now().Add(-signedIn)}
		c.Subject = leaver
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		w.calls = nil
		w.api.Leaving(rec, r.WithContext(auth.NewContextForTesting(r.Context(), c)))
		return rec.Code, rec.Body.String()
	}
	w.says["identity GET "+user] = `200 {"leaving":null,"workspaces":[{"id":"` + leaverOwn + `","name":"Lab","others":1}]}`
	w.says["identity POST "+user] = `201 {"ends_at":"2027-01-03T10:00:00Z"}`
	w.says["billing POST /v1/accounts/open"] = `200 {"balance":"9007199254740993","earned":"2"}`
	for _, c := range []struct {
		name, method, body string
		signedIn           time.Duration
		status             int
		has                string
		asked              bool
	}{
		{"reads", "GET", "", time.Hour, 200, `"balance":"9007199254740993"`, false},
		{"reads who else is there", "GET", "", time.Hour, 200, `"others":1`, false},
		{"an open computer", "POST", `{"gives_up":"9007199254740995"}`, time.Hour, 403, "sign_in_again", false},
		{"gives nothing up", "POST", `{"gives_up":"0"}`, time.Minute, 409, `"balance"`, false},
		{"without a word about it", "POST", `{}`, time.Minute, 409, `"balance"`, false},
		{"gives less up", "POST", `{"gives_up":"9007199254740994"}`, time.Minute, 409, `"balance"`, false},
		{"no number", "POST", `{"gives_up":"-1"}`, time.Minute, 400, "bad_request", false},
		{"for somebody else", "POST", `{"gives_up":"0","user_id":"x"}`, time.Minute, 400, "bad_request", false},
		{"gives it up", "POST", `{"gives_up":"9007199254740995"}`, time.Minute, 201, `"ends_at"`, true},
		{"keeps it", "DELETE", "", time.Hour, 204, "", false},
	} {
		status, body := call(c.method, c.body, c.signedIn)
		if status != c.status || !strings.Contains(body, c.has) {
			t.Errorf("%s: %d %s, want %d with %s", c.name, status, body, c.status, c.has)
		}
		if asked := slices.Contains(w.calls, "identity POST "+user+` {"gives_up":9007199254740995}`); asked != c.asked {
			t.Errorf("%s: asked %t: %q", c.name, asked, w.calls)
		}
	}
	w.says["identity DELETE "+user] = `409 {"code":"has_begun","message":"too late"}`
	if status, body := call("DELETE", "", time.Hour); status != 409 || !strings.Contains(body, "has_begun") {
		t.Errorf("too late: %d %s", status, body)
	}
	w.says["identity POST "+user] = `409 {"code":"others_in_team","message":"others"}`
	if status, body := call("POST", `{"gives_up":"9007199254740995"}`, 0); status != 409 || !strings.Contains(body, "others_in_team") {
		t.Errorf("others: %d %s", status, body)
	}
	w.says["billing POST /v1/accounts/open"] = `404 404 page not found`
	if status, _ := call("POST", `{"gives_up":"0"}`, 0); status != 503 {
		t.Errorf("a billing-svc without this door: %d", status)
	}
}

// A key goes with its maker, and one whose maker nobody has written down is never given out.
func TestKeysGoWithTheirMaker(t *testing.T) {
	w := newWorld(t)
	keys := w.api.APIKeyStore.(*MemoryAPIKeyStore)
	team := &roles{}
	w.api.Workspaces = team
	ws := uuid.MustParse(leaverOwn)
	do := func(h http.HandlerFunc, method, route, path, body string) (int, string) {
		w.calls = nil
		r := chi.NewRouter()
		r.Method(method, route, h)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, withAuth(httptest.NewRequest(method, path, strings.NewReader(body))))
		return rec.Code, rec.Body.String()
	}
	create := func() (int, string) {
		return do(w.api.CreateAPIKey, "POST", "/keys", "/keys", `{"workspace_id":"`+leaverOwn+`","label":"ci"}`)
	}
	count := func() int {
		list, _ := keys.List(context.Background(), ws)
		return len(list)
	}
	team.role = identityv1.Role_ROLE_READ_ONLY
	if status, body := create(); status != 403 || !strings.Contains(body, "owner_or_admin_only") || count() != 0 {
		t.Errorf("a member who only looks: %d %s, %d keys", status, body, count())
	}
	team.role = identityv1.Role_ROLE_ADMIN
	for answer, want := range map[string]int{`403 {"code":"permission_denied"}`: 403, `503 `: 503, `404 no such page`: 503} {
		w.says["identity POST /internal/v1/keys"] = answer
		if status, body := create(); status != want || count() != 0 || strings.Contains(body, "iog_") {
			t.Errorf("identity-svc says %q: %d %s, %d keys", answer, status, body, count())
		}
	}
	delete(w.says, "identity POST /internal/v1/keys")
	status, body := create()
	var made APIKey
	if err := json.Unmarshal([]byte(body), &made); err != nil || status != 201 || count() != 1 {
		t.Fatalf("%d %s, %v", status, body, err)
	}
	if want := `identity POST /internal/v1/keys {"id":"` + made.ID.String() + `","workspace_id":"` + leaverOwn + `","maker":"` + fakeUserID + `"}`; !slices.Equal(w.calls, []string{want}) {
		t.Errorf("written down: %q", w.calls)
	}

	toEnd := "identity GET /internal/v1/keys/to-end?workspace=" + leaverOwn
	remove := func() (int, string) {
		return do(w.api.RemoveMember, "DELETE", "/w/{id}/m/{userID}", "/w/"+leaverOwn+"/m/"+leaver, "")
	}
	w.says[toEnd] = "503 "
	if status, body := remove(); status != 202 || !strings.Contains(body, "end_soon") || count() != 1 {
		t.Errorf("identity-svc is away: %d %s, %d keys", status, body, count())
	}
	// One that is no more, and this one.
	w.says[toEnd] = `200 {"keys":[{"id":"` + theirKey + `","workspace_id":"` + leaverOwn + `"},{"id":"` + made.ID.String() + `","workspace_id":"` + leaverOwn + `"}]}`
	if status, body := remove(); status != 204 || count() != 0 {
		t.Errorf("%d %s, %d keys", status, body, count())
	}
	if want := []string{toEnd, "identity DELETE /internal/v1/keys/" + theirKey, "identity DELETE /internal/v1/keys/" + made.ID.String()}; !slices.Equal(w.calls, want) {
		t.Errorf("%q", w.calls)
	}
	w.calls = nil
	if status, _ := do(w.api.UpdateMemberRole, "PATCH", "/w/{id}/m/{userID}", "/w/"+leaverOwn+"/m/"+leaver, `{"role":"READ_ONLY"}`); status != 200 || len(w.calls) == 0 || w.calls[0] != toEnd {
		t.Errorf("a lower role: %d, %q", status, w.calls)
	}

	// Somebody at an open computer closes no workspace.
	if status, body := do(w.api.DeleteWorkspace, "DELETE", "/w/{id}", "/w/"+leaverOwn, ""); status != 403 || !strings.Contains(body, "sign_in_again") || team.lastDelReq != nil {
		t.Errorf("a workspace: %d %s", status, body)
	}
}

// Who is asked in and who answers goes on to identity-svc with the person's own id, and nothing
// else of the path does.
func TestInvitationsArePassedOn(t *testing.T) {
	w := newWorld(t)
	r := chi.NewRouter()
	r.HandleFunc("/workspaces/{id}/invitations", w.api.Invitations)
	r.HandleFunc("/workspaces/{id}/invitations/{invitation}", w.api.Invitations)
	r.HandleFunc("/invitations", w.api.Invitations)
	r.HandleFunc("/invitations/{invitation}", w.api.Invitations)
	team := "/workspaces/" + leaverOwn + "/invitations"
	for _, c := range []struct {
		method, path, body string
		status             int
		call               string
	}{
		{"GET", team, "", 204, "identity GET /v1" + team},
		{"POST", team, `{"user_email":"a@example.org"}`, 204, "identity POST /v1" + team + ` {"user_email":"a@example.org"}`},
		{"DELETE", team + "/" + theirKey, "", 204, "identity DELETE /v1" + team + "/" + theirKey},
		{"GET", "/invitations", "", 204, "identity GET /v1/invitations"},
		{"POST", "/invitations/" + theirKey, "", 204, "identity POST /v1/invitations/" + theirKey},
		{"DELETE", "/invitations/..%2Fme", "", 400, ""},
	} {
		w.calls = nil
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, withAuth(httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))))
		if rec.Code != c.status || strings.Join(w.calls, "") != c.call {
			t.Errorf("%s %s: %d %q", c.method, c.path, rec.Code, w.calls)
		}
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/invitations", nil))
	if rec.Code != 401 {
		t.Errorf("nobody: %d", rec.Code)
	}
}

// roles says which role the caller has.
type roles struct {
	stubWorkspaceClient
	role identityv1.Role
}

func (s *roles) GetWorkspace(context.Context, *identityv1.GetWorkspaceRequest) (*identityv1.GetWorkspaceResponse, error) {
	return &identityv1.GetWorkspaceResponse{CallerRole: s.role}, nil
}

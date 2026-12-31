package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

// world is every service that an account has something in. It writes down what it is asked, in
// order, and answers as says has it; a path without an answer says 204.
type world struct {
	t     *testing.T
	api   *API
	calls []string
	says  map[string]string // "DELETE /path" -> "409 {…}"
	// telemetry is the address of telemetry-svc, which an installation may have or not.
	telemetry string
	// programs is program-gateway, which an installation may have or not.
	programs clients.IdentityRawForwarder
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
		WorkloadsRaw: raw("workloads"), ProvidersRaw: raw("providers"),
		ProvidersRegistration: staticRegistration(&providersv1.Provider{Id: &commonv1.UUID{Value: leaverMac}})})
	w.api.VPNSvcBaseURL = "" // its calls go to billing's address with another base
	w.telemetry, w.programs = raw("telemetry").BaseURL, raw("programs")
	w.api.Workspaces = &stubWorkspaceClient{}
	w.says["identity GET /internal/v1/keys/to-end"] = `200 {"keys":[]}`
	return w
}

// round lets one account come up, and gives what was asked between that and the next look for one.
func (w *world) round(due string) []string {
	w.t.Helper()
	const take = "identity POST /internal/v1/leavings/take"
	w.calls, w.says[take] = nil, "200 "+due
	who := asDue(w.t, due)
	if step, err := w.api.leave(context.Background(), who); err != nil {
		w.calls = append(w.calls, "failed at "+step)
	}
	return w.calls
}

func asDue(t *testing.T, text string) (who due) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), &who); err != nil {
		t.Fatal(err)
	}
	return who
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
		runs  = "builds GET /internal/v1/owners/" + leaver + "/running?provider=" + leaverMac
		look  = "billing POST /v1/accounts/open " + in
		begin = "identity POST /internal/v1/leavings/" + leaver + "/begin"
		erase = "identity POST /internal/v1/leavings/" + leaver + "/erase"
		gone  = "identity DELETE /internal/v1/leavings/" + leaver
	)
	hold := func(why string) string {
		return "identity POST /internal/v1/leavings/" + leaver + `/hold {"why":"` + why + `"}`
	}
	ready := []string{"workloads GET /readyz", "providers GET /readyz", "builds GET /readyz", "billing GET /readyz", "programs GET /readyz", "telemetry GET /readyz"}
	stop := []string{
		"billing POST /v1/accounts/close " + in,
		"identity GET /internal/v1/keys/to-end",
		"billing POST /v1/vpn/customers/" + leaver + `/sessions/terminate-all {"reason":"account_deleted"}`,
		"billing POST /v1/vpn/customers/" + leaverOwn + `/sessions/terminate-all {"reason":"account_deleted"}`,
		"programs DELETE /internal/v1/owners/" + leaver + "/vpn",
		"billing DELETE /internal/v1/vpn/accounts/" + leaver,
		"builds DELETE /internal/v1/workspaces/" + leaverOwn,
		"workloads DELETE /internal/v1/workspaces/" + leaverOwn,
		"builds DELETE /internal/v1/people/" + leaver,
		"workloads DELETE /internal/v1/people/" + leaver,
		`telemetry POST /internal/v1/people/forget {"mails":["zoe@example.org"]}`,
		"providers DELETE /internal/v1/owners/" + leaver,
		"workloads POST /internal/v1/providers/" + leaverMac + "/release",
	}
	due := func(more string) string {
		return `{"user_id":"` + leaver + `","gives_up":5,` + more + `"mails":["zoe@example.org"],"workspaces":[{"id":"` + leaverOwn + `"}]}`
	}
	// At the last look identity-svc has forgotten the addresses.
	last := slices.Delete(slices.Clone(stop), 10, 11)
	nothing := `200 {"orders":0,"topups":0,"payouts":0,"subscription":false,"balance":"3","earned":"2"}`
	for name, c := range map[string]struct {
		due  string
		says map[string]string
		want []string
	}{
		"all is well":          {due(""), nil, slices.Concat([]string{runs, look}, ready, []string{begin}, stop, []string{erase})},
		"it has begun before":  {due(`"begun":true,`), nil, slices.Concat(stop, []string{erase})},
		"the last look":        {strings.Replace(due(`"begun":true,"erased":true,`), `"zoe@example.org"`, "", 1), nil, slices.Concat(last, []string{gone})},
		"one is away":          {due(""), map[string]string{"providers GET /readyz": `503 `}, slices.Concat([]string{runs, look}, ready[:2], []string{"failed at look"})},
		"a key is left":        {due(`"begun":true,`), map[string]string{"identity POST /internal/v1/leavings/" + leaver + "/erase": `409 {"code":"keys_left"}`}, slices.Concat(stop, []string{erase, "failed at erased"})},
		"a link of theirs":     {due(`"begun":true,`), map[string]string{"builds DELETE /internal/v1/people/" + leaver: `503 `}, slices.Concat(stop[:9], []string{"failed at stop"})},
		"something runs":       {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"orders":1,"balance":"0","earned":"0"}`}, []string{runs, look, hold("orders")}},
		"money comes in":       {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"topups":1,"balance":"0","earned":"0"}`}, []string{runs, look, hold("topups")}},
		"money goes out":       {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"payouts":1,"balance":"0","earned":"0"}`}, []string{runs, look, hold("payouts")}},
		"a card is charged":    {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"subscription":true,"balance":"0","earned":"0"}`}, []string{runs, look, hold("subscription")}},
		"more than given up":   {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"balance":"3","earned":"3"}`}, []string{runs, look, hold("balance")}},
		"somebody has joined":  {due(""), map[string]string{"identity POST /internal/v1/leavings/" + leaver + "/begin": `409 {"code":"others_in_team"}`}, slices.Concat([]string{runs, look}, ready, []string{begin, hold("others_in_team")})},
		"kept a moment ago":    {due(""), map[string]string{"identity POST /internal/v1/leavings/" + leaver + "/begin": `404 {"code":"not_found"}`}, slices.Concat([]string{runs, look}, ready, []string{begin, "failed at begin"})},
		"billing is away":      {due(""), map[string]string{"billing POST /v1/accounts/open": `503 `}, []string{runs, look, "failed at look"}},
		"billing has no door":  {due(""), map[string]string{"billing POST /v1/accounts/open": `404 404 page not found`}, []string{runs, look, "failed at look"}},
		"the builds are away":  {due(`"begun":true,`), map[string]string{"builds DELETE /internal/v1/workspaces/" + leaverOwn: `503 `}, slices.Concat(stop[:7], []string{"failed at stop"})},
		"the machines go last": {due(`"begun":true,`), map[string]string{"providers DELETE /internal/v1/owners/" + leaver: `503 `}, slices.Concat(stop[:12], []string{"failed at stop"})},

		// What a computer works on for others is earned when that is over. It is asked before billing-svc: what
		// ends in between stands there.
		"a computer works":    {due(""), map[string]string{runs: `200 {"running":[{"charged":"9","own":true},{"charged":"0","own":false},{"charged":"7","own":false}]}`}, []string{runs, look, hold("working")}},
		"it does so for them": {due(""), map[string]string{runs: `200 {"running":[{"charged":"0","own":true}]}`}, slices.Concat([]string{runs, look}, ready, []string{begin}, stop, []string{erase})},
		"it answers for AI":   {due(""), map[string]string{"billing POST /v1/accounts/open": `200 {"calls":1,"balance":"0","earned":"0"}`}, []string{runs, look, hold("working")}},
		"nobody knows that":   {due(""), map[string]string{runs: `503 `}, []string{runs, "failed at look"}},
	} {
		w := newWorld(t)
		w.api.VPNSvcBaseURL, w.api.TelemetrySvcURL = w.api.Clients.BillingRaw.BaseURL, w.telemetry
		w.api.Clients.ProgramsRaw = w.programs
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
	// One that is no more, and this one. identity-svc is asked again until it names no new one.
	w.says[toEnd] = `200 {"keys":[{"id":"` + theirKey + `","workspace_id":"` + leaverOwn + `"},{"id":"` + made.ID.String() + `","workspace_id":"` + leaverOwn + `"}]}`
	if status, body := remove(); status != 204 || count() != 0 {
		t.Errorf("%d %s, %d keys", status, body, count())
	}
	if want := []string{toEnd, "identity DELETE /internal/v1/keys/" + theirKey, "identity DELETE /internal/v1/keys/" + made.ID.String(), toEnd}; !slices.Equal(w.calls, want) {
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

// A workspace that is closed is out of reach for its owner too. So it is closed only when nothing runs in it for its
// balance, and nothing is left there. What the person has earned is not in it.
func TestAWorkspaceClosesWhenItIsEmpty(t *testing.T) {
	const opened = "billing POST /v1/accounts/open"
	for name, c := range map[string]struct {
		role   identityv1.Role
		open   string
		status int
		has    string
	}{
		"a program runs":        {identityv1.Role_ROLE_OWNER, `200 {"orders":1,"balance":"0","earned":"0"}`, 409, `"orders"`},
		"a payment comes in":    {identityv1.Role_ROLE_OWNER, `200 {"topups":1,"balance":"0","earned":"0"}`, 409, `"topups"`},
		"a card is charged":     {identityv1.Role_ROLE_OWNER, `200 {"subscription":true,"balance":"0","earned":"0"}`, 409, `"subscription"`},
		"tokens are left":       {identityv1.Role_ROLE_OWNER, `200 {"balance":"5","earned":"0"}`, 409, `"balance"`},
		"nobody knows":          {identityv1.Role_ROLE_OWNER, `503 `, 503, ""},
		"it is empty":           {identityv1.Role_ROLE_OWNER, `200 {"payouts":1,"balance":"0","earned":"9"}`, 204, ""},
		"it is no owner's call": {identityv1.Role_ROLE_ADMIN, `200 {"orders":1,"balance":"5","earned":"0"}`, 204, ""}, // identity-svc refuses it
	} {
		w := newWorld(t)
		team := &stubWorkspaceClient{getResp: &identityv1.GetWorkspaceResponse{CallerRole: c.role}}
		w.api.Workspaces, w.says[opened] = team, c.open
		claims := &auth.Claims{SignedInAt: time.Now()}
		claims.Subject = leaver
		req := httptest.NewRequest("DELETE", "/w/"+leaverOwn, nil)
		mux, rec := chi.NewRouter(), httptest.NewRecorder()
		mux.Delete("/w/{id}", w.api.DeleteWorkspace)
		mux.ServeHTTP(rec, req.WithContext(auth.NewContextForTesting(req.Context(), claims)))
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.has) || (team.lastDelReq != nil) != (c.status == 204) {
			t.Errorf("%s: %d %s, closed: %t", name, rec.Code, rec.Body, team.lastDelReq != nil)
		}
		if asked := slices.Contains(w.calls, opened+` {"user_id":"`+leaver+`","workspace_ids":["`+leaverOwn+`"]}`); asked != (c.role == identityv1.Role_ROLE_OWNER) {
			t.Errorf("%s: asked %q", name, w.calls)
		}
	}
}

// With 1,200 keys to end, of which identity-svc names 500 at a time, all of them end in one call. One that
// does not end stops none of the others, and the call says so.
func TestKeysEndUntilNoneIsLeft(t *testing.T) {
	const stuck = 7
	for _, one := range []bool{false, true} {
		w := newWorld(t)
		keys := &counted{ended: map[uuid.UUID]bool{}}
		w.api.APIKeyStore = keys
		var left []madeKey
		for range 1200 {
			left = append(left, madeKey{uuid.New(), uuid.MustParse(leaverOwn)})
		}
		if one {
			keys.never = left[stuck].ID
		}
		identity := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(rw).Encode(map[string]any{"keys": left[:min(500, len(left))]})
				return
			}
			id := uuid.MustParse(strings.TrimPrefix(r.URL.Path, "/internal/v1/keys/"))
			if !keys.ended[id] {
				t.Errorf("identity-svc forgets %s, which still works", id)
			}
			left = slices.DeleteFunc(left, func(k madeKey) bool { return k.ID == id })
			rw.WriteHeader(http.StatusNoContent)
		}))
		defer identity.Close()
		w.api.Clients.IdentityRaw.BaseURL = identity.URL
		want := 1200
		if one {
			want--
		}
		if err := w.api.endKeys(t.Context(), uuid.Nil); (err != nil) != one || len(keys.ended) != want || len(left) != 1200-want {
			t.Errorf("one does not end %t: %d of 1200 have ended, %d are left, %v", one, len(keys.ended), len(left), err)
		}
	}
}

// counted remembers which keys have ended. One of them never does.
type counted struct {
	MemoryAPIKeyStore
	ended map[uuid.UUID]bool
	never uuid.UUID
}

func (c *counted) End(_ context.Context, id uuid.UUID) error {
	if id == c.never {
		return errors.New("billing-svc does not answer")
	}
	c.ended[id] = true
	return nil
}

// A list says of a key whether somebody is known who has made it.
func TestKeysWithoutAMaker(t *testing.T) {
	w := newWorld(t)
	ws := uuid.MustParse(leaverOwn)
	old, err := w.api.APIKeyStore.Create(t.Context(), ws, uuid.New(), NewKey{Label: "old"})
	if err != nil {
		t.Fatal(err)
	}
	made, err := w.api.APIKeyStore.Create(t.Context(), ws, uuid.New(), NewKey{Label: "new"})
	if err != nil {
		t.Fatal(err)
	}
	for answer, want := range map[string]map[uuid.UUID]bool{
		`200 {"keys":["` + made.ID.String() + `"]}`: {old.ID: true, made.ID: false},
		`503 `: {old.ID: false, made.ID: false}, // nobody knows, so nothing is said
	} {
		w.says["identity GET /internal/v1/keys/made?workspace="+leaverOwn] = answer
		rec := httptest.NewRecorder()
		w.api.ListAPIKeys(rec, withAuth(httptest.NewRequest("GET", "/api-keys?workspace_id="+leaverOwn, nil)))
		var got struct{ Keys []APIKey }
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 || len(got.Keys) != 2 {
			t.Fatalf("%d %s, %v", rec.Code, rec.Body, err)
		}
		for _, k := range got.Keys {
			if k.NoMaker != want[k.ID] {
				t.Errorf("identity-svc says %q: %s has no maker: %t", answer, k.Label, k.NoMaker)
			}
		}
	}
}

// A sign-in outlives the account. Whoever is gone changes nothing and reads nothing, and is not asked about
// at each call. While identity-svc is away the last answer counts for some minutes.
func TestStillHere(t *testing.T) {
	w := newWorld(t)
	now := time.Now()
	w.api.people.now = func() time.Time { return now }
	ask := "identity GET /internal/v1/users/" + fakeUserID + "/gone"
	served := 0
	h := w.api.StillHere(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
	for _, c := range []struct {
		what   string
		later  time.Duration
		says   string
		method string
		status int
		asked  int
	}{
		{"nobody knows yet, and it is away", 0, "503 ", "POST", 503, 1},
		{"but they can read", 0, "503 ", "GET", 200, 1},
		{"here", 0, `200 {"gone":false}`, "POST", 200, 1},
		{"a moment later", 20 * time.Second, `200 {"gone":true}`, "POST", 200, 0},
		{"it is away", 2 * time.Minute, "503 ", "DELETE", 200, 1},
		{"for a longer time", 3 * time.Minute, "503 ", "DELETE", 503, 1},
		{"a version without this door", 0, "404 404 page not found", "PUT", 200, 1},
		{"gone", 0, `200 {"gone":true}`, "POST", 401, 1},
		{"gone, and reads", 0, `200 {"gone":true}`, "GET", 401, 1},
	} {
		now = now.Add(c.later)
		w.calls, w.says[ask], served = nil, c.says, 0
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, withAuth(httptest.NewRequest(c.method, "/", nil)))
		if rec.Code != c.status || (served == 1) != (c.status == 200) || len(w.calls) != c.asked {
			t.Errorf("%s: %d %s, served %d times, asked %q", c.what, rec.Code, rec.Body, served, w.calls)
		}
	}
	// Who is not signed in is no business of it.
	w.calls = nil
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != 200 || len(w.calls) != 0 {
		t.Errorf("nobody: %d, %q", rec.Code, w.calls)
	}
	// It does not grow for ever.
	for range herePeople + 5 {
		w.api.people.note(uuid.New())
	}
	if n := len(w.api.people.here); n > herePeople {
		t.Errorf("%d people are remembered", n)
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

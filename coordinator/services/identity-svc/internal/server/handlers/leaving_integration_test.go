//go:build integration

package handlers

import (
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

// sevenDaysLater is when the time of everybody has come.
func (e *aTeam) sevenDaysLater() {
	e.Helper()
	if _, err := e.pool.Exec(e.Context(), `UPDATE leavings SET ends_at = now() - interval '1 second', next_at = now() - interval '1 second'`); err != nil {
		e.Fatal(err)
	}
}

// goes takes somebody to the point from which there is no way back.
func (e *aTeam) goes(who uuid.UUID) {
	e.Helper()
	if _, err := e.st.Leave(e.Context(), who, LeavingAfter, 0); err != nil {
		e.Fatal(err)
	}
	e.sevenDaysLater()
	if err := e.st.Begin(e.Context(), who); err != nil {
		e.Fatal(err)
	}
}

// Somebody with 620 keys goes. While one of them is not ended nobody is forgotten, and whoever asks
// until there is none ends them all.
func TestLeaving_NoKeyIsLeft(t *testing.T) {
	e := newTeam(t)
	ctx := t.Context()
	own := e.workspace(e.bob)
	keys := map[uuid.UUID]bool{}
	for i := range 620 {
		k := store.MadeKey{ID: uuid.New(), WorkspaceID: e.ws}
		if i%10 == 0 {
			k.WorkspaceID = own
		}
		if err := e.st.NoteKey(ctx, k, e.bob); err != nil {
			t.Fatal(err)
		}
		keys[k.ID] = true
	}
	e.goes(e.bob)
	rounds := 0
	for ; ; rounds++ {
		some, err := e.st.KeysToEnd(ctx, uuid.Nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(some) == 0 {
			break
		}
		e.is("forgotten with keys left", e.st.Erase(ctx, e.bob), store.ErrKeysLeft)
		for _, k := range some {
			delete(keys, k.ID)
			e.is("ended", e.st.KeyEnded(ctx, k.ID), nil)
		}
	}
	if len(keys) != 0 || rounds != 2 {
		t.Errorf("%d keys were never named, in %d rounds", len(keys), rounds)
	}
	e.is("forgotten", e.st.Erase(ctx, e.bob), nil)
}

// The way of somebody who leaves, step by step, and each step a second time.
func TestLeaving(t *testing.T) {
	e := newTeam(t)
	ctx := t.Context()
	leave := func(user uuid.UUID) error {
		_, err := e.st.Leave(ctx, user, LeavingAfter, 7)
		return err
	}
	due := func() *store.Due {
		t.Helper()
		d, err := e.st.TakeDue(ctx, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	e.is("ann has a team", leave(e.ann), store.ErrOthersInTeam)
	e.is("nobody", leave(uuid.New()), store.ErrNotFound)
	e.is("bob keeps what he never gave up", e.st.Keep(ctx, e.bob), nil)

	e.is("bob asks", leave(e.bob), nil)
	l, _, err := e.st.LeavingOf(ctx, e.bob)
	if err != nil || l == nil || l.GivesUp != 7 || l.Begun || l.EndsAt.Sub(l.AskedAt) != LeavingAfter {
		t.Fatalf("%+v, %v", l, err)
	}
	e.is("bob asks again", leave(e.bob), nil)
	if again, _, _ := e.st.LeavingOf(ctx, e.bob); !again.EndsAt.Equal(l.EndsAt) {
		t.Errorf("the seven days began again: %v, %v", again.EndsAt, l.EndsAt)
	}
	if d := due(); d != nil {
		t.Errorf("%+v on the first day", d)
	}
	e.is("too early", e.st.Begin(ctx, e.bob), store.ErrNotFound)
	if e.count(`users WHERE deleted_at IS NOT NULL`) != 0 || e.count(`workspace_members WHERE user_id = $1`, e.bob) != 1 {
		t.Error("something was ended before its time")
	}
	e.is("bob changes his mind", e.st.Keep(ctx, e.bob), nil)
	e.sevenDaysLater()
	if d := due(); d != nil {
		t.Errorf("%+v, and he has kept it", d)
	}
	e.is("begin after he kept it", e.st.Begin(ctx, e.bob), store.ErrNotFound)

	// This time for good. Of two who look at the same moment one gets it.
	own := e.workspace(e.bob)
	e.is("bob asks a third time", leave(e.bob), nil)
	e.sevenDaysLater()
	var mu sync.Mutex
	var got []*store.Due
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			d, err := e.st.TakeDue(ctx, time.Minute)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			} else if d != nil {
				got = append(got, d)
			}
		})
	}
	all.Wait()
	if len(got) == 1 && !slices.Equal(got[0].Mails, []string{"bob@example.org"}) {
		t.Errorf("his addresses: %q", got[0].Mails)
	}
	if len(got) != 1 || got[0].UserID != e.bob || got[0].GivesUp != 7 || len(got[0].Workspaces) != 1 || got[0].Workspaces[0].ID != own {
		t.Fatalf("%+v", got)
	}
	e.is("something is in the way", e.st.Hold(ctx, e.bob, "balance", time.Hour), nil)
	if l, _, _ := e.st.LeavingOf(ctx, e.bob); l.Held != "balance" {
		t.Errorf("%+v", l)
	}
	e.is("erase before it has begun", e.st.Erase(ctx, e.bob), store.ErrNotFound)

	// Somebody joins his workspace on the last day.
	e.join(own, e.bob, e.carol, "carol", store.RoleReadOnly)
	e.is("begin", e.st.Begin(ctx, e.bob), store.ErrOthersInTeam)
	e.is("carol goes", e.st.TakeOut(ctx, own, e.bob, e.carol), nil)
	for range 2 {
		e.is("begin", e.st.Begin(ctx, e.bob), nil)
	}
	e.is("too late", e.st.Keep(ctx, e.bob), store.ErrBegun)
	e.is("hold, too late", e.st.Hold(ctx, e.bob, "balance", time.Hour), store.ErrNotFound)
	if e.count(`workspace_members WHERE user_id = $1`, e.bob)+e.count(`workspaces WHERE owner_user_id = $1 AND deleted_at IS NULL`, e.bob) != 0 {
		t.Error("bob is still somewhere")
	}
	e.is("a workspace for nobody", e.st.CreateWorkspace(ctx, nil, &store.Workspace{OwnerUserID: e.bob, Name: "again"}), store.ErrNotFound)
	for range 2 {
		e.is("erase", e.st.Erase(ctx, e.bob), nil)
	}
	e.sevenDaysLater()
	if d := due(); d == nil || !d.Erased || len(d.Workspaces) != 1 || len(d.Mails) != 0 {
		t.Errorf("the last look: %+v", d)
	}
	e.is("gone", e.st.Gone(ctx, e.bob), nil)
	e.sevenDaysLater()
	if d := due(); d != nil {
		t.Errorf("%+v after the end", d)
	}
}

// While an owner leaves for good somebody says yes to an invitation, 30 times: either she is in the
// team and it stays, or it is closed and she is in no team that nobody owns.
func TestLeaving_WhileSomebodyJoins(t *testing.T) {
	e := newTeam(t)
	ctx := t.Context()
	both := map[bool]int{}
	for range 30 {
		if _, err := e.pool.Exec(ctx, `DELETE FROM leavings; UPDATE users SET deleted_at = NULL; DELETE FROM workspace_invites; DELETE FROM asked_in;
			DELETE FROM workspace_members; UPDATE workspaces SET deleted_at = now()`); err != nil {
			t.Fatal(err)
		}
		own := e.workspace(e.bob)
		id, err := e.ask(own, e.bob, "carol", store.RoleReadOnly)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.Leave(ctx, e.bob, LeavingAfter, 0); err != nil {
			t.Fatal(err)
		}
		e.sevenDaysLater()
		var yes, begun error
		var all sync.WaitGroup
		all.Go(func() { yes = e.st.Answer(ctx, e.carol, id, true) })
		all.Go(func() { begun = e.st.Begin(ctx, e.bob) })
		all.Wait()
		if (yes == nil) == (begun == nil) {
			t.Fatalf("she joins: %v, he goes: %v", yes, begun)
		}
		if n := e.count(`workspace_members m JOIN workspaces w ON w.id = m.workspace_id WHERE m.user_id = $1 AND w.deleted_at IS NOT NULL`, e.carol); n != 0 {
			t.Fatal("she is in a team that is closed")
		}
		both[yes == nil]++
	}
	t.Logf("she was first %d times, he %d times", both[true], both[false])
}

// Every table of this service that knows a person is empty of them at the end. A table that comes
// later fails here until somebody has thought about it.
func TestLeaving_NothingStays(t *testing.T) {
	e := newTeam(t)
	ctx := t.Context()
	const name, wallet, subject = "Zoe Example", "ZoeWa11et", "zoes-id-at-google"
	zoe := &store.User{PrimaryEmail: "zoe@example.org", DisplayName: name, PictureURL: "https://example.org/zoe.png"}
	if err := e.st.CreateUser(ctx, nil, zoe); err != nil {
		t.Fatal(err)
	}
	id := zoe.ID
	own := e.workspace(id)
	key := store.MadeKey{ID: uuid.New(), WorkspaceID: own}
	for sql, args := range map[string][]any{
		`INSERT INTO identifiers (user_id, kind, subject, email, verified) VALUES ($1, 'google', $2, 'zoe@example.org', true), ($1, 'magic_link', '', 'zoe.b@example.org', true)`: {id, subject},
		`INSERT INTO sessions (user_id, refresh_token_hash, ip, user_agent, expires_at, address) VALUES ($1, 'h', '192.0.2.7', $2, now() + interval '1 day', 'zoe@example.org')`:  {id, name},
		`INSERT INTO magic_link_tokens (token_hash, email, intent, expires_at) VALUES ('t', 'Zoe@example.org', 'signin', now())`:                                                  nil,
		`INSERT INTO merge_audit (primary_user_id, reason, matched_email, matched_via) VALUES ($1, 'r', 'zoe@example.org', 'v')`:                                                  {id},
		`INSERT INTO customer_wallet_bindings (user_id, wallet_address, wallet_provider) VALUES ($1, $2, 'phantom')`:                                                              {id, wallet},
		`INSERT INTO invited_addresses (address) VALUES ('zoe@example.org'), ('zoe.b@example.org')`:                                                                               nil,
		`INSERT INTO sign_in_codes (address, mailbox, browser) VALUES ('zoe+x@example.org', 'zoe@example.org', 'b')`:                                                              nil,
		`INSERT INTO removed_sign_ins (user_id, kind, subject) VALUES ($1, 'apple', $2)`:                                                                                          {id, subject},
		`INSERT INTO wishes (address, what) VALUES ('zoe.b@example.org', 'vpn')`:                                                                                                  nil,
		`INSERT INTO key_makers (key_id, workspace_id, user_id) VALUES ($1, $2, $3)`:                                                                                              {key.ID, own, id},
		`INSERT INTO mails (kind, event, about, user_id, address, ends_at, state, over_at) VALUES
			('ready', 'computer-1', 'computer-1', $1, '', now(), 'sent', now()),
			('silent', 'computer-1', 'computer-1', $1, '', now() + interval '1 day', 'waiting', NULL),
			('invited', 'x', 'invited', NULL, 'zoe@example.org', now(), 'unsure', now())`: {id},
		`INSERT INTO admin_acts (by, act, said) VALUES ($1, 'GET /people', '{}'), ($2, 'GET /people/' || $1::text, '{}')`: {id, e.ann},
		// She stands beside somebody else in these, or they are about somebody else who had her address.
		`INSERT INTO admin_acts (by, act, said) VALUES ($2, 'GET /network/connections customer=' || $1::text || ' machine=' || $3::text, '{}'),
			($2, 'POST /network customer=' || $3::text, jsonb_build_object('of', $1::text))`: {id, e.ann, e.ann},
		`INSERT INTO mails (kind, event, about, user_id, address, ends_at, state, over_at) VALUES ('ready', 'carol@', 'x', $1, 'zoe@example.org', now(), 'sent', now())`: {e.carol},
		`INSERT INTO magic_link_tokens (token_hash, email, intent, user_id, return_to, expires_at) VALUES ('u', 'zoe@example.org', 'merge', $1, '/carol@', now())`:       {e.carol},
		`UPDATE workspaces SET name = $2 WHERE id = $1`:                                                           {own, name + " — Personal"},
		`UPDATE users SET apple_sub_hash = '\x00', notification_prefs = '{"to":"zoe@example.org"}' WHERE id = $1`: {id},
	} {
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	e.join(e.ws, e.ann, id, "zoe", store.RoleAdmin)
	if _, err := e.ask(e.ws, id, "yan", store.RoleReadOnly); err == nil { // zoe's address was invited before
		if _, err = e.ask(own, id, "xiu", store.RoleReadOnly); err != nil {
			t.Fatal(err)
		}
	} else {
		t.Fatal(err)
	}
	if _, err := e.ask(e.workspace(e.carol), e.carol, "zoe.b", store.RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Ask(ctx, id, store.WantsSee, time.Now(), e.ann, "The mail came from zoe@example.org"); err != nil {
		t.Fatal(err)
	}
	// She has told us of misuse, and somebody else has told us of hers.
	report, err := e.st.NoteMisuse(ctx, store.Told{Arrived: time.Now(), Happened: time.Now(), Exit: netip.MustParseAddr("203.0.113.9"), Mail: "zoe.b@example.org", Says: "I am Zoe Example, and I got spam."}, e.ann)
	e.is("her report", err, nil)
	e.is("its end", e.st.EndMisuse(ctx, report, e.ann, store.Answered, "Zoe has our answer."), nil)
	about, err := e.st.NoteMisuse(ctx, store.Told{Arrived: time.Now(), Happened: time.Now(), Order: &own, Mail: "carol@example.org", Says: "It was carol@example.org who saw it."}, e.ann)
	e.is("a report about her", err, nil)
	e.is("she is stopped", e.st.CustomerStopped(ctx, about, e.ann, own, "Zoe Example sent spam."), nil)
	if _, err := e.st.Leave(ctx, id, LeavingAfter, 0); err != nil {
		t.Fatal(err)
	}
	marks := []string{id.String(), name, "zoe", wallet, subject, "192.0.2.7", "xiu@", "yan@"}
	nobody := map[string]string{
		"gone_addresses": "it has them from the last step on, as a hash",
		"admin_act_ends": "only how an act of admin_acts ended",
	}
	erasetest.Knows(t, e.pool, nobody, marks...)

	// The file that she gets when she asks what we keep has all of it, and nothing of the others.
	erasetest.Shows(t, e.pool, store.Kept, nobody, "key_makers.key_id")
	of, err := e.st.PersonOf(ctx, id)
	if err != nil || len(of.Workspaces) != 1 || len(of.Mails) != 2 {
		t.Fatalf("%+v, %v", of, err)
	}
	file := erasetest.Found(t, e.pool, store.Kept, of, e.ann.String(), e.carol.String(), "ann@", "carol@")
	for _, mark := range append(marks, "customer="+id.String()+" machine=(not shown)", "POST /network customer=(not shown)") {
		if mark != "yan@" && !strings.Contains(file, mark) { // yan got no invitation in the end
			t.Errorf("%q is not in the file", mark)
		}
	}

	e.sevenDaysLater()
	if err := e.st.Begin(ctx, id); err != nil {
		t.Fatal(err)
	}
	e.is("with a key", e.st.Erase(ctx, id), store.ErrKeysLeft)
	e.is("the key has ended", e.st.KeyEnded(ctx, key.ID), nil)
	if err := e.st.Erase(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := e.st.Gone(ctx, id); err != nil {
		t.Fatal(err)
	}
	erasetest.Forgotten(t, e.pool, map[string]string{
		"users":         id.String() + " records of payments name it, and it must never be somebody else's",
		"admin_acts":    id.String() + " who looked after ioGrid has to answer for it for a year; it names people by number only",
		"workspaces":    id.String() + " the same, for what the workspace has paid",
		"data_requests": id.String() + " it shows that she was erased, and when",
	}, marks...)
	all, err := e.st.RequestsOf(ctx, id)
	if err != nil || len(all) != 2 || all[0].State != store.Erased || all[1].State != store.Erased || all[0].Mail != nil {
		t.Errorf("the register after the end: %+v, %v", all, err)
	}
	if n := e.count(`workspace_members`); n != 4 { // ann, bob and carol, and carol in her own
		t.Errorf("%d memberships of the others", n)
	}

	// The website forgets who has gone, and never somebody whom only the website knows yet.
	unknown := func(want ...string) {
		t.Helper()
		got, err := e.st.Unknown(ctx, []string{"Zoe@example.org", "zoe.b@example.org", "ann@example.org", "nobody@example.org", "BOB@example.org"})
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("unknown: %q, %v, want %q", got, err, want)
		}
	}
	unknown("Zoe@example.org", "zoe.b@example.org")
	// The same mailbox is a new person here.
	again := e.person("zoe")
	if again == id {
		t.Error("the id was given to somebody again")
	}
	unknown("zoe.b@example.org")
	if _, err := e.pool.Exec(ctx, `UPDATE gone_addresses SET gone_at = now() - interval '31 days'`); err != nil {
		t.Fatal(err)
	}
	unknown()
	if n := e.count(`gone_addresses`); n != 0 {
		t.Errorf("%d addresses are kept for longer than 30 days", n)
	}
}

// The doors, for gateway-bff and the website alone.
func TestLeaving_TheDoors(t *testing.T) {
	e := newTeam(t)
	const token = "the-service-token"
	r := chi.NewRouter()
	api := New(nil, e.st, nil)
	api.MountLeaving(r, token, nil)
	api.MountKeys(r, token, nil)
	r.Post("/internal/v1/invited", api.InternalInvited(token, nil))
	if _, err := e.st.Invite(t.Context(), "bob@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO gone_addresses (sha256) VALUES (sha256('gone@example.org'))`); err != nil {
		t.Fatal(err)
	}
	key := uuid.New()
	if err := e.st.NoteKey(t.Context(), store.MadeKey{ID: key, WorkspaceID: e.ws}, e.bob); err != nil {
		t.Fatal(err)
	}
	session := `{"email":"bob@example.org","user":"` + e.bob.String() + `"}`
	call := func(method, path, body, bearer string) (int, string) {
		req := httptest.NewRequest(method, "/internal/v1"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+bearer)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	bob := "/users/" + e.bob.String() + "/leaving"
	his := "/leavings/" + e.bob.String()
	for _, c := range []struct {
		method, path, body string
		status             int
		has                string
	}{
		{"GET", bob, "", 200, `"leaving":null`},
		{"POST", bob, `{"gives_up":-1}`, 400, "invalid_argument"},
		{"POST", "/users/" + e.ann.String() + "/leaving", `{"gives_up":0}`, 409, "others_in_team"},
		{"POST", bob, `{"gives_up":3}`, 201, `"gives_up":3`},
		{"POST", "/leavings/take", "", 204, ""},
		{"POST", his + "/begin", "", 404, "not_found"},
		{"POST", his + "/hold", `{"why":"A sentence."}`, 400, "invalid_argument"},
		{"POST", his + "/hold", `{"why":"order"}`, 204, ""},
		{"GET", bob, "", 200, `"held":"order"`},
		{"DELETE", bob, "", 204, ""},
		{"GET", "/users/x/leaving", "", 400, "invalid_argument"},
		{"GET", "/users/x/gone", "", 400, "invalid_argument"},
		{"GET", "/users/" + e.bob.String() + "/gone", "", 200, `{"gone":false}`},
		{"GET", "/users/" + uuid.NewString() + "/gone", "", 200, `{"gone":false}`}, // an operator may have no account here
		{"POST", "/invited", session, 204, ""},
		{"GET", "/keys/made?workspace=" + e.ws.String(), "", 200, `{"keys":["` + key.String() + `"]}`},
		{"GET", "/keys/made?workspace=" + uuid.NewString(), "", 200, `{"keys":[]}`},
		{"GET", "/keys/made", "", 400, "invalid_argument"},
		{"POST", "/people/unknown", `{"mails":["ann@example.org","gone@example.org","x@example.org"]}`, 200, `{"unknown":["gone@example.org"]}`},
	} {
		if status, _ := call(c.method, c.path, c.body, "another"); status != 401 {
			t.Errorf("%s %s without the token: %d", c.method, c.path, status)
		}
		if status, body := call(c.method, c.path, c.body, token); status != c.status || !strings.Contains(body, c.has) {
			t.Errorf("%s %s: %d %s, want %d with %s", c.method, c.path, status, body, c.status, c.has)
		}
	}
	if status, _ := call("POST", bob, `{"gives_up":0}`, token); status != 201 {
		t.Fatal(status)
	}
	e.sevenDaysLater()
	for _, c := range []struct {
		method, path, body string
		status             int
		has                string
	}{
		{"POST", "/leavings/take", "", 200, `"user_id":"` + e.bob.String()},
		{"POST", his + "/begin", "", 204, ""},
		{"GET", "/users/" + e.bob.String() + "/gone", "", 200, `{"gone":true}`},
		// His address is invited anew, and the session of before does not become that of the new person.
		{"POST", "/invited", session, 403, `"gone"`},
		{"POST", "/invited", `{"email":"bob@example.org"}`, 204, ""},
		{"DELETE", bob, "", 409, "has_begun"},
		{"POST", his + "/erase", "", 409, "keys_left"},
		{"DELETE", "/keys/" + key.String(), "", 204, ""},
		{"POST", his + "/erase", "", 204, ""},
		{"DELETE", his, "", 204, ""},
		{"GET", "/users/" + e.bob.String() + "/gone", "", 200, `{"gone":true}`},
	} {
		if status, body := call(c.method, c.path, c.body, token); status != c.status || !strings.Contains(body, c.has) {
			t.Errorf("%s %s: %d %s, want %d with %s", c.method, c.path, status, body, c.status, c.has)
		}
	}
	if status, _ := call("GET", bob, "", token); status != 404 {
		t.Errorf("bob is still here: %d", status)
	}
}

//go:build integration

package handlers

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	authmw "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/server/middleware"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// aTeam is a workspace of ann with bob as admin and carol as a member who only looks.
type aTeam struct {
	*testing.T
	pool            *pgxpool.Pool
	st              *store.Store
	ws              uuid.UUID
	ann, bob, carol uuid.UUID
}

func newTeam(t *testing.T) *aTeam {
	pool, cleanup := pgFixture(t)
	t.Cleanup(cleanup)
	e := &aTeam{T: t, pool: pool, st: store.New(pool)}
	e.ann, e.bob, e.carol = e.person("ann"), e.person("bob"), e.person("carol")
	e.ws = e.workspace(e.ann)
	e.join(e.ws, e.ann, e.bob, "bob", store.RoleAdmin)
	e.join(e.ws, e.ann, e.carol, "carol", store.RoleReadOnly)
	return e
}

func (e *aTeam) person(name string) uuid.UUID {
	e.Helper()
	return seedUser(e.T, e.Context(), e.st, name+"@example.org")
}

func (e *aTeam) workspace(owner uuid.UUID) uuid.UUID {
	e.Helper()
	w := &store.Workspace{OwnerUserID: owner, Name: "a team"}
	if err := e.st.CreateWorkspace(e.Context(), nil, w); err != nil {
		e.Fatal(err)
	}
	return w.ID
}

func (e *aTeam) ask(ws, by uuid.UUID, name string, role store.Role) (uuid.UUID, error) {
	inv := &store.WorkspaceInvite{WorkspaceID: ws, InviteeEmail: name + "@example.org", Role: role, InvitedBy: by}
	err := e.st.AskIn(e.Context(), inv, teamLimits)
	return inv.ID, err
}

// opens is what an owner is told about a new invitation.
func (e *aTeam) opens(ws, by uuid.UUID, name string) bool {
	e.Helper()
	inv := &store.WorkspaceInvite{WorkspaceID: ws, InviteeEmail: name + "@example.org", Role: store.RoleReadOnly, InvitedBy: by}
	if err := e.st.AskIn(e.Context(), inv, teamLimits); err != nil {
		e.Fatalf("%s is asked in: %v", name, err)
	}
	return inv.Opens
}

func (e *aTeam) join(ws, by, who uuid.UUID, name string, role store.Role) {
	e.Helper()
	id, err := e.ask(ws, by, name, role)
	if err == nil {
		err = e.st.Answer(e.Context(), who, id, true)
	}
	if err != nil {
		e.Fatalf("%s joins: %v", name, err)
	}
}

func (e *aTeam) count(sql string, args ...any) (n int) {
	e.Helper()
	if err := e.pool.QueryRow(e.Context(), `SELECT count(*) FROM `+sql, args...).Scan(&n); err != nil {
		e.Fatal(err)
	}
	return n
}

func (e *aTeam) invited(name string) bool {
	return e.count(`invited_addresses WHERE address = $1`, name+"@example.org") == 1
}

func (e *aTeam) is(what string, got, want error) {
	e.Helper()
	if !errors.Is(got, want) {
		e.Errorf("%s: %v, want %v", what, got, want)
	}
}

// Nobody gets more than somebody above gives: a member cannot raise himself, an admin makes no
// admins and touches neither the owner nor another admin, and the last owner stays.
func TestTeam_NobodyRaisesHimself(t *testing.T) {
	e := newTeam(t)
	dave := e.person("dave")
	e.join(e.ws, e.ann, dave, "dave", store.RoleAdmin)
	set := func(by, who uuid.UUID, to store.Role) error {
		_, err := e.st.SetRole(e.Context(), e.ws, by, who, to)
		return err
	}
	out := func(by, who uuid.UUID) error { return e.st.TakeOut(e.Context(), e.ws, by, who) }
	for what, err := range map[string]error{
		"a member raises himself":          set(e.carol, e.carol, store.RoleAdmin),
		"a member raises himself a little": set(e.carol, e.carol, store.RoleBillingOnly),
		"an admin becomes the owner":       set(e.bob, e.bob, store.RoleOwner),
		"an admin makes an admin":          set(e.bob, e.carol, store.RoleAdmin),
		"an admin lowers an admin":         set(e.bob, dave, store.RoleReadOnly),
		"an admin lowers the owner":        set(e.bob, e.ann, store.RoleReadOnly),
		"the owner makes a second one":     set(e.ann, e.bob, store.RoleOwner),
		"a role that nobody knows":         set(e.ann, e.bob, "ROOT"),
		"an admin takes out the owner":     out(e.bob, e.ann),
		"an admin takes out an admin":      out(e.bob, dave),
		"a member takes out a member":      out(e.carol, e.bob),
	} {
		e.is(what, err, store.ErrMayNot)
	}
	_, err := e.ask(e.ws, e.bob, "eve", store.RoleAdmin)
	e.is("an admin asks an admin in", err, store.ErrMayNot)
	_, err = e.ask(e.ws, e.carol, "eve", store.RoleReadOnly)
	e.is("a member asks somebody in", err, store.ErrMayNot)
	_, err = e.ask(e.ws, e.ann, "eve", store.RoleOwner)
	e.is("a second owner is asked in", err, store.ErrMayNot)
	_, _, err = e.st.ListAsked(e.Context(), e.ws, e.carol)
	e.is("a member reads who was asked", err, store.ErrMayNot)
	stranger := e.person("stranger")
	e.is("a stranger", out(stranger, e.carol), store.ErrNotMember)
	e.is("a stranger, himself", out(stranger, stranger), store.ErrNotMember)
	e.is("the owner lowers himself", set(e.ann, e.ann, store.RoleAdmin), store.ErrOnlyOwner)
	e.is("the last owner leaves", out(e.ann, e.ann), store.ErrOnlyOwner)

	e.is("an admin gives a member another role", set(e.bob, e.carol, store.RoleBillingOnly), nil)
	e.is("a member leaves", out(e.carol, e.carol), nil)
	e.is("the owner takes out an admin", out(e.ann, dave), nil)
	if n := e.count(`workspace_members WHERE workspace_id = $1`, e.ws); n != 2 {
		t.Errorf("%d members, want ann and bob", n)
	}
}

// Whoever is taken out is out at once: the membership, and the invitations that nobody has answered
// yet. They stay signed in, for their own workspaces, their computers and other teams.
func TestTeam_OutAtOnce(t *testing.T) {
	e := newTeam(t)
	session := func(user uuid.UUID, hash string) {
		if err := e.st.CreateSession(e.Context(), nil, &store.Session{UserID: user, RefreshTokenHash: hash, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	session(e.bob, "b1")
	session(e.bob, "b2")
	session(e.carol, "c1")
	if _, err := e.ask(e.ws, e.bob, "eve", store.RoleReadOnly); err != nil || !e.invited("eve") {
		t.Fatalf("bob asks eve in: %v, invited %t", err, e.invited("eve"))
	}
	e.is("bob goes", e.st.TakeOut(e.Context(), e.ws, e.ann, e.bob), nil)
	e.is("carol leaves", e.st.TakeOut(e.Context(), e.ws, e.carol, e.carol), nil)
	if n := e.count(`sessions WHERE revoked_at IS NULL`); n != 3 {
		t.Errorf("%d sessions of 3: somebody was signed out everywhere because of one team", n)
	}
	for name, who := range map[string]uuid.UUID{"bob": e.bob, "carol": e.carol} {
		if _, err := e.st.GetMembership(e.Context(), nil, e.ws, who); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s is still in the team: %v", name, err)
		}
	}
	if e.count(`workspace_invites WHERE consumed_at IS NULL`) != 0 || e.invited("eve") {
		t.Error("what bob has asked is still open")
	}
}

// A key ends when its maker may not have one any more, and only then.
func TestTeam_KeysOfThoseWhoGo(t *testing.T) {
	e := newTeam(t)
	ctx := t.Context()
	key := func(ws uuid.UUID) store.MadeKey { return store.MadeKey{ID: uuid.New(), WorkspaceID: ws} }
	toEnd := func(ws uuid.UUID, want ...store.MadeKey) {
		t.Helper()
		if got, err := e.st.KeysToEnd(ctx, ws); err != nil || !slices.Equal(got, want) {
			t.Errorf("to end: %v, %v, want %v", got, err, want)
		}
	}
	anns, bobs, other := key(e.ws), key(e.ws), key(e.workspace(e.bob))
	for range 2 { // the answer was lost
		e.is("ann", e.st.NoteKey(ctx, anns, e.ann), nil)
		e.is("bob", e.st.NoteKey(ctx, bobs, e.bob), nil)
	}
	e.is("bob, for himself", e.st.NoteKey(ctx, other, e.bob), nil)
	e.is("carol only looks", e.st.NoteKey(ctx, key(e.ws), e.carol), store.ErrMayNot)
	e.is("ann, with bob's workspace", e.st.NoteKey(ctx, key(other.WorkspaceID), e.ann), store.ErrMayNot)
	toEnd(uuid.Nil)
	if _, err := e.st.SetRole(ctx, e.ws, e.ann, e.bob, store.RoleReadOnly); err != nil {
		t.Fatal(err)
	}
	toEnd(e.ws, bobs)
	e.is("bob goes", e.st.TakeOut(ctx, e.ws, e.ann, e.bob), nil)
	toEnd(uuid.Nil, bobs)
	toEnd(other.WorkspaceID)
	e.is("bob's key has ended", e.st.KeyEnded(ctx, bobs.ID), nil)
	toEnd(uuid.Nil)
}

// An invitation lets somebody sign in, and only for as long as it is there: not after it was taken
// back, but for another team that has asked too, and for ever once ioGrid itself has invited.
func TestTeam_AnInvitationIsADoor(t *testing.T) {
	e := newTeam(t)
	ctx := t.Context()
	first, err := e.ask(e.ws, e.ann, "eve", store.RoleReadOnly)
	if err != nil || !e.invited("eve") {
		t.Fatalf("%v, invited %t", err, e.invited("eve"))
	}
	again, err := e.ask(e.ws, e.ann, "eve", store.RoleAdmin)
	if err != nil || again != first || e.count(`workspace_invites WHERE id = $1 AND role = 'ADMIN'`, first) != 1 {
		t.Errorf("asked again: %v, %v and %v", err, first, again)
	}
	e.is("an admin takes back an admin", e.st.TakeBack(ctx, e.ws, e.bob, first), store.ErrMayNot)
	if _, err := e.st.Invite(ctx, "carol@example.org"); err != nil { // so she lets people in as well
		t.Fatal(err)
	}
	other := e.workspace(e.carol)
	second, err := e.ask(other, e.carol, "eve", store.RoleReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	e.is("of another team", e.st.TakeBack(ctx, other, e.carol, first), store.ErrNotFound)
	e.is("take back", e.st.TakeBack(ctx, e.ws, e.ann, first), nil)
	if !e.invited("eve") {
		t.Error("carol has asked her too, and she cannot sign in")
	}
	e.is("take back the other", e.st.TakeBack(ctx, other, e.carol, second), nil)
	if e.invited("eve") {
		t.Error("nobody asks her any more, and she can sign in")
	}

	third, err := e.ask(e.ws, e.ann, "eve", store.RoleReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.Invite(ctx, "eve@example.org"); err != nil {
		t.Fatal(err)
	}
	e.is("take back a third time", e.st.TakeBack(ctx, e.ws, e.ann, third), nil)
	if !e.invited("eve") {
		t.Error("ioGrid has invited her, and she cannot sign in")
	}

	// Whoever came through a door brings nobody new into workspaces of their own.
	id, err := e.ask(e.ws, e.ann, "frank", store.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	frank := e.person("frank")
	e.is("somebody else answers", e.st.Answer(ctx, e.carol, id, true), store.ErrNotFound)
	e.is("frank joins", e.st.Answer(ctx, frank, id, true), nil)
	e.is("frank joins again", e.st.Answer(ctx, frank, id, true), store.ErrNotFound)
	franks := e.workspace(frank)
	if e.opens(franks, frank, "gina") || e.invited("gina") {
		t.Error("frank came by a team, and has let a stranger in")
	}
	if !e.opens(e.ws, frank, "gina") || !e.invited("gina") {
		t.Error("frank cannot bring a stranger to ann, as her admin")
	}
	_, err = e.ask(e.ws, e.ann, "frank", store.RoleReadOnly)
	e.is("frank is there already", err, store.ErrTaken)

	// Ann takes gina's back. Frank's own invitation, which let nobody in, does not hold the door open now.
	asked, _, err := e.st.ListAsked(ctx, e.ws, e.ann)
	if err != nil || len(asked) != 1 || asked[0].Address != "gina@example.org" {
		t.Fatalf("%+v, %v", asked, err)
	}
	e.is("take back gina's", e.st.TakeBack(ctx, e.ws, e.ann, asked[0].ID), nil)
	if e.invited("gina") {
		t.Error("nobody but frank asks her, and she can sign in")
	}
}

// Two teams ask the same person. She says yes to the second, and then the first takes back what it
// has asked: she is a member, so she can still sign in. But not when the second one lets nobody in.
func TestTeam_WhoHasComeInStays(t *testing.T) {
	for _, guest := range []bool{false, true} {
		e := newTeam(t)
		if !guest {
			if _, err := e.st.Invite(t.Context(), "carol@example.org"); err != nil {
				t.Fatal(err)
			}
		}
		first, err := e.ask(e.ws, e.ann, "eve", store.RoleReadOnly)
		if err != nil {
			t.Fatal(err)
		}
		e.join(e.workspace(e.carol), e.carol, e.person("eve"), "eve", store.RoleReadOnly)
		e.is("take back", e.st.TakeBack(t.Context(), e.ws, e.ann, first), nil)
		if e.invited("eve") == guest {
			t.Errorf("carol came by a team: %t, and eve, who is in hers, can sign in: %t", guest, e.invited("eve"))
		}
	}
}

// An operator invites an address that a team has asked in before; then the team takes that back.
func TestTeam_WhomIoGridInvitesStays(t *testing.T) {
	for name, invite := range map[string]func(e *aTeam, address string) (bool, error){
		"with the command":            func(e *aTeam, a string) (bool, error) { return e.st.Invite(e.Context(), a) },
		"with the button, and a mail": func(e *aTeam, a string) (bool, error) { return e.st.InviteAnd(e.Context(), a, nothing) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newTeam(t)
			id, err := e.ask(e.ws, e.ann, "yan", store.RoleReadOnly)
			if err != nil {
				t.Fatal(err)
			}
			if isNew, err := invite(e, "yan@example.org"); err != nil || isNew {
				t.Fatalf("new %t, %v: she has been on the list", isNew, err)
			}
			e.is("take back", e.st.TakeBack(t.Context(), e.ws, e.ann, id), nil)
			if !e.invited("yan") {
				t.Error("the operator has invited yan, and yan is off the list")
			}
			yan := e.person("yan")
			if !e.opens(e.workspace(yan), yan, "zed") || !e.invited("zed") {
				t.Error("ioGrid itself has invited yan, and yan can let nobody in")
			}
		})
	}
}

func nothing(context.Context, pgx.Tx, string) error { return nil }

// Somebody whom a team has brought asks sixty times whether an address is on ioGrid: each gets the
// same answer, what was taken back counts too, and after ten it is over.
func TestTeam_NobodyHearsWhoIsInvited(t *testing.T) {
	e := newTeam(t)
	ctx := t.Context()
	dave := e.person("dave")
	e.join(e.ws, e.ann, dave, "dave", store.RoleReadOnly)
	his := e.workspace(dave)
	if _, err := e.st.Invite(ctx, "here@example.org"); err != nil {
		t.Fatal(err)
	}
	heard := map[string]int{}
	for i := range 60 {
		name := "here"
		if i%2 == 1 {
			name = fmt.Sprintf("nobody%d", i)
		}
		inv := &store.WorkspaceInvite{WorkspaceID: his, InviteeEmail: name + "@example.org", Role: store.RoleReadOnly, InvitedBy: dave}
		err := e.st.AskIn(ctx, inv, teamLimits)
		heard[fmt.Sprintf("%s: %t, %v", name[:4], inv.Opens, err)]++
		if err == nil {
			e.is("take back", e.st.TakeBack(ctx, his, dave, inv.ID), nil)
		}
	}
	want := map[string]int{}
	for _, name := range []string{"here", "nobo"} {
		want[name+": false, <nil>"] = 5
		want[fmt.Sprintf("%s: %t, %v", name, false, store.ErrTooManyAsked)] = 25
	}
	if !maps.Equal(heard, want) {
		t.Errorf("heard %v, want %v", heard, want)
	}
	if !e.invited("here") || e.count(`invited_addresses WHERE address LIKE 'nobody%'`) != 0 {
		t.Error("the list of the invited has changed")
	}
	// After thirty days it goes on, and the rows are gone.
	if _, err := e.pool.Exec(ctx, `UPDATE asked_in SET asked_at = asked_at - interval '31 days' WHERE owner_user_id = $1`, dave); err != nil {
		t.Fatal(err)
	}
	if e.opens(his, dave, "here") {
		t.Error("dave lets people in")
	}
	if n := e.count(`asked_in WHERE owner_user_id = $1`, dave); n != 1 {
		t.Errorf("%d rows, want the one of today", n)
	}
	if _, opens, err := e.st.ListAsked(ctx, his, dave); err != nil || opens {
		t.Errorf("the list says that it opens: %t, %v", opens, err)
	}
}

// Whom a team has brought lets nobody in, also when they were taken out of the team, and when the one
// who brought them has deleted the account.
func TestTeam_AGuestStaysAGuest(t *testing.T) {
	e := newTeam(t)
	kim := e.person("kim")
	if _, err := e.st.Invite(t.Context(), "carol@example.org"); err != nil {
		t.Fatal(err)
	}
	own := e.workspace(e.carol)
	e.join(own, e.carol, kim, "kim", store.RoleReadOnly)
	kims := e.workspace(kim)
	brings := func(when, name string) {
		t.Helper()
		if e.opens(kims, kim, name) || e.invited(name) {
			t.Errorf("%s: kim, brought by a team, lets somebody in", when)
		}
	}
	brings("at first", "new1")
	e.is("carol takes kim out", e.st.TakeOut(t.Context(), own, e.carol, kim), nil)
	brings("taken out", "new2")
	e.goes(e.carol)
	e.is("carol is forgotten", e.st.Erase(t.Context(), e.carol), nil)
	brings("carol is gone", "new3")
}

// Twenty who press at the same moment bring ten, in however many teams of one person.
func TestTeam_TheLimitHoldsAtOnce(t *testing.T) {
	e := newTeam(t)
	owner := e.person("owner")
	teams := []uuid.UUID{e.workspace(owner), e.workspace(owner)}
	var in, no atomic.Int32
	var all sync.WaitGroup
	for i := range 20 {
		all.Go(func() {
			_, err := e.ask(teams[i%2], owner, fmt.Sprintf("guest%d", i), store.RoleReadOnly)
			switch {
			case err == nil:
				in.Add(1)
			case errors.Is(err, store.ErrTooManyAsked):
				no.Add(1)
			default:
				t.Error(err)
			}
		})
	}
	all.Wait()
	if in.Load() != 10 || no.Load() != 10 {
		t.Errorf("%d were asked in and %d were not", in.Load(), no.Load())
	}
}

// Who only looks reads whom to ask. The address of another member is for who runs the team, by both doors.
func TestTeam_WhoOnlyLooksReadsNoOtherMember(t *testing.T) {
	e := newTeam(t)
	dan := e.person("dan")
	e.join(e.ws, e.ann, dan, "dan", store.RoleReadOnly)
	if _, err := e.pool.Exec(t.Context(), `UPDATE users SET display_name = 'called ' || primary_email WHERE primary_email IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	h := NewWorkspaceHandler(e.st)
	r := chi.NewRouter()
	r.Route("/v1", h.MountWorkspaceJSON)
	all := []string{"ann", "bob", "carol", "dan"}
	for who, c := range map[string]struct {
		id    uuid.UUID
		reads []string
	}{
		"the owner": {e.ann, all}, "an admin": {e.bob, all},
		"carol": {e.carol, []string{"ann", "bob", "carol"}}, "dan": {dan, []string{"ann", "bob", "dan"}},
	} {
		ctx := authmw.WithAuthedUser(t.Context(), c.id)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/v1/workspaces/"+e.ws.String()+"/members", nil).WithContext(ctx))
		answer, err := h.ListMembers(ctx, connect.NewRequest(&identityv1.ListMembersRequest{WorkspaceId: &commonv1.UUID{Value: e.ws.String()}}))
		if err != nil {
			t.Fatal(err)
		}
		if n := len(answer.Msg.GetMembers()); n != len(all) {
			t.Errorf("%s reads of %d people, want %d", who, n, len(all))
		}
		for door, text := range map[string]string{"JSON": w.Body.String(), "Connect": answer.Msg.String()} {
			for _, name := range all {
				if reads := strings.Contains(text, name+"@example.org"); reads != slices.Contains(c.reads, name) {
					t.Errorf("%s reads who %s is, by %s: %t", who, name, door, reads)
				}
			}
		}
	}
}

// The doors for the website: who may, and what they answer.
func TestTeam_TheDoors(t *testing.T) {
	e := newTeam(t)
	r := chi.NewRouter()
	r.Route("/v1", NewWorkspaceHandler(e.st).MountWorkspaceJSON)
	call := func(as uuid.UUID, method, path, body string) (int, string) {
		req := httptest.NewRequest(method, "/v1"+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(authmw.WithAuthedUser(req.Context(), as)))
		return w.Code, w.Body.String()
	}
	team := "/workspaces/" + e.ws.String()
	for _, c := range []struct {
		as                 uuid.UUID
		method, path, body string
		status             int
		has                string
	}{
		{e.ann, "POST", team + "/invitations", `{"user_email":" Eve@Example.org","role":"READ_ONLY"}`, 201, `"eve@example.org"`},
		{e.ann, "POST", team + "/invitations", `{"user_email":"eve@example.org","role":"READ_ONLY"}`, 201, `"opens":true`},
		{e.ann, "POST", team + "/invitations", `{"user_email":"nobody","role":"READ_ONLY"}`, 400, "invalid_argument"},
		{e.ann, "POST", team + "/invitations", `{"user_email":"eve@example.org","role":"OWNER"}`, 400, "invalid_argument"},
		{e.carol, "POST", team + "/invitations", `{"user_email":"gina@example.org","role":"READ_ONLY"}`, 403, "permission_denied"},
		{e.bob, "GET", team + "/invitations", "", 200, `"eve@example.org"`},
		{e.bob, "GET", team + "/invitations", "", 200, `"opens":true`},
		{e.carol, "GET", team + "/invitations", "", 403, "permission_denied"},
		{e.carol, "GET", "/invitations", "", 200, `{"invitations":[]}`},
		{e.carol, "POST", "/invitations/" + uuid.NewString(), "", 404, "not_found"},
		{e.carol, "DELETE", "/invitations/x", "", 400, "invalid_argument"},
		{e.carol, "PATCH", team + "/members/" + e.carol.String(), `{"role":"ADMIN"}`, 403, "permission_denied"},
		{e.carol, "DELETE", team + "/members/" + e.carol.String(), "", 204, ""},
		{e.carol, "GET", team + "/members", "", 403, "permission_denied"},
	} {
		if status, body := call(c.as, c.method, c.path, c.body); status != c.status || !strings.Contains(body, c.has) {
			t.Errorf("%s %s: %d %s, want %d with %s", c.method, c.path, status, body, c.status, c.has)
		}
	}
	eve := e.person("eve")
	if status, body := call(eve, http.MethodGet, "/invitations", ""); status != 200 || !strings.Contains(body, `"from":"ann@example.org"`) {
		t.Errorf("eve reads who asks: %d %s", status, body)
	}
}

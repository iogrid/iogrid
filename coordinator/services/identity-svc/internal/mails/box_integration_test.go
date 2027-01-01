//go:build integration

package mails

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	idb "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/notice/standin"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// These tests empty the PostgreSQL in DATABASE_URL, and talk to a notification service of their own.

var bg = context.Background()

type env struct {
	*testing.T
	pool   *pgxpool.Pool
	office *standin.Service
	log    *bytes.Buffer
	logger *slog.Logger // one for all pods: it is what keeps two lines apart
	raised []string     // the alarms about a mail
}

func newEnv(t *testing.T) *env {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(bg, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	e := &env{T: t, pool: pool, office: standin.New(t), log: &bytes.Buffer{}}
	e.logger = slog.New(slog.NewTextHandler(e.log, nil))
	e.sql(`DROP SCHEMA public CASCADE`)
	e.sql(`CREATE SCHEMA public`)
	if err := idb.Apply(bg, dsn); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) sql(q string, args ...any) {
	e.Helper()
	if _, err := e.pool.Exec(bg, q, args...); err != nil {
		e.Fatalf("%s: %v", q, err)
	}
}

// box is a pod that has just started.
func (e *env) box() *Box {
	e.Helper()
	service, err := notice.New(e.office.URL, e.office.TokenFile)
	if err != nil {
		e.Fatal(err)
	}
	b, err := New(e.pool, Setting{
		Site: site, Writes: true, Post: service, Operators: "operators@example.org",
		Raise: func(_ context.Context, kind, reference, _ string) error {
			e.raised = append(e.raised, kind+" "+reference)
			return nil
		},
	}, e.logger)
	if err != nil {
		e.Fatal(err)
	}
	b.between, b.looks = 0, 5*time.Millisecond
	return b
}

// person has an account with an address that is proven, and a workspace.
func (e *env) person(address string) (user, workspace uuid.UUID) {
	e.Helper()
	user, workspace = uuid.New(), uuid.New()
	e.sql(`INSERT INTO users (id, primary_email) VALUES ($1, $2)`, user, address)
	e.sql(`INSERT INTO identifiers (user_id, kind, email, verified) VALUES ($1, 'magic_link', $2, true)`, user, address)
	e.sql(`INSERT INTO workspaces (id, name, owner_user_id) VALUES ($1, 'hers', $2)`, workspace, user)
	e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'OWNER')`, workspace, user)
	return user, workspace
}

// newest is the text of the mail that came last, and to whom.
func (e *env) newest() (to, text string) {
	e.Helper()
	all := e.office.Mails()
	if len(all) == 0 {
		e.Fatal("no mail came")
	}
	return all[len(all)-1].To, all[len(all)-1].Text
}

func (e *env) tell(b *Box, ev news.Event, want string) {
	e.Helper()
	if got, err := b.Tell(bg, ev); err != nil || got != want {
		e.Errorf("%s %s: %q, %v, want %q", ev.Kind, ev.Name, got, err, want)
	}
}

// all sends what is due now.
func (e *env) all(b *Box) (n int) {
	e.Helper()
	for ; ; n++ {
		if some, err := b.One(bg); err != nil {
			e.Fatal(err)
		} else if !some {
			return n
		}
	}
}

// due lets the pause after a try pass.
func (e *env) due() { e.Helper(); e.sql(`UPDATE mails SET next_at = now() WHERE state = 'waiting'`) }

// got compares "address: subject" of all mails, in the order of the alphabet.
func (e *env) got(what string, want ...string) {
	e.Helper()
	got := []string{}
	for _, m := range e.office.Mails() {
		got = append(got, m.To+": "+m.Subject)
	}
	slices.Sort(got)
	if !slices.Equal(got, append([]string{}, want...)) {
		e.Errorf("%s: the mailboxes have %q, want %q", what, got, want)
	}
}

// states are "kind state tries" of all rows.
func (e *env) states(what string, want ...string) {
	e.Helper()
	rows, err := e.pool.Query(bg, `SELECT kind || ' ' || state || ' ' || tries FROM mails ORDER BY 1`)
	if err != nil {
		e.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		e.Fatal(err)
	}
	if !slices.Equal(got, append([]string{}, want...)) {
		e.Errorf("%s: %q, want %q", what, got, want)
	}
}

func silent(user uuid.UUID, computer, name string) news.Event {
	return news.Event{Kind: news.Silent, Name: name, About: computer, User: user, At: time.Now().Add(-time.Hour)}
}

func TestOneMailForOneEvent(t *testing.T) {
	e := newEnv(t)
	ann, hers := e.person("ann@example.org")
	first, second := e.box(), e.box()

	// The same event from everybody at once.
	var all sync.WaitGroup
	var mu sync.Mutex
	said := map[string]int{}
	for i := range 16 {
		all.Go(func() {
			state, err := []*Box{first, second}[i%2].Tell(bg, silent(ann, "a computer", "since nine"))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
			}
			said[state]++
		})
	}
	all.Wait()
	if said[news.Taken] != 1 || said[news.Known] != 15 {
		t.Errorf("16 times the same: %v", said)
	}
	e.tell(first, silent(ann, "a computer", "since ten"), news.Enough)
	e.tell(first, silent(ann, "another computer", "since ten"), news.Taken)
	old := silent(ann, "a third", "yesterday")
	old.At = time.Now().Add(-4 * time.Hour)
	e.tell(first, old, news.Old)
	e.tell(first, silent(uuid.New(), "a fourth", "whose"), news.Nobody)
	paid := news.Event{Kind: news.Paid, Name: "a payment", About: hers.String(), Workspace: hers, At: time.Now(), Facts: news.Facts{Minutes: 26}}
	e.tell(second, paid, news.Taken)

	// Two pods send, and each mail leaves once.
	for _, b := range []*Box{first, second, first, second} {
		all.Go(func() { e.all(b) })
	}
	all.Wait()
	e.got("once each", "ann@example.org: Your GRID are here", "ann@example.org: Your computer is silent", "ann@example.org: Your computer is silent")
	e.states("all are sent", "paid sent 1", "silent sent 1", "silent sent 1")
	e.tell(e.box(), paid, news.Known)
	if e.due(); e.all(e.box()) != 0 {
		t.Error("something was sent again")
	}

	var left int
	if err := e.pool.QueryRow(bg, `SELECT count(*) FROM mails WHERE address <> '' OR facts <> '{}'`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows still have what stood in the mail (%v)", left, err)
	}
	if strings.Contains(e.log.String(), "example.org") {
		t.Errorf("an address is in the log:\n%s", e.log)
	}
	if m := e.office.Mails()[0]; m.Caller != "ioGrid" {
		t.Errorf("the mail comes from %q", m.Caller)
	}

	// After some weeks nothing of it is there.
	e.sql(`UPDATE mails SET over_at = now() - interval '91 days'`)
	if err := Purge(bg, e.pool); err != nil {
		t.Error(err)
	}
	e.states("long ago")
}

// Whoever has bought GRID for a team gets the mail about it, and not the owner of the team.
func TestTheMailGoesToWhoeverIsNamed(t *testing.T) {
	e := newEnv(t)
	ann, _ := e.person("ann@example.org")
	_, team := e.person("owner@example.org")
	paid := news.Event{Kind: news.Paid, Name: "a payment", About: team.String(), User: ann, At: time.Now()}
	b := e.box()
	e.tell(b, paid, news.Taken)
	e.tell(b, paid, news.Known)
	e.all(b)
	e.got("hers", "ann@example.org: Your GRID are here")
	opens := news.Event{Kind: news.Opens, Name: "an opening", About: "an opening", User: ann, At: time.Now()}
	e.tell(b, opens, news.Taken)
	e.tell(b, opens, news.Known)
	e.all(b)
	e.got("she has asked for it, once", "ann@example.org: Your GRID are here", "ann@example.org: Your phone is opening")
	paid.Workspace = team
	if state, err := b.Tell(bg, paid); !errors.Is(err, ErrBad) {
		t.Errorf("a person and a workspace: %q, %v", state, err)
	}
}

// Whoever has several balances reads in the mail which one has the GRID, and its button opens that one.
func TestTheMailOfAPaymentOpensItsBalance(t *testing.T) {
	e := newEnv(t)
	b := e.box()
	ann, hers := e.person("ann@example.org")
	_, team := e.person("owner@example.org")
	second := uuid.New() // of the owner of the team
	e.sql(`INSERT INTO workspaces (id, name, owner_user_id, created_at) SELECT $1, 'Moon', owner_user_id, now() + interval '1 minute' FROM workspaces WHERE id = $2`, second, team)
	e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role) SELECT id, owner_user_id, 'OWNER' FROM workspaces WHERE id = $1`, second)
	for _, in := range []uuid.UUID{team, second} {
		e.sql(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'ADMIN')`, in, ann)
	}
	e.sql(`UPDATE workspaces SET name = 'Rocket & Co' WHERE id = $1`, team)
	const (
		own    = "They are in your own balance, and so is the receipt."
		nobody = "The receipt is in your balance."
	)
	n := 0
	pays := func(what string, workspace uuid.UUID, to, says, opens string) {
		t.Helper()
		n++
		e.tell(b, news.Event{Kind: news.Paid, Name: fmt.Sprint("payment ", n), About: workspace.String(), User: ann, At: time.Now()}, news.Taken)
		e.all(b)
		got, text := e.newest()
		if got != to || !strings.Contains(text, "\n"+says) || !strings.Contains(text, "\n"+site+opens+"\n") {
			t.Errorf("%s: to %s, want %s with %q and %s\n%s", what, got, to, says, opens, text)
		}
	}
	at := func(workspace uuid.UUID) string { return "/balance?workspace=" + workspace.String() }
	pays("for herself", hers, "ann@example.org", own, at(hers))
	pays("for the team", team, "ann@example.org", `They are in the balance of "Rocket & Co", and so is the receipt.`, at(team))

	// What runs out and what is kept opens the balance that it is about, too.
	for _, in := range []uuid.UUID{hers, team} {
		for kind, facts := range map[string]news.Facts{news.Low: {Minutes: 4}, news.Kept: {Day: "2027-01-25"}} {
			e.tell(b, news.Event{Kind: kind, Name: kind + in.String(), About: in.String(), User: ann, At: time.Now(), Facts: facts}, news.Taken)
			e.all(b)
			if _, text := e.newest(); !strings.Contains(text, "\n"+site+at(in)+"\n") {
				t.Errorf("%s: the mail does not open %s\n%s", kind, at(in), text)
			}
		}
	}

	// She has left that team: the page would refuse her, and how it is called now is not hers to know.
	e.sql(`DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, team, ann)
	pays("for a team that she has left", team, "ann@example.org", nobody, "/balance")

	// Her account is deleted: the GRID are in the team all the same.
	e.sql(`UPDATE users SET deleted_at = now() WHERE id = $1`, ann)
	pays("from an account that is deleted", team, "owner@example.org", own, at(team))
	pays("into the second one of its owner", second, "owner@example.org", `They are in the balance of "Moon", and so is the receipt.`, at(second))
	e.tell(b, news.Event{Kind: news.Paid, Name: "nobody is left", About: uuid.NewString(), User: ann, At: time.Now()}, news.Nobody)
	// Of anything else the owner of a workspace hears nothing in place of somebody.
	e.tell(b, news.Event{Kind: news.Silent, Name: "a computer", About: team.String(), User: ann, At: time.Now()}, news.Nobody)

	var kept int
	if err := e.pool.QueryRow(bg, `SELECT count(*) FROM mails WHERE facts::text LIKE '%Rocket%' OR facts::text LIKE '%Moon%'`).Scan(&kept); err != nil || kept != 0 {
		t.Errorf("%d rows have a name that somebody has typed (%v)", kept, err)
	}
}

// aged lets the time pass for which the notification service knows a key.
func (e *env) aged() {
	e.Helper()
	e.sql(`UPDATE mails SET handed_at = handed_at - interval '24 hours', next_at = now() WHERE state = 'waiting'`)
	e.office.ForgetKeys()
}

func TestServiceIsAwayAndComesBack(t *testing.T) {
	e := newEnv(t)
	ann, _ := e.person("ann@example.org")
	b := e.box()
	e.office.Set(standin.How{Status: 503})
	e.tell(b, silent(ann, "a computer", "since nine"), news.Taken)
	if n := e.all(b); n != 1 {
		t.Errorf("%d tries at once, want one", n)
	}
	e.states("it is away", "silent waiting 1")
	e.office.Set(standin.How{})
	e.sql(`UPDATE users SET notification_prefs = '{}' WHERE id = $1`, ann)
	if !b.ready(bg) {
		t.Fatal("it is back, and does not get the types")
	}
	// It has the types and does not take the mail, in each of the ways in which it says so.
	for i, status := range []int{503, 429, 401, 1} {
		e.office.Set(standin.How{Status: status})
		e.due()
		e.all(b)
		e.states(fmt.Sprint("answer ", status), fmt.Sprint("silent waiting ", i+2))
	}
	e.got("nothing yet")
	e.office.Set(standin.How{})
	e.due()
	e.all(e.box())
	e.states("it is back", "silent sent 6")
	e.got("it is back", "ann@example.org: Your computer is silent")

	// Away until nobody wants to know it any more.
	e.office.Set(standin.How{Status: 429})
	e.tell(b, silent(ann, "another", "since nine, another"), news.Taken)
	e.all(b)
	e.sql(`UPDATE mails SET next_at = now(), ends_at = now() WHERE state = 'waiting'`)
	e.office.Set(standin.How{})
	e.all(b)
	e.states("too late", "silent late 2", "silent sent 6")

	// It has lost what we have registered: the same try gives it back.
	e.office.ForgetTypes()
	e.tell(b, silent(ann, "a third", "a third"), news.Taken)
	e.all(b)
	e.states("it had forgotten the types", "silent late 2", "silent sent 1", "silent sent 6")

	// It takes a mail and cannot deliver it.
	for reason, state := range map[string]string{"recipient-refused": "refused", "expired": "late"} {
		e.sql(`DELETE FROM mails`)
		e.office.Set(standin.How{State: "failed", Reason: reason})
		e.tell(b, silent(ann, reason, reason), news.Taken)
		e.all(b)
		e.due()
		e.all(b)
		e.states(reason, "silent "+state+" 1")
	}
	// The address of somebody is none that it writes to.
	e.sql(`DELETE FROM mails`)
	e.office.Set(standin.How{})
	if err := put(bg, e.pool, row{kind: Invited, event: "x", about: Invited, address: "no address", ends: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	e.all(b)
	e.states("no address", "invited refused 1")
	if len(e.raised) != 0 {
		t.Errorf("an alarm about a mail that need not have one: %q", e.raised)
	}
}

// The service ends, or loses the notification service, at each place where it matters. One key makes one mail.
func TestStopInTheMiddle(t *testing.T) {
	e := newEnv(t)
	ann, _ := e.person("ann@example.org")
	b := e.box()
	take := func(name string) one {
		t.Helper()
		e.tell(b, silent(ann, name, name), news.Taken)
		m, err := b.take(bg)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	// Before the mail is handed over: it is sent once, by the pod that comes after.
	old := take("before")
	if n := e.all(e.box()); n != 0 {
		t.Error("two pods have the same mail")
	}
	e.due()
	e.all(e.box())
	const his = "ann@example.org: Your computer is silent"
	e.got("after the restart", his)
	// The first pod was not dead, only slow. It would hand it over now, and does not.
	if _, err := b.handOver(bg, old); !errors.Is(err, errTaken) {
		t.Errorf("the slow pod: %v", err)
	}

	// Handed over, and the pod is gone before the answer: the next one asks with the same key, and hears that it was sent.
	e.sql(`DELETE FROM mails`)
	e.office.Set(standin.How{Silent: true})
	e.tell(b, silent(ann, "no answer", "no answer"), news.Taken)
	e.all(b)
	e.got("the service has it", his, his)
	e.states("nobody knows yet", "silent waiting 1")
	e.office.Set(standin.How{})
	e.due()
	e.all(e.box())
	e.states("it says so", "silent sent 2")
	e.got("and no second one came", his, his)

	// The same when it is no news any more meanwhile: what is true is that it was sent.
	e.sql(`DELETE FROM mails`)
	e.office.Set(standin.How{Silent: true})
	e.tell(b, silent(ann, "an hour ago", "an hour ago"), news.Taken)
	e.all(b)
	e.office.Set(standin.How{Status: 503})
	e.sql(`UPDATE mails SET next_at = now(), handed_at = handed_at - interval '1 hour'`)
	e.all(b)
	e.states("still nobody knows", "silent waiting 2")
	e.office.Set(standin.How{})
	e.due()
	e.all(b)
	e.states("sent an hour ago", "silent sent 3")

	// It has never got there, and is no news any more.
	e.sql(`DELETE FROM mails`)
	e.office.Set(standin.How{Status: 1})
	e.tell(b, silent(ann, "never there", "never there"), news.Taken)
	e.all(b)
	e.sql(`UPDATE mails SET next_at = now(), ends_at = now() - interval '1 second'`)
	e.office.Set(standin.How{})
	e.all(b)
	e.states("never there", "silent late 2")

	// After a day the service does not know the key any more, and would send it again: nobody asks it.
	e.sql(`DELETE FROM mails`)
	before := len(e.office.Mails())
	e.office.Set(standin.How{Silent: true})
	e.tell(b, silent(ann, "a day", "a day"), news.Taken)
	e.all(b)
	e.office.Set(standin.How{})
	e.aged()
	e.all(b)
	e.states("a day later", "silent unsure 2")
	if n := len(e.office.Mails()); n != before+1 {
		t.Errorf("%d mails, want %d", n, before+1)
	}

	// It has a mail and did not send it yet. Then it does.
	e.sql(`DELETE FROM mails`)
	e.office.Set(standin.How{State: "queued"})
	e.tell(b, silent(ann, "queued", "queued"), news.Taken)
	e.all(b)
	e.states("it waits there", "silent waiting 1")
	e.office.Settle("sent", "")
	e.due()
	e.all(b)
	e.states("it was sent", "silent sent 2")
	if n := len(e.office.Mails()); n != before+2 {
		t.Errorf("%d mails, want %d", n, before+2)
	}

	// A pod that is told to end begins no other mail.
	ctx, stop := context.WithCancel(bg)
	stop()
	e.sql(`DELETE FROM mails`)
	e.tell(b, silent(ann, "for the next pod", "for the next pod"), news.Taken)
	b.Run(ctx)
	e.states("at the end of a pod", "silent waiting 0")
}

// The notification service of the platform is older than ours: it takes no types of its callers. Nobody notices, the log
// says it once, what is no news any more is dropped, and the rest leaves by itself when the service has learned it.
func TestTheServiceTakesNoTypesYet(t *testing.T) {
	e := newEnv(t)
	ann, hers := e.person("ann@example.org")
	b := e.box()
	e.office.Set(standin.How{Old: true})
	if !b.CanLeave() {
		t.Error("nobody has asked yet, and it says that no mail can leave")
	}
	alarm := news.Event{Kind: news.Alarm, Name: "7", About: "operators", At: time.Now(), Facts: news.Facts{Alarms: 7}}
	e.tell(b, alarm, news.Waits)
	e.tell(b, silent(ann, "a computer", "since nine"), news.Taken)
	e.tell(b, news.Event{Kind: news.Kept, Name: "kept", About: hers.String(), Workspace: hers, At: time.Now(), Facts: news.Facts{Day: "2027-01-25"}}, news.Taken)
	for range 3 {
		e.all(b)
		e.due()
	}
	e.states("they wait", "alarm waiting 3", "kept waiting 3", "silent waiting 3")
	if b.CanLeave() {
		t.Error("no mail can leave, and it does not say so")
	}
	// Whoever sets an account to be deleted is not told that a mail says so.
	if err := pgx.BeginFunc(bg, e.pool, func(tx pgx.Tx) error {
		mailed, err := b.Leaves(bg, tx, ann, []string{"ann@example.org"}, time.Now().Add(time.Hour))
		if mailed {
			t.Error("it says that a mail leaves")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.sql(`UPDATE mails SET ends_at = now() WHERE kind = 'silent'`)
	e.all(b)
	e.due()
	if n := strings.Count(e.log.String(), "\n"); n != 2 || strings.Count(e.log.String(), "takes no types of its callers yet") != 1 ||
		strings.Count(e.log.String(), "a mail is kept until") != 1 {
		t.Errorf("the log has %d lines, want one for all and one for the alarm:\n%s", n, e.log)
	}
	e.office.Set(standin.How{})
	e.all(b)
	e.tell(b, alarm, news.Known)
	e.states("it has learned it", "alarm sent 5", "kept sent 5", "leaves sent 2", "silent late 4")
	e.got("only what is news", "ann@example.org: Your account will be deleted", "ann@example.org: Your phone is kept", "operators@example.org: An alarm stands in the admin console")
	if !b.CanLeave() {
		t.Error("they leave, and it says that they cannot")
	}

	// An installation without such a service.
	e.sql(`DELETE FROM mails`)
	e.log.Reset()
	none, err := New(e.pool, Setting{Site: site, Writes: true}, e.logger)
	if err != nil {
		t.Fatal(err)
	}
	e.tell(none, silent(ann, "none", "none"), news.Taken)
	e.all(none)
	e.due()
	e.all(none)
	e.states("no service", "silent waiting 2")
	if n := strings.Count(e.log.String(), "\n"); n != 1 || none.CanLeave() {
		t.Errorf("the log has %d lines, want one:\n%s", n, e.log)
	}
}

// Where somebody's money goes and what an operator has to look at hang on no switch. While the notification service cannot
// take them they are kept, the log and the list say so, and they leave by themselves.
func TestNoSwitchStopsWalletsAndAlarms(t *testing.T) {
	e := newEnv(t)
	ann, _ := e.person("ann@example.org")
	wallet := func(name string) news.Event {
		return news.Event{Kind: news.Wallet, Name: name, About: ann.String(), User: ann, At: time.Now(), Facts: news.Facts{Day: "2027-01-05"}}
	}
	alarm := func(name string, n int) news.Event {
		return news.Event{Kind: news.Alarm, Name: name, About: "operators", At: time.Now(), Facts: news.Facts{Alarms: n}}
	}
	e.tell(e.box(), silent(ann, "a computer", "from when it was on"), news.Taken)
	b := e.box()
	b.Writes = false
	e.office.Set(standin.How{Old: true})
	e.log.Reset()

	e.tell(b, silent(ann, "a computer", "since nine"), news.Off)
	e.tell(b, wallet("1"), news.Waits)
	e.tell(b, wallet("1"), news.Known)
	// billing-svc tells them each minute, and those that came since. It is one mail all the same.
	e.tell(b, alarm("one", 1), news.Waits)
	e.tell(b, alarm("one", 1), news.Waits)
	e.tell(b, alarm("two", 2), news.Waits)
	e.all(b)
	e.states("they wait", "alarm waiting 1", "silent waiting 0", "wallet waiting 1")
	if n := strings.Count(e.log.String(), "a mail is kept until"); n != 2 || strings.Count(e.log.String(), "\n") != 3 {
		t.Errorf("%d lines about a mail that is kept, want 2 of 3:\n%s", n, e.log)
	}
	if _, trouble, err := b.Look(bg); err != nil || len(trouble) != 2 || trouble[0].State != "waiting" || trouble[1].State != "waiting" {
		t.Errorf("the list: %+v, %v", trouble, err)
	}

	e.office.Set(standin.How{})
	if !b.ready(bg) {
		t.Fatal("it does not take our types")
	}
	e.tell(b, alarm("three", 3), news.Taken)
	e.tell(b, alarm("three", 3), news.Known)
	e.sql(`UPDATE mails SET next_at = now() WHERE kind <> 'alarm'`)
	ctx, stop := context.WithTimeout(bg, 10*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.Run(ctx)
	}()
	for len(e.office.Mails()) < 2 && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	<-done
	e.got("it has learned it", "ann@example.org: A wallet was connected to your account", "operators@example.org: An alarm stands in the admin console")
	e.states("it has learned it", "alarm sent 2", "silent waiting 0", "wallet sent 2")
	if !slices.ContainsFunc(e.office.Mails(), func(m standin.Mail) bool { return strings.Contains(m.Text, "3 new alarms") }) {
		t.Errorf("not all alarms are in the mail: %+v", e.office.Mails())
	}

	// It never learned it, and the mail is no news any more: a person hears of that.
	e.log.Reset()
	none, err := New(e.pool, Setting{Site: site, Raise: b.Raise}, e.logger)
	if err != nil {
		t.Fatal(err)
	}
	e.tell(none, wallet("2"), news.Waits)
	e.all(none)
	e.sql(`UPDATE mails SET next_at = now(), ends_at = now() WHERE state = 'waiting' AND kind = 'wallet'`)
	e.all(none)
	e.states("too late", "alarm sent 2", "silent waiting 0", "wallet late 2", "wallet sent 2")
	if len(e.raised) != 1 || !strings.HasPrefix(e.raised[0], "owner_not_mailed ") || !strings.Contains(e.log.String(), "could not leave while it was news") {
		t.Errorf("the alarms: %q, want one, and a line in the log:\n%s", e.raised, e.log)
	}
}

func TestAlarmsAndWallets(t *testing.T) {
	e := newEnv(t)
	ann, _ := e.person("ann@example.org")
	b := e.box()
	if !b.ready(bg) {
		t.Fatal("it does not take our types")
	}
	alarm := func(name string, n int) news.Event {
		return news.Event{Kind: news.Alarm, Name: name, About: "operators", At: time.Now(), Facts: news.Facts{Alarms: n}}
	}
	e.tell(b, alarm("one", 1), news.Taken)
	e.tell(b, alarm("one", 1), news.Known)
	e.tell(b, alarm("two", 2), news.Enough) // in a few minutes they stand together in one mail
	e.all(b)
	e.got("the operators", "operators@example.org: An alarm stands in the admin console")
	whose := alarm("whose", 1)
	whose.User = ann
	if state, err := b.Tell(bg, whose); !errors.Is(err, ErrBad) {
		t.Errorf("an alarm of somebody: %q, %v", state, err)
	}
	b.Operators = ""
	e.sql(`DELETE FROM mails`)
	e.tell(b, alarm("three", 1), news.Nobody)

	wallet := func(name string) news.Event {
		return news.Event{Kind: news.Wallet, Name: name, About: ann.String(), User: ann, At: time.Now(), Facts: news.Facts{Day: "2027-01-05"}}
	}
	e.tell(b, wallet("1"), news.Taken)
	e.all(b)
	if to, text := e.newest(); to != "ann@example.org" || !strings.Contains(text, "before 5 January.") {
		t.Errorf("to %s:\n%s", to, text)
	}
	// Somebody may have used her account, and the mail about it has not arrived: a person hears of it.
	e.office.Set(standin.How{State: "failed", Reason: "recipient-refused"})
	e.tell(b, wallet("2"), news.Taken)
	e.all(b)
	e.states("it was refused", "wallet refused 1", "wallet sent 1")
	if len(e.raised) != 1 || !strings.HasPrefix(e.raised[0], "owner_not_mailed ") {
		t.Errorf("the alarms: %q, want one", e.raised)
	}
}

func TestWhoGetsNone(t *testing.T) {
	e := newEnv(t)
	b := e.box()
	ann, hers := e.person("ann@example.org")
	bob, _ := e.person("bob@example.org")
	kept := news.Event{Kind: news.Kept, Name: "kept", About: hers.String(), Workspace: hers, At: time.Now(), Facts: news.Facts{Day: "2027-01-25"}}

	// She has switched off all, and hears what is about her money all the same.
	e.sql(`UPDATE users SET notification_prefs = '{"computer_silent":{"email":false},"kept":{"email":false}}' WHERE id = $1`, ann)
	e.tell(b, silent(ann, "hers", "hers"), news.Taken)
	e.tell(b, kept, news.Taken)
	e.tell(b, silent(bob, "his", "his"), news.Taken)
	e.sql(`UPDATE users SET deleted_at = now() WHERE id = $1`, bob)
	e.all(b)
	e.got("switched off, and gone", "ann@example.org: Your phone is kept")
	e.states("switched off, and gone", "kept sent 1", "silent stopped 1", "silent stopped 1")

	// What she has written into her profile is no address of hers.
	e.sql(`UPDATE users SET primary_email = 'eve@example.org', notification_prefs = NULL WHERE id = $1`, ann)
	e.tell(b, silent(ann, "another of hers", "another of hers"), news.Taken)
	e.all(b)
	e.got("an address that nobody has proven", "ann@example.org: Your computer is silent", "ann@example.org: Your phone is kept")
	e.sql(`UPDATE identifiers SET verified = false WHERE user_id = $1`, ann)
	e.tell(b, silent(ann, "a third of hers", "a third of hers"), news.Taken)
	e.all(b)
	if n := len(e.office.Mails()); n != 2 {
		t.Errorf("%d mails, want 2", n)
	}

	for name, change := range map[string]func(*news.Event){
		"no such kind":  func(e *news.Event) { e.Kind = Invited },
		"no name":       func(e *news.Event) { e.Name = "" },
		"about nothing": func(e *news.Event) { e.About = "" },
		"for nobody":    func(e *news.Event) { e.Workspace = uuid.Nil },
		"for two":       func(e *news.Event) { e.User = ann },
		"no day":        func(e *news.Event) { e.Facts.Day = "" },
		"no time":       func(e *news.Event) { e.At = time.Time{} },
		"tomorrow":      func(e *news.Event) { e.At = time.Now().Add(24 * time.Hour) },
	} {
		ev := kept
		ev.Name = name
		change(&ev)
		if state, err := b.Tell(bg, ev); !errors.Is(err, ErrBad) {
			t.Errorf("%s: %q, %v", name, state, err)
		}
	}
}

// While the switch is off none of the others is written, so that nothing leaves on the day it is put on.
func TestSwitchedOff(t *testing.T) {
	e := newEnv(t)
	ann, _ := e.person("ann@example.org")
	e.sql(`INSERT INTO wishes (address, what) VALUES ('ann@example.org', 'vpn')`)
	off, err := New(e.pool, Setting{Site: site}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]*Box{"off": off, "none": nil} {
		e.tell(b, silent(ann, "hers", name), news.Off)
		if err := pgx.BeginFunc(bg, e.pool, func(tx pgx.Tx) error { return b.Invited(bg, tx, "ann@example.org") }); err != nil {
			t.Error(err)
		}
	}
	if n, err := off.Open(bg, "vpn", "/", true); err == nil {
		t.Errorf("it opens for %d", n)
	}
	(*Box)(nil).Run(bg) // returns at once
	e.states("off")
	for _, bad := range []string{"", "site.example", "ftp://site.example", "https://a:b@site.example", "https://site.example?x=1"} {
		if _, err := New(e.pool, Setting{Site: bad}, nil); err == nil {
			t.Errorf("%q is an address of a website", bad)
		}
	}
	// Nobody can sign in while identity-svc does not start, so a wrong address of the operators is only a line in the log.
	e.log.Reset()
	for given, want := range map[string]string{"Ann <ann@example.org>": "ann@example.org", "ann@example.org, x": "", "": ""} {
		if b, err := New(e.pool, Setting{Site: site, Operators: given}, e.logger); err != nil || b.Operators != want {
			t.Errorf("%q: %v", given, err)
		}
	}
	if n := strings.Count(e.log.String(), "IOGRID_ALARM_MAIL_TO"); n != 1 {
		t.Errorf("%d lines say that the address is none, want 1:\n%s", n, e.log)
	}
}

// "Tell me when": each who waits hears it once, and only when an operator says so.
func TestOpen(t *testing.T) {
	e := newEnv(t)
	b := e.box()
	e.person("ann@example.org")
	bob, _ := e.person("bob@example.org")
	e.sql(`UPDATE users SET notification_prefs = '{"opened":{"email":false}}' WHERE id = $1`, bob)
	e.sql(`INSERT INTO invited_addresses (address) VALUES ('guest@example.org')`)
	e.sql(`INSERT INTO wishes (address, what) VALUES ('ann@example.org', 'vpn'), ('bob@example.org', 'vpn'), ('guest@example.org', 'vpn'),
		('stranger@example.org', 'vpn'), ('ann@example.org', 'gpu'), ('ann@example.org', 'invitation')`)

	if w, err := b.Asked(bg, "vpn"); err != nil || w != (Waiting{Known: 3, Unknown: 1}) {
		t.Errorf("who waits: %+v, %v", w, err)
	}
	for _, bad := range [][2]string{{"invitation", "/"}, {"", "/"}, {"vpn", "https://evil.example"}, {"vpn", ""}} {
		if n, err := b.Open(bg, bad[0], bad[1], false); !errors.Is(err, ErrBad) {
			t.Errorf("%q opens for %d, %v", bad, n, err)
		}
	}
	e.office.Set(standin.How{Old: true})
	if n, err := b.Open(bg, "vpn", "/vpn", false); n != 0 || err == nil {
		t.Errorf("%d were told of a mail that cannot leave: %v", n, err)
	}
	e.office.Set(standin.How{})
	e.states("nobody was told so far")

	// Two operators at once.
	var both sync.WaitGroup
	var mu sync.Mutex
	told := 0
	for range 2 {
		both.Go(func() {
			n, err := b.Open(bg, "vpn", "/vpn", false)
			mu.Lock()
			defer mu.Unlock()
			if told += n; err != nil {
				t.Error(err)
			}
		})
	}
	both.Wait()
	if told != 3 {
		t.Errorf("%d were told, want 3", told)
	}
	e.all(b)
	e.got("once each", "ann@example.org: What you waited for is here", "guest@example.org: What you waited for is here")
	if n, err := b.Open(bg, "vpn", "/vpn", true); err != nil || n != 1 {
		t.Errorf("then the stranger: %d, %v", n, err)
	}
	e.all(b)
	if n, err := b.Open(bg, "vpn", "/vpn", true); err != nil || n != 0 {
		t.Errorf("and nobody again: %d, %v", n, err)
	}
	e.got("and the stranger", "ann@example.org: What you waited for is here", "guest@example.org: What you waited for is here", "stranger@example.org: What you waited for is here")
	counts, trouble, err := b.Look(bg)
	if err != nil || fmt.Sprint(counts) != "[{opened sent 3} {opened stopped 1}]" || len(trouble) != 0 {
		t.Errorf("%v %v %v", counts, trouble, err)
	}
}

// Somebody is invited while the notification service is away, and then taken off the list: no mail says later that
// they can sign in. Whoever is invited again gets one mail.
func TestInvitedAndThenNot(t *testing.T) {
	e := newEnv(t)
	b, st := e.box(), store.New(e.pool)
	e.office.Set(standin.How{Status: 503})
	invite := func(address string) {
		t.Helper()
		if isNew, err := st.InviteAnd(bg, address, b.Invited); err != nil || !isNew {
			t.Fatalf("%s: new %t, %v", address, isNew, err)
		}
	}
	off := func(address string) {
		t.Helper()
		if was, err := st.Uninvite(bg, address); err != nil || !was {
			t.Fatalf("%s: was there %t, %v", address, was, err)
		}
	}
	invite("off@example.org")
	e.all(b) // one try, which fails
	off("off@example.org")
	invite("twice@example.org")
	off("twice@example.org")
	invite("twice@example.org")
	e.office.Set(standin.How{})
	e.due()
	e.all(b)
	e.got("one address is on the list", "twice@example.org: You are invited")

	// What the notification service has got already stays written down, or the same mail would leave once more.
	invite("handed@example.org")
	e.sql(`UPDATE mails SET handed_at = now() WHERE address = 'handed@example.org'`)
	off("handed@example.org")
	e.states("one was handed over", "invited sent 1", "invited waiting 0")
}

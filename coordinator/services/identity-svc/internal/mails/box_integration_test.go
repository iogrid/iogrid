//go:build integration

package mails

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/textproto"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	idb "github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/db"
	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	sharedmail "github.com/iogrid/iogrid/coordinator/shared/mail"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// These tests empty the PostgreSQL in DATABASE_URL, and talk to a mail server of their own.

var bg = context.Background()

// postOffice is a mail server that can fail in each of the ways that matter.
type postOffice struct {
	t    *testing.T
	addr string

	mu      sync.Mutex
	inbox   []*mail.Message
	halves  int           // mails that broke off before their dot
	closed  bool          // takes no connection
	refuses string        // the answer to an address
	answers string        // the answer after the dot; "" is yes
	hangsUp bool          // keeps the mail and says nothing after the dot
	slow    time.Duration // before the answer after the dot
	dot     chan struct{} // gets one for each dot
}

func newPostOffice(t *testing.T) *postOffice {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	o := &postOffice{t: t, addr: l.Addr().String(), dot: make(chan struct{}, 1000)}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go o.serve(conn)
		}
	}()
	return o
}

func (o *postOffice) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	o.mu.Lock()
	closed, refuses, answers, hangsUp, slow, dot := o.closed, o.refuses, o.answers, o.hangsUp, o.slow, o.dot
	o.mu.Unlock()
	if closed {
		return
	}
	c := textproto.NewConn(conn)
	_ = c.PrintfLine("220 ready")
	for {
		line, err := c.ReadLine()
		if err != nil {
			return
		}
		switch verb := strings.ToUpper(strings.Fields(line + " x")[0]); {
		case verb == "RCPT" && refuses != "":
			_ = c.PrintfLine("%s", refuses)
		case verb == "DATA":
			_ = c.PrintfLine("354 go on")
			body, err := io.ReadAll(c.DotReader())
			if err != nil {
				o.mu.Lock()
				o.halves++
				o.mu.Unlock()
				return
			}
			m, err := mail.ReadMessage(bufio.NewReader(bytes.NewReader(body)))
			if err != nil {
				o.t.Errorf("this is no mail: %v\n%s", err, body)
				return
			}
			o.mu.Lock()
			if answers == "" {
				o.inbox = append(o.inbox, m)
			}
			o.mu.Unlock()
			dot <- struct{}{}
			if hangsUp {
				return
			}
			time.Sleep(slow)
			if answers == "" {
				answers = "250 yes"
			}
			_ = c.PrintfLine("%s", answers)
		case verb == "QUIT":
			_ = c.PrintfLine("221 bye")
			return
		default:
			_ = c.PrintfLine("250 yes")
		}
	}
}

func (o *postOffice) set(change func(*postOffice)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	change(o)
}

// got is "address: subject" of all mails, in the order of the alphabet.
func (o *postOffice) got() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	all := []string{}
	for _, m := range o.inbox {
		subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
		if err != nil {
			o.t.Error(err)
		}
		all = append(all, m.Header.Get("To")+": "+subject)
	}
	slices.Sort(all)
	return all
}

type env struct {
	*testing.T
	pool   *pgxpool.Pool
	office *postOffice
	log    *bytes.Buffer
	logger *slog.Logger // one for all pods: it is what keeps two lines apart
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
	e := &env{T: t, pool: pool, office: newPostOffice(t), log: &bytes.Buffer{}}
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
	host, port, _ := net.SplitHostPort(e.office.addr)
	n, _ := strconv.Atoi(port)
	sender, err := sharedmail.NewSMTP(sharedmail.Config{Host: host, Port: n, From: "no-reply@site.example", FromName: "ioGrid"})
	if err != nil {
		e.Fatal(err)
	}
	b, err := New(e.pool, sender, site, true, e.logger)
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

// newest is the plain text of the mail that came last, and to whom.
func (o *postOffice) newest() (to, text string) {
	o.t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.inbox) == 0 {
		o.t.Fatal("no mail came")
	}
	m := o.inbox[len(o.inbox)-1]
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		o.t.Fatal(err)
	}
	part, err := multipart.NewReader(m.Body, params["boundary"]).NextPart()
	if err != nil {
		o.t.Fatal(err)
	}
	body, err := io.ReadAll(part)
	if err != nil {
		o.t.Fatal(err)
	}
	return m.Header.Get("To"), strings.ReplaceAll(string(body), "\r\n", "\n")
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

func (e *env) got(what string, want ...string) {
	e.Helper()
	if got := e.office.got(); !slices.Equal(got, append([]string{}, want...)) {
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
	m := e.office.inbox[0].Header
	if id := m.Get("Message-Id"); !strings.HasSuffix(id, "@site.example>") || m.Get("Auto-Submitted") != "auto-generated" || m.Get("From") != `"ioGrid" <no-reply@site.example>` {
		t.Errorf("the headers: %v", m)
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
		got, text := e.office.newest()
		if got != to || !strings.Contains(text, "\n"+says+"\n") || !strings.Contains(text, "\n"+site+opens+"\n") {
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
			if _, text := e.office.newest(); !strings.Contains(text, "\n"+site+at(in)+"\n") {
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

func TestServerIsAwayAndComesBack(t *testing.T) {
	e := newEnv(t)
	ann, _ := e.person("ann@example.org")
	b := e.box()
	e.office.set(func(o *postOffice) { o.closed = true })
	e.tell(b, silent(ann, "a computer", "since nine"), news.Taken)
	if n := e.all(b); n != 1 {
		t.Errorf("%d tries at once, want one", n)
	}
	e.states("it is away", "silent waiting 1")
	for i, answer := range []string{"451 not now", "421 not now either"} {
		e.office.set(func(o *postOffice) { o.closed, o.answers = false, answer })
		e.due()
		e.all(b)
		e.states(answer, fmt.Sprint("silent waiting ", i+2))
	}
	e.got("nothing yet")
	e.office.set(func(o *postOffice) { o.answers = "" })
	e.due()
	e.all(e.box())
	e.states("it is back", "silent sent 4")
	e.got("it is back", "ann@example.org: Your computer is silent")

	// Away until nobody wants to know it any more.
	e.office.set(func(o *postOffice) { o.closed = true })
	e.tell(b, silent(ann, "another", "since nine, another"), news.Taken)
	e.all(b)
	e.sql(`UPDATE mails SET next_at = now(), ends_at = now() WHERE state = 'waiting'`)
	e.office.set(func(o *postOffice) { o.closed = false })
	e.all(b)
	e.states("too late", "silent late 2", "silent sent 4")

	// An address that the server does not take, before the mail and after it.
	for i, set := range []func(*postOffice){
		func(o *postOffice) { o.refuses = "550 no such mailbox" },
		func(o *postOffice) { o.refuses, o.answers = "", "554 not this one" },
	} {
		e.office.set(set)
		e.tell(b, silent(ann, fmt.Sprint("refused ", i), fmt.Sprint("refused ", i)), news.Taken)
		e.all(b)
	}
	e.office.set(func(o *postOffice) { o.answers = "" })
	e.due()
	e.all(b)
	e.states("refused", "silent late 2", "silent refused 1", "silent refused 1", "silent sent 4")
	e.got("only the one", "ann@example.org: Your computer is silent")
}

// The service ends, or loses the server, at each place where it matters.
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

	// Before the dot: it is sent once, by the pod that comes after.
	old := take("before the dot")
	if n := e.all(e.box()); n != 0 {
		t.Error("two pods have the same mail")
	}
	e.due()
	e.all(e.box())
	e.got("after the restart", "ann@example.org: Your computer is silent")
	// The first pod was not dead, only slow. It is at its dot now, and does not make it.
	host, port, _ := net.SplitHostPort(e.office.addr)
	n, _ := strconv.Atoi(port)
	sender, err := sharedmail.NewSMTP(sharedmail.Config{Host: host, Port: n, From: "no-reply@site.example"})
	if err != nil {
		t.Fatal(err)
	}
	err = sender.Send(bg, sharedmail.Message{To: old.address, Subject: "again", TextBody: "again", HTMLBody: "again",
		Handover: func(ctx context.Context) error { return b.handOver(ctx, old) }})
	if !errors.Is(err, errTaken) {
		t.Errorf("the slow pod: %v", err)
	}
	for range 200 { // the server sees the end of the connection a moment later
		e.office.mu.Lock()
		halves := e.office.halves
		e.office.mu.Unlock()
		if halves == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if e.office.halves != 1 {
		t.Errorf("the server saw %d mails break off, want 1", e.office.halves)
	}
	e.got("the slow pod", "ann@example.org: Your computer is silent")

	// After the dot: nobody knows, and it is not sent again.
	if err := b.handOver(bg, take("after the dot")); err != nil {
		t.Fatal(err)
	}
	e.due()
	e.all(e.box())
	e.states("after the dot", "silent sent 2", "silent unsure 2")
	e.office.set(func(o *postOffice) { o.hangsUp = true })
	e.tell(b, silent(ann, "no answer", "no answer"), news.Taken)
	e.all(b)
	e.office.set(func(o *postOffice) { o.hangsUp = false })
	e.due()
	e.all(e.box())
	e.states("no answer", "silent sent 2", "silent unsure 1", "silent unsure 2")
	e.got("the server had it", "ann@example.org: Your computer is silent", "ann@example.org: Your computer is silent")

	// A pod that is told to end finishes the mail in its hand, and begins no other one.
	e.office.set(func(o *postOffice) { o.slow, o.dot = 300*time.Millisecond, make(chan struct{}, 9) })
	e.tell(b, silent(ann, "the last", "the last"), news.Taken)
	e.tell(b, silent(ann, "for the next pod", "for the next pod"), news.Taken)
	ctx, stop := context.WithCancel(bg)
	done := make(chan struct{})
	go func() { defer close(done); b.Run(ctx) }()
	<-e.office.dot
	stop()
	<-done
	e.states("at the end of a pod", "silent sent 1", "silent sent 2", "silent unsure 1", "silent unsure 2", "silent waiting 0")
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
	e.got("switched off, and gone", "ann@example.org: Your phone is kept until at least 25 January")
	e.states("switched off, and gone", "kept sent 1", "silent stopped 1", "silent stopped 1")

	// What she has written into her profile is no address of hers.
	e.sql(`UPDATE users SET primary_email = 'eve@example.org', notification_prefs = NULL WHERE id = $1`, ann)
	e.tell(b, silent(ann, "another of hers", "another of hers"), news.Taken)
	e.all(b)
	e.got("an address that nobody has proven", "ann@example.org: Your computer is silent", "ann@example.org: Your phone is kept until at least 25 January")
	e.sql(`UPDATE identifiers SET verified = false WHERE user_id = $1`, ann)
	e.tell(b, silent(ann, "a third of hers", "a third of hers"), news.Taken)
	e.all(b)
	if n := len(e.office.got()); n != 2 {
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

// While the switch is off nothing is written, so that nothing leaves on the day it is put on.
func TestSwitchedOff(t *testing.T) {
	e := newEnv(t)
	ann, _ := e.person("ann@example.org")
	e.sql(`INSERT INTO wishes (address, what) VALUES ('ann@example.org', 'vpn')`)
	off, err := New(e.pool, nil, site, false, slog.New(slog.DiscardHandler))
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
	off.Run(bg) // returns at once
	e.states("off")
	for _, bad := range []string{"", "site.example", "ftp://site.example", "https://a:b@site.example", "https://site.example?x=1"} {
		if _, err := New(e.pool, nil, bad, true, nil); err == nil {
			t.Errorf("%q is an address of a website", bad)
		}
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
	e.got("once each", "ann@example.org: The VPN is open", "guest@example.org: The VPN is open")
	if n, err := b.Open(bg, "vpn", "/vpn", true); err != nil || n != 1 {
		t.Errorf("then the stranger: %d, %v", n, err)
	}
	e.all(b)
	if n, err := b.Open(bg, "vpn", "/vpn", true); err != nil || n != 0 {
		t.Errorf("and nobody again: %d, %v", n, err)
	}
	e.got("and the stranger", "ann@example.org: The VPN is open", "guest@example.org: The VPN is open", "stranger@example.org: The VPN is open")
	counts, trouble, err := b.Look(bg)
	if err != nil || fmt.Sprint(counts) != "[{opened sent 3} {opened stopped 1}]" || len(trouble) != 0 {
		t.Errorf("%v %v %v", counts, trouble, err)
	}
}

// Somebody is invited while the mail server is away, and then taken off the list: no mail says later that
// they can sign in. Whoever is invited again gets one mail.
func TestInvitedAndThenNot(t *testing.T) {
	e := newEnv(t)
	b, st := e.box(), store.New(e.pool)
	e.office.set(func(o *postOffice) { o.closed = true })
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
	e.office.set(func(o *postOffice) { o.closed = false })
	e.due()
	e.all(b)
	if got := e.office.got(); len(got) != 1 || !strings.HasPrefix(got[0], "twice@example.org: ") {
		t.Errorf("one address is on the list, and the mailboxes have %q", got)
	}

	// What the mail server has got already stays written down, or the same mail would leave once more.
	invite("handed@example.org")
	e.sql(`UPDATE mails SET handed_at = now() WHERE address = 'handed@example.org'`)
	off("handed@example.org")
	e.states("one was handed over", "invited sent 1", "invited waiting 0")
}

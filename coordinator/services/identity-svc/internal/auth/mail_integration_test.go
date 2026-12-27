//go:build integration

package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	mathrand "math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// asks returns how a program asks at the API and how the website asks for the
// person in front of it. Both say whether the answer was yes.
func (p people) asks(sourceIP string) map[Door]func(email string) bool {
	ctx := context.Background()
	return map[Door]func(string) bool{
		DoorAPI: func(email string) bool {
			p.Helper()
			resp, err := p.svc.RequestMagicLink(ctx, email, "", sourceIP, store.IntentSignIn)
			if err != nil && !errors.Is(err, ErrTooManyMails) {
				p.Errorf("%s asks for a link: %v", email, err)
			}
			p.svc.Wait()
			return resp.Accepted
		},
		DoorWebsite: func(email string) bool {
			p.Helper()
			counted, err := p.svc.CountMail(ctx, DoorWebsite, email, sourceIP)
			if err != nil {
				return false
			}
			// The person has the answer. What follows is seen by nobody.
			address, err := plainAddress(email)
			if err != nil {
				p.Fatal(err)
			}
			p.svc.mailLink(ctx, DoorWebsite, sourceIP, counted, &store.MagicLinkToken{
				TokenHash: rand.Text(), Email: address, Intent: store.IntentSignIn, ExpiresAt: time.Now().Add(time.Minute),
			}, mail.Message{To: address})
			return true
		},
	}
}

// mailed returns how many mails went to an address since the last call.
func (p people) mailed(email string) (n int) {
	p.svc.Wait()
	kept := p.sender.Inbox[:0]
	for _, m := range p.sender.Inbox {
		if m.To == email {
			n++
		} else {
			kept = append(kept, m)
		}
	}
	p.sender.Inbox = kept
	return n
}

// Nobody can use up at one door what a person needs at another.
func TestEachDoorHasItsOwnCount(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	const email = "kate@example.org"
	kate := p.webLink(email)
	for _, address := range []string{email, "nobody@example.org"} {
		asks := p.asks(home)
		ways := map[Door]func() bool{
			DoorAPI:     func() bool { return asks[DoorAPI](address) },
			DoorWebsite: func() bool { return asks[DoorWebsite](address) },
		}
		if address == email {
			ways[DoorStepUp] = func() bool { return p.svc.RequestStepUp(ctx, kate.ID, home) == nil }
			ways[DoorConsole] = func() bool {
				yes, err := p.svc.MailLeaves(ctx, DoorConsole, address)
				return yes && err == nil
			}
		}
		for door, ask := range ways {
			yes := 0
			for range 7 {
				if ask() {
					yes++
				}
			}
			if yes != 3 {
				t.Errorf("%s at the door %s: %d of 7 links, want 3", address, door, yes)
			}
		}
	}
	if n := p.mailed(email); n != 9 {
		t.Errorf("%d mails to %s, want 3 for the API, the step-up and the website", n, email)
	}
	if n := p.mailed("nobody@example.org"); n != 6 {
		t.Errorf("%d mails to an address without an account, want 6", n)
	}
}

// A caller who has had his mails, also all together whose address is not known,
// gets the answers of before. Only an address with an account still gets a mail,
// and none of this uses up what it has at another caller.
func TestWhoHasAnAccountWaitsForNobody(t *testing.T) {
	for caller, most := range map[string]int{home: 4, "10.42.0.1": 6} {
		p := newPeople(t)
		var log bytes.Buffer
		p.svc.Logger = slog.New(slog.NewTextHandler(&log, nil))
		p.svc.MagicLinkPerIPPerHour, p.svc.MagicLinkUnknownIPPerHour = 4, 6
		p.webLink("kate@example.org")
		p.webLink("kate+shop@example.org")
		p.webLink("ann@xn--bcher-kva.example")
		gone := p.webLink("gone@example.org")
		if err := p.svc.Store.SoftDeleteUser(context.Background(), nil, gone.ID); err != nil {
			t.Fatal(err)
		}
		ben := p.webLink("ben@example.org").ID
		if _, err := p.svc.Store.UpdateUserProfile(context.Background(), nil, ben, "", "written@example.org", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := p.db.Exec(context.Background(), `INSERT INTO identifiers (user_id, kind, email, verified) VALUES ($1, 'magic_link', 'unproven@example.org', false)`, ben); err != nil {
			t.Fatal(err)
		}
		for _, door := range []Door{DoorAPI, DoorWebsite} {
			ask, left := p.asks(caller)[door], 0
			for i := range 20 {
				address := fmt.Sprintf("stranger%d@example.org", i)
				if !ask(address) {
					t.Errorf("%s, %s: %s was refused", caller, door, address)
				}
				left += p.mailed(address)
			}
			if left != most {
				t.Errorf("%s, %s: %d mails to addresses without an account, want %d", caller, door, left, most)
			}
			if n := p.count(`SELECT count(*) FROM magic_link_tokens WHERE email LIKE 'stranger%'`); n%most != 0 || n > 2*most {
				t.Errorf("%s, %s: %d links were written down for %d mails", caller, door, n, left)
			}
			const elsewhere = "198.51.100.7"
			for address, want := range map[string]int{
				"kate@example.org": 3, "kate+shop@example.org": 3, "ann@bücher.example": 3, // these have an account
				"nobody@example.org": 0, "gone@example.org": 0, "written@example.org": 0, "unproven@example.org": 0,
			} {
				p.svc.MagicLinkPerIPPerHour = 4
				for i := range 5 {
					if !ask(address) {
						t.Errorf("%s, %s: ask %d for %s was refused", caller, door, i+1, address)
					}
				}
				if n := p.mailed(address); n != want {
					t.Errorf("%s, %s: %d mails to %s, want %d", caller, door, n, address, want)
				}
				p.svc.MagicLinkPerIPPerHour = 1000
				for i := range 5 {
					if yes := p.asks(elsewhere)[door](address); yes != (i < 3) {
						t.Errorf("%s, %s: ask %d for %s from elsewhere: %v", caller, door, i+1, address, yes)
					}
				}
				if n := p.mailed(address); n != 3 {
					t.Errorf("%s, %s: %d mails to %s from elsewhere, want 3", caller, door, n, address)
				}
			}
			p.svc.MagicLinkPerIPPerHour = 4
		}
		// Only the log says it: of the strangers, 2 for each of the three with an account
		// and 5 for each of the other four.
		want := 2 * (20 - most + 3*2 + 5*4)
		if n := strings.Count(log.String(), "a sign-in link stays here"); n != want || strings.Contains(log.String(), "stranger") {
			t.Errorf("%s: %d lines for the mails that stayed, want %d without an address:\n%s", caller, n, want, log.String())
		}
	}
}

// The same asks, by chance, twice: once kate, boss and ann+news have an account,
// once nobody has one. Whatever is asked for:
//   - the answers are the same, and so are the mails to everybody else,
//   - who has an account gets a mail for each ask, or has had three in this hour,
//   - who is refused has had three,
//   - a mailbox without an account gets six at a door, however it is spelled.
//
// A draw may hold hardly an ask for one of the three. It says nothing, and the next one is made.
func TestWhateverIsAskedFor(t *testing.T) {
	for range 10 {
		seed := mathrand.Uint64()
		t.Logf("seed %d", seed)
		if whateverIsAskedFor(t, seed) {
			return
		}
	}
	t.Error("ten draws in a row say nothing")
}

func whateverIsAskedFor(t *testing.T, seed uint64) (says bool) {
	t.Helper()
	accounts := []string{"kate@example.org", "boss@bücher.example", "ann+news@example.org"}
	with, without := asksByChance(t, seed, accounts...), asksByChance(t, seed)
	boxes := map[string]int{}
	for i, one := range with {
		other := without[i]
		if one.yes != other.yes {
			t.Fatalf("ask %d for %s at the %s: %v with an account, %v without", i, one.address, one.door, one.yes, other.yes)
		}
		if known := slices.Contains(accounts, one.address); !known && one.left != other.left {
			t.Fatalf("ask %d for %s at the %s: %d and %d mails to somebody without an account", i, one.address, one.door, one.left, other.left)
		} else if known && one.yes && !one.fails && one.left == 0 && one.before < 3 {
			t.Fatalf("ask %d: no mail to %s at the %s after %d", i, one.address, one.door, one.before)
		}
		for _, a := range []chanceAsk{one, other} {
			if !a.yes && a.before < 3 {
				t.Fatalf("ask %d: %s is refused at the %s after %d mails", i, a.address, a.door, a.before)
			}
		}
		boxes[string(other.door)+" "+mailbox(other.address)] += other.left
	}
	for box, n := range boxes {
		if n > 6 {
			t.Errorf("%d mails to %s, want 6 at most", n, box)
		}
	}
	for _, email := range accounts {
		if n := boxes["website "+mailbox(email)]; n < 3 {
			t.Logf("%d mails to %s: these asks say nothing", n, email)
			return false
		}
	}
	return true
}

// chanceAsk is one ask: what was seen, how many mails left for it, and how many had
// left to this address at this door before.
type chanceAsk struct {
	address      string
	door         Door
	fails, yes   bool
	left, before int
}

func asksByChance(t *testing.T, seed uint64, accounts ...string) (all []chanceAsk) {
	t.Helper()
	chance, p := mathrand.New(mathrand.NewPCG(seed, 0)), newPeople(t)
	for _, email := range accounts {
		p.webLink(email)
	}
	p.svc.Logger = slog.New(slog.DiscardHandler)
	p.svc.MagicLinkPerIPPerHour, p.svc.MagicLinkUnknownIPPerHour = 12, 20
	spellings := []string{
		"kate@example.org", "KATE@example.org", "Kate@Example.ORG", "kate+1@example.org", "kate+2@example.org", "kate+3@example.org", "kate+4@example.org",
		"boss@bücher.example", "boss@xn--bcher-kva.example", "BOSS@BÜCHER.example", "boss+1@bücher.example", "boss+2@xn--bcher-kva.example", "boss+3@bücher.example", "boss+4@bücher.example",
		"ann+news@example.org", "ann@example.org", "ann+1@example.org", "ann+2@example.org", "ann+3@example.org",
		"nora@example.org", "nora+1@example.org", "nora+2@example.org", "nora+3@example.org", "nora+4@example.org",
	}
	for i := range 20 {
		spellings = append(spellings, fmt.Sprintf("stranger%d@example.org", i))
	}
	callers := []string{home, "198.51.100.7", "2001:db8::7", "10.42.0.1", ""}
	sent := map[string]int{}
	for range 1500 {
		email, caller := spellings[chance.IntN(len(spellings))], callers[chance.IntN(len(callers))]
		address, err := plainAddress(email)
		if err != nil {
			t.Fatal(err)
		}
		a := chanceAsk{address: address, door: []Door{DoorAPI, DoorWebsite}[chance.IntN(2)], fails: chance.IntN(4) == 0}
		if p.sender.Fail = nil; a.fails {
			p.sender.Fail = errors.New("452 no room")
		}
		key := string(a.door) + " " + address
		a.before = sent[key]
		a.yes = p.asks(caller)[a.door](email)
		a.left = p.mailed(address)
		sent[key] += a.left
		all = append(all, a)
	}
	return all
}

// heldMail sends nothing until it is let go.
type heldMail struct {
	*mail.MemorySender
	letGo chan struct{}
}

func (h heldMail) Send(ctx context.Context, m mail.Message) error {
	<-h.letGo
	return h.MemorySender.Send(ctx, m)
}

// The answer comes while the mail server hangs and while nobody can read who has an
// account: so neither can show in it, or in its time.
func TestTheAnswerWaitsForNoMailAndForNoAccount(t *testing.T) {
	p := newPeople(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p.webLink("kate@example.org")
	p.svc.MagicLinkUnknownIPPerHour = 1
	held := heldMail{p.sender, make(chan struct{})}
	p.svc.Mail = held
	tx, err := p.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE identifiers IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	var answers []string
	for _, address := range []string{"first@example.org", "kate@example.org", "nobody@example.org"} {
		request, over := context.WithCancel(ctx)
		resp, err := p.svc.RequestMagicLink(request, address, "", "10.42.0.1", store.IntentSignIn)
		over() // as a server does it with the answer
		_, err2 := p.svc.CountMail(ctx, DoorWebsite, address, "10.42.0.1")
		answers = append(answers, fmt.Sprint(resp, err, err2))
	}
	if ctx.Err() != nil {
		t.Error("the answer waited")
	}
	if answers[0] != answers[1] || answers[1] != answers[2] {
		t.Errorf("the answers differ: %q", answers)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	close(held.letGo)
	if n := p.mailed("kate@example.org"); n != 1 {
		t.Errorf("%d mails to the address with an account, want 1", n)
	}
	if n := p.mailed("first@example.org") + p.mailed("nobody@example.org"); n != 1 {
		t.Errorf("%d mails to the other two, want 1", n)
	}
}

// silentMail is a mail server that says nothing. It writes down how long a mail waits
// for it, instead of waiting.
type silentMail struct{ waits *time.Duration }

func (s silentMail) Send(ctx context.Context, _ mail.Message) error {
	until, _ := ctx.Deadline()
	*s.waits = time.Until(until)
	return context.DeadlineExceeded
}

// The pod gives the service 30 seconds to end (TestPodsWaitForTheStop). A mail that is
// on its way uses less, and the 2 seconds in which it is given back have room, too.
func TestAMailWaitsLessThanThePod(t *testing.T) {
	p := newPeople(t)
	var waits time.Duration
	p.svc.Mail = silentMail{&waits}
	if !p.asks(home)[DoorAPI]("kate@example.org") {
		t.Fatal("refused")
	}
	if waits < 15*time.Second || waits > 27*time.Second {
		t.Errorf("a mail waits %s for its server, want 15 to 27 seconds", waits)
	}
}

// A mail that did not leave counts for nobody.
func TestAMailThatFailsIsGivenBack(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	p.svc.MagicLinkPerIPPerHour = 4
	p.webLink("kate@example.org")
	ask := p.asks(home)
	fail := func(what string, door Door, times int, addresses ...string) {
		t.Helper()
		p.sender.Fail = errors.New("452 no room")
		for range times {
			for _, address := range addresses {
				if !ask[door](address) {
					t.Fatalf("%s, %s: %s is refused, and there was no mail", what, door, address)
				}
			}
		}
		p.sender.Fail = nil
	}
	for _, door := range []Door{DoorAPI, DoorWebsite} {
		fail("within the limit", door, 9, "kate@example.org", "nobody@example.org", "nobody+1@example.org")
		yes := 0
		for i := range 9 {
			ask[door](fmt.Sprintf("other%d@example.org", i))
			yes += p.mailed(fmt.Sprintf("other%d@example.org", i))
		}
		if yes != 4 {
			t.Errorf("%s: %d mails for the caller after the failed ones, want 4", door, yes)
		}
		fail("the caller has had his mails", door, 9, "kate@example.org", "nobody@example.org")
		for range 5 {
			ask[door]("kate@example.org")
		}
		if n := p.mailed("kate@example.org"); n != 3 {
			t.Errorf("%s: %d mails to the address with an account after the failed ones, want 3", door, n)
		}
	}

	// A database that takes no link.
	caller := p.asks("198.51.100.7")
	away := func(table string) (back func()) {
		t.Helper()
		if _, err := p.db.Exec(ctx, "ALTER TABLE "+table+" RENAME TO away"); err != nil {
			t.Fatal(err)
		}
		return func() {
			t.Helper()
			if _, err := p.db.Exec(ctx, "ALTER TABLE away RENAME TO "+table); err != nil {
				t.Fatal(err)
			}
		}
	}
	back := away("magic_link_tokens")
	for range 9 {
		if !caller[DoorAPI]("ben@example.org") {
			t.Fatal("refused without a table, and there was no mail")
		}
	}
	if n := p.mailed("ben@example.org"); n != 0 {
		t.Errorf("%d mails with a link that nobody has written down", n)
	}
	back()
	for i := range 4 {
		if yes := caller[DoorAPI]("ben@example.org"); yes != (i < 3) {
			t.Errorf("ask %d after the database is back: %v", i+1, yes)
		}
	}
	if n := p.mailed("ben@example.org"); n != 3 {
		t.Errorf("%d mails after the database is back, want 3", n)
	}

	// The caller has had his mails, and nobody can say who has an account: no mail
	// leaves, and none is counted.
	p.webLink("eve@example.org")
	back = away("identifiers")
	for range 9 {
		if !ask[DoorAPI]("eve@example.org") {
			t.Fatal("refused, and there was no mail")
		}
	}
	if n := p.mailed("eve@example.org"); n != 0 {
		t.Errorf("%d mails to an address that nobody could look for", n)
	}
	back()
	for range 5 {
		ask[DoorAPI]("eve@example.org")
	}
	if n := p.mailed("eve@example.org"); n != 3 {
		t.Errorf("%d mails to the address with an account after that, want 3", n)
	}
}

// mailbag gives each mail on as it is sent.
type mailbag chan string

func (b mailbag) Send(_ context.Context, m mail.Message) error {
	b <- m.To
	return nil
}

func TestTheNoticeOfAJoinGoesToProvenAddresses(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	mails := make(mailbag, 10)
	p.svc.Mail = mails
	arrived := func(n int) (to []string) {
		t.Helper()
		for range n {
			select {
			case address := <-mails:
				to = append(to, address)
			case <-time.After(10 * time.Second):
				t.Fatalf("mails to %v, want %d", to, n)
			}
		}
		select {
		case address := <-mails:
			t.Errorf("one more mail, to %s", address)
		case <-time.After(300 * time.Millisecond):
		}
		slices.Sort(to)
		return to
	}
	join := func(name string, primary string) {
		t.Helper()
		user := p.webLink(name + "@example.org")
		if _, err := p.svc.Store.UpdateUserProfile(ctx, nil, user.ID, "", primary, ""); err != nil {
			t.Fatal(err)
		}
		p.web(SignIn{Kind: store.KindGoogle, Subject: name, Email: name + ".new@example.org", OtherEmails: []string{name + "@example.org"}})
	}

	// Written there by the person, proven by nobody.
	join("ann", "somebody.else@example.org")
	if to := arrived(2); !slices.Equal(to, []string{"ann.new@example.org", "ann@example.org"}) {
		t.Errorf("the notice went to %v", to)
	}

	// Proven by another sign-in of the same person.
	ben := p.webLink("ben@example.org")
	if _, err := p.db.Exec(ctx, `INSERT INTO identifiers (id, user_id, kind, subject, email, verified) VALUES ($1, $2, 'magic_link', 'ben.first@example.org', 'ben.first@example.org', true)`, uuid.New(), ben.ID); err != nil {
		t.Fatal(err)
	}
	join("ben", "Ben.First@example.org")
	if to := arrived(3); !slices.Equal(to, []string{"Ben.First@example.org", "ben.new@example.org", "ben@example.org"}) {
		t.Errorf("the notice went to %v", to)
	}

	// The same, proven at an earlier time in the other form of its domain.
	cat := p.webLink("cat@example.org")
	if _, err := p.db.Exec(ctx, `INSERT INTO identifiers (user_id, kind, email, verified) VALUES ($1, 'magic_link', 'cat.first@xn--bcher-kva.example', true)`, cat.ID); err != nil {
		t.Fatal(err)
	}
	join("cat", "cat.first@bücher.example")
	if to := arrived(3); !slices.Equal(to, []string{"cat.first@bücher.example", "cat.new@example.org", "cat@example.org"}) {
		t.Errorf("the notice went to %v", to)
	}
}

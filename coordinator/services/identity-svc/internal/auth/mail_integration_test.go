//go:build integration

package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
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
			return resp.Accepted
		},
		DoorWebsite: func(email string) bool {
			p.Helper()
			if err := p.svc.CountMail(ctx, DoorWebsite, email); err != nil {
				return false
			}
			// The person has the answer. What follows is seen by nobody.
			p.svc.mailLink(ctx, DoorWebsite, sourceIP, &store.MagicLinkToken{
				TokenHash: rand.Text(), Email: email, Intent: store.IntentSignIn, ExpiresAt: time.Now().Add(time.Minute),
			}, mail.Message{To: email})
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
	const email, home = "kate@example.org", "203.0.113.7"
	kate := p.webLink(email)
	for _, address := range []string{email, "nobody@example.org"} {
		asks := p.asks(home)
		ways := map[Door]func() bool{
			DoorAPI:     func() bool { return asks[DoorAPI](address) },
			DoorWebsite: func() bool { return asks[DoorWebsite](address) },
			DoorConsole: func() bool { return p.svc.CountMail(ctx, DoorConsole, address) == nil },
		}
		if address == email {
			ways[DoorStepUp] = func() bool { return p.svc.RequestStepUp(ctx, kate.ID, home) == nil }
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

// The count of a caller, also the common one of all whose address is not known, is
// for addresses without an account. Who has one gets the mail, and the answer is
// the same for both, so it tells nobody who has an account.
func TestWhoHasAnAccountWaitsForNobody(t *testing.T) {
	for caller, most := range map[string]int{"203.0.113.7": 4, "10.42.0.1": 6} {
		p := newPeople(t)
		var log bytes.Buffer
		p.svc.Logger = slog.New(slog.NewTextHandler(&log, nil))
		p.svc.MagicLinkPerIPPerHour, p.svc.MagicLinkUnknownIPPerHour = 4, 6
		p.webLink("kate@example.org")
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
		for door, ask := range p.asks(caller) {
			// With an account: not counted for the caller.
			for range 2 {
				if !ask("kate@example.org") {
					t.Errorf("%s, %s: a link was refused", caller, door)
				}
			}
			left := 0
			for i := range 20 {
				address := fmt.Sprintf("stranger%d@example.org", i)
				if !ask(address) {
					t.Errorf("%s, %s: the answer for an address without an account is another one", caller, door)
				}
				left += p.mailed(address)
			}
			if left != most {
				t.Errorf("%s, %s: %d mails to addresses without an account, want %d", caller, door, left, most)
			}
			if n := p.count(`SELECT count(*) FROM magic_link_tokens WHERE email LIKE 'stranger%'`); n%most != 0 || n > 2*most {
				t.Errorf("%s, %s: %d links were written down for %d mails", caller, door, n, left)
			}
			for address, want := range map[string]int{
				"kate@example.org": 1 + 2, "ann@bücher.example": 3, // both have an account
				"nobody@example.org": 0, "gone@example.org": 0, "written@example.org": 0, "unproven@example.org": 0,
			} {
				for i := range 5 {
					before := 0
					if address == "kate@example.org" {
						before = 2
					}
					if yes := ask(address); yes != (before+i < 3) {
						t.Errorf("%s, %s: ask %d for %s: %v", caller, door, before+i+1, address, yes)
					}
				}
				if n := p.mailed(address); n != want {
					t.Errorf("%s, %s: %d mails to %s, want %d", caller, door, n, address, want)
				}
			}
		}
		// Only the log says it: for the strangers, and three times for each of the four.
		p.svc.Wait()
		if n := strings.Count(log.String(), "a sign-in link stays here"); n != 2*(20-most+3*4) || strings.Contains(log.String(), "stranger") {
			t.Errorf("%s: %d lines for the mails that stayed, want %d without an address:\n%s", caller, n, 2*(20-most+3*4), log.String())
		}
	}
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
		answers = append(answers, fmt.Sprint(resp, err, p.svc.CountMail(ctx, DoorWebsite, address)))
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

// A mail that did not leave counts for nobody.
func TestAMailThatFailsIsGivenBack(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	p.svc.MagicLinkPerIPPerHour = 4
	p.webLink("kate@example.org")
	ask := p.asks("203.0.113.7")
	failed := errors.New("452 no room")
	for _, door := range []Door{DoorAPI, DoorWebsite} {
		p.sender.Fail = failed
		for range 9 {
			for _, address := range []string{"kate@example.org", "nobody@example.org"} {
				if !ask[door](address) {
					t.Fatalf("%s: %s is refused, and there was no mail", door, address)
				}
				p.svc.Wait()
			}
		}
		p.sender.Fail = nil
		yes := 0
		for i := range 9 {
			ask[door](fmt.Sprintf("other%d@example.org", i))
			yes += p.mailed(fmt.Sprintf("other%d@example.org", i))
		}
		if yes != 4 {
			t.Errorf("%s: %d mails for the caller after the failed ones, want 4", door, yes)
		}
		// The caller has no mails left. Whoever has an account gets nothing back
		// now, as nobody else: who asks could see the difference.
		for _, address := range []string{"kate@example.org", "nobody@example.org"} {
			p.sender.Fail, yes = failed, 0
			for range 9 {
				if ask[door](address) {
					yes++
				}
				p.svc.Wait()
			}
			p.sender.Fail = nil
			if yes != 3 {
				t.Errorf("%s: %d answers for %s that a link was made, want 3", door, yes, address)
			}
		}
	}

	// A database that takes no link.
	caller := p.asks("198.51.100.7")
	if _, err := p.db.Exec(ctx, `ALTER TABLE magic_link_tokens RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	for range 9 {
		if !caller[DoorAPI]("ben@example.org") {
			t.Fatal("refused without a table, and there was no mail")
		}
		p.svc.Wait()
	}
	if n := p.mailed("ben@example.org"); n != 0 {
		t.Errorf("%d mails with a link that nobody has written down", n)
	}
	if _, err := p.db.Exec(ctx, `ALTER TABLE away RENAME TO magic_link_tokens`); err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		if yes := caller[DoorAPI]("ben@example.org"); yes != (i < 3) {
			t.Errorf("ask %d after the database is back: %v", i+1, yes)
		}
	}
	if n := p.mailed("ben@example.org"); n != 3 {
		t.Errorf("%d mails after the database is back, want 3", n)
	}

	// Nobody can say who has an account: the mail stays here and is given back.
	if _, err := p.db.Exec(ctx, `ALTER TABLE identifiers RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	for range 9 {
		if !caller[DoorAPI]("eve@example.org") {
			t.Fatal("refused, and there was no mail")
		}
		p.svc.Wait()
	}
	if n := p.mailed("eve@example.org"); n != 0 {
		t.Errorf("%d mails to an address that nobody could look for", n)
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

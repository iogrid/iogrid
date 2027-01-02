//go:build integration

package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// postOffice stands in for the notification service.
type postOffice struct {
	mu   sync.Mutex
	away error // no mail can leave
	lost error // it takes none
	sent []string
}

func (o *postOffice) Ready(context.Context) error { return o.away }

func (o *postOffice) SendCode(_ context.Context, to, code string, goodFor time.Duration) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, fmt.Sprint(to, " ", code, " ", goodFor))
	return o.lost
}

const (
	laptop = "the-secret-in-the-cookie-of-her-laptop"
	other  = "the-secret-in-the-cookie-of-somebody-else"
)

type codes struct {
	people
	office *postOffice
	log    *bytes.Buffer
}

func newCodes(t *testing.T) codes {
	c := codes{newPeople(t), &postOffice{}, &bytes.Buffer{}}
	c.svc.Notices = c.office
	c.svc.MagicLinkPerIPPerHour = 1000
	c.svc.Logger = slog.New(slog.NewTextHandler(c.log, nil))
	return c
}

// ask returns the code that was mailed, or "".
func (c codes) ask(email, browser string) string {
	c.Helper()
	c.office.sent = nil
	if err := c.svc.AskForCode(context.Background(), email, browser, "203.0.113.7", false); err != nil {
		c.Fatalf("%s asks for a code: %v", email, err)
	}
	c.svc.Wait()
	if len(c.office.sent) == 0 {
		return ""
	}
	var to, code, good string
	if _, err := fmt.Sscan(c.office.sent[0], &to, &code, &good); err != nil || len(c.office.sent) != 1 || to != email || good != "10m0s" {
		c.Fatalf("mailed: %v", c.office.sent)
	}
	return code
}

func (c codes) use(what, email, browser, code string, want error) {
	c.Helper()
	if err := c.svc.UseCode(context.Background(), email, browser, code); !errors.Is(err, want) || (want == nil) != (err == nil) {
		c.Errorf("%s: %v, want %v", what, err, want)
	}
}

func (c codes) refused(what, email string, want error) {
	c.Helper()
	if err := c.svc.AskForCode(context.Background(), email, laptop, "203.0.113.7", false); !errors.Is(err, want) {
		c.Errorf("%s: %v, want %v", what, err, want)
	}
}

// ago makes every question older.
func (c codes) ago(d time.Duration) {
	c.Helper()
	if _, err := c.db.Exec(context.Background(), `UPDATE sign_in_codes SET asked_at = asked_at - make_interval(secs => $1)`, d.Seconds()); err != nil {
		c.Fatal(err)
	}
}

// not returns six digits that are not this code.
func not(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestCode_WorksOnceForThisAddressInThisBrowser(t *testing.T) {
	c := newCodes(t)
	code := c.ask(ann, laptop)
	if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(code) {
		t.Fatalf("the code is %q", code)
	}
	c.use("another browser", ann, other, code, store.ErrCodeOld)
	c.use("another address", "bob@example.org", laptop, code, store.ErrCodeOld)
	c.use("no code", ann, laptop, "", store.ErrCodeWrong)
	c.use("no browser", ann, "", code, ErrNoBrowser)
	c.use("capitals are the same address", "ANN@Example.org", laptop, code, nil)
	c.use("a second time", ann, laptop, code, store.ErrCodeOld)
	if left := c.count(`SELECT count(*) FROM users`); left != 0 {
		t.Errorf("a code makes %d users; SignInUser does that", left)
	}
}

func TestCode_Ages(t *testing.T) {
	c := newCodes(t)
	code := c.ask(ann, laptop)
	c.ago(9*time.Minute + 50*time.Second)
	c.use("wrong, before the ten minutes are over", ann, laptop, not(code), store.ErrCodeWrong)
	c.ago(11 * time.Second)
	c.use("after ten minutes", ann, laptop, code, store.ErrCodeOld)
}

// A new code ends the one before it, in the same browser. A question from anywhere
// else ends nothing: else a stranger who knows her address keeps her out.
func TestCode_TheNewestCounts(t *testing.T) {
	c := newCodes(t)
	first := c.ask(ann, laptop)
	c.ask(ann, other)
	c.use("while somebody else asks", ann, laptop, first, nil)

	old, young := c.ask(ann, laptop), c.ask(ann, laptop)
	for old == young {
		young = c.ask(ann, laptop)
	}
	c.use("the older code", ann, laptop, old, store.ErrCodeWrong)
	c.use("the newest", ann, laptop, young, nil)
	c.use("the older one, after the newest was used", ann, laptop, old, store.ErrCodeOld)
}

func TestCode_FiveWrongTries(t *testing.T) {
	c := newCodes(t)
	code := c.ask(ann, laptop)
	for i := range 4 {
		c.use(fmt.Sprint("wrong try ", i+1), ann, laptop, not(code), store.ErrCodeWrong)
	}
	c.use("the fifth", ann, laptop, not(code), store.ErrCodeTries)
	c.use("the right one, too late", ann, laptop, code, store.ErrCodeTries)
	c.use("a new one", ann, laptop, c.ask(ann, laptop), nil)

	// All at once: no try gets by because another one is not written down yet.
	code = c.ask(ann, laptop)
	var all sync.WaitGroup
	var mu sync.Mutex
	heard := map[string]int{}
	for range 30 {
		all.Go(func() {
			err := c.svc.UseCode(context.Background(), ann, laptop, not(code))
			mu.Lock()
			heard[err.Error()]++
			mu.Unlock()
		})
	}
	all.Wait()
	if heard[store.ErrCodeWrong.Error()] != 4 || heard[store.ErrCodeTries.Error()] != 26 {
		t.Errorf("30 wrong tries at once: %v", heard)
	}
	c.use("after them", ann, laptop, code, store.ErrCodeTries)
}

// One code signs in once, also when it comes twice at the same moment.
func TestCode_TwiceAtOnce(t *testing.T) {
	c := newCodes(t)
	for range 3 {
		code := c.ask(ann, laptop)
		var all sync.WaitGroup
		var mu sync.Mutex
		good := 0
		for range 10 {
			all.Go(func() {
				if c.svc.UseCode(context.Background(), ann, laptop, code) == nil {
					mu.Lock()
					good++
					mu.Unlock()
				}
			})
		}
		all.Wait()
		if good != 1 {
			t.Errorf("one code was good %d times", good)
		}
	}
}

func TestCode_FiveInAnHour(t *testing.T) {
	c := newCodes(t)
	const box = ann
	for i, spelling := range []string{box, "ann+x@example.org", "ANN@Example.org", "ann+y+z@example.org", box} {
		if c.svc.AskForCode(context.Background(), spelling, laptop, "203.0.113.7", false) != nil {
			t.Errorf("code %d is refused", i+1)
		}
	}
	c.svc.Wait()
	mails := len(c.office.sent)
	c.refused("the sixth", box, store.ErrTooManyCodes)
	c.refused("the sixth, in another spelling", "ann+w@example.org", store.ErrTooManyCodes)
	c.svc.Wait()
	if mails != 5 || len(c.office.sent) != 5 {
		t.Errorf("mails: %d, and %d after the refusal", mails, len(c.office.sent))
	}
	c.ask("bob@example.org", laptop)
	c.ago(59 * time.Minute)
	c.refused("in the 59th minute", box, store.ErrTooManyCodes)
	c.ago(2 * time.Minute)
	if c.ask(box, laptop) == "" {
		t.Error("no code after an hour")
	}
	c.ago(22*time.Hour + 58*time.Minute)
	c.purge("within the day", 0)
	c.ago(2 * time.Minute)
	c.purge("the first six, after it", 6)
}

// Somebody else asks and asks for the address of ann. She signs in where she did before, and he has not more
// than before in all.
func TestCode_NobodyUsesUpTheCodesOfAKnownBrowser(t *testing.T) {
	c := newCodes(t)
	ask := func(browser string, known bool) error {
		return c.svc.AskForCode(context.Background(), ann, browser, "203.0.113.7", known)
	}
	for range 5 {
		if err := ask(other, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := ask(laptop, false); !errors.Is(err, store.ErrTooManyCodes) {
		t.Errorf("the sixth in a new browser: %v", err)
	}
	c.svc.Wait()
	c.office.sent = nil
	if err := ask(laptop, true); err != nil {
		t.Fatalf("in her own browser: %v", err)
	}
	c.svc.Wait()
	if len(c.office.sent) != 1 {
		t.Fatalf("mails: %q", c.office.sent)
	}
	c.use("in her own browser", ann, laptop, strings.Fields(c.office.sent[0])[1], nil)
	for i := range 5 {
		if err := ask(laptop, true); err != nil {
			t.Errorf("known %d: %v", i+1, err)
		}
	}
	if err := ask(laptop, true); !errors.Is(err, store.ErrTooManyCodes) {
		t.Errorf("a known browser has a limit too: %v", err)
	}
	c.svc.Wait()
}

func (c codes) purge(what string, want int64) {
	c.Helper()
	if n, err := c.svc.Store.PurgeSignInCodes(context.Background()); err != nil || n != want {
		c.Errorf("%s: %d deleted, want %d, %v", what, n, want, err)
	}
}

// Who signs in on one device after the other is not kept out by her own codes. She
// gets no end of mails either.
func TestCode_ManyDevices(t *testing.T) {
	c := newCodes(t)
	for i := range 15 {
		device := fmt.Sprintf("%s-%02d", laptop, i)
		c.use(fmt.Sprint("device ", i+1), ann, device, c.ask(ann, device), nil)
	}
	for range 5 {
		c.ask(ann, other)
	}
	c.refused("the sixth that nobody uses", ann, store.ErrTooManyCodes)

	if _, err := c.db.Exec(context.Background(), `UPDATE sign_in_codes SET used = TRUE`); err != nil {
		t.Fatal(err)
	}
	c.refused("the twenty-first in an hour", ann, store.ErrTooManyCodes)
	c.ago(61 * time.Minute)
	c.use("an hour later", ann, laptop, c.ask(ann, laptop), nil)
}

// Somebody guesses for a day, with a new browser and another spelling each time. He
// has 25 tries, then one for each code. For somebody who is not invited it is the same.
func TestCode_GuessesOfADay(t *testing.T) {
	c := newCodes(t)
	c.svc.InvitedOnly = true
	c.invite(ann)
	c.invite("ann+x@example.org")
	guess := func(name string) (tries int, heard string) {
		for hour := range 24 {
			for i := 0; ; i++ {
				email := []string{name + "@example.org", name + "+x@example.org"}[i%2]
				browser := fmt.Sprintf("%s-%d-%d", other, hour, i)
				if c.svc.AskForCode(context.Background(), email, browser, "203.0.113.7", false) != nil {
					break
				}
				c.svc.Wait()
				for {
					err := c.svc.UseCode(context.Background(), email, browser, "no code")
					heard += err.Error() + "\n"
					tries++
					if !errors.Is(err, store.ErrCodeWrong) {
						break
					}
				}
			}
			c.ago(61 * time.Minute)
		}
		return tries, heard
	}
	_, stranger := guess("eve")
	tries, heard := guess("ann")
	if tries != 25+23*5 {
		t.Errorf("%d tries in a day", tries)
	}
	if stranger != heard {
		t.Errorf("for a stranger it is not the same:\n%s\n%s", heard, stranger)
	}

	// She comes in all the same, but may not mistype.
	c.use("she", ann, laptop, c.ask(ann, laptop), nil)
	code := c.ask(ann, laptop)
	c.use("she mistypes", ann, laptop, not(code), store.ErrCodeTries)
	c.use("and then has the right one", ann, laptop, code, store.ErrCodeTries)
	c.invite("bob@example.org")
	code = c.ask("bob@example.org", laptop)
	c.use("bob mistypes", "bob@example.org", laptop, not(code), store.ErrCodeWrong)
	c.use("and comes in", "bob@example.org", laptop, code, nil)

	// A day without him.
	c.ago(24 * time.Hour)
	code = c.ask(ann, laptop)
	c.use("she mistypes on another day", ann, laptop, not(code), store.ErrCodeWrong)
	c.use("and comes in", ann, laptop, code, nil)
}

// Only what was tried at the codes before hers takes tries from her.
func TestCode_GuessesAtALaterCode(t *testing.T) {
	c := newCodes(t)
	guessed := func() {
		t.Helper()
		if _, err := c.db.Exec(context.Background(), `INSERT INTO sign_in_codes (address, mailbox, browser, tries) VALUES ($1, $1, '', 25)`, ann); err != nil {
			t.Fatal(err)
		}
	}
	code := c.ask(ann, laptop)
	guessed()
	c.use("a wrong one", ann, laptop, not(code), store.ErrCodeWrong)
	c.use("the right one", ann, laptop, code, nil)
	code = c.ask(ann, laptop)
	c.use("the code after them", ann, laptop, not(code), store.ErrCodeTries)
}

// The limits are those of all replicas: ten questions at once are not more than one
// after the other.
func TestCode_FiveAtOnce(t *testing.T) {
	c := newCodes(t)
	var all sync.WaitGroup
	for range 20 {
		all.Go(func() { _ = c.svc.AskForCode(context.Background(), ann, laptop, "203.0.113.7", false) })
	}
	all.Wait()
	c.svc.Wait()
	if len(c.office.sent) != 5 || c.count(`SELECT count(*) FROM sign_in_codes`) != 5 {
		t.Errorf("%d mails to one address", len(c.office.sent))
	}
}

func TestCode_SoManyOfAll(t *testing.T) {
	c := newCodes(t)
	fill := func(n int, hash string) {
		t.Helper()
		if _, err := c.db.Exec(context.Background(), `INSERT INTO sign_in_codes (address, mailbox, browser, code_hash)
			SELECT 'p' || i, 'p' || i, '', $2 FROM generate_series(1, $1) i`, n, hash); err != nil {
			t.Fatal(err)
		}
	}
	fill(codesAnHour.InAll+1, "") // of people who get none: they keep nobody out
	fill(codesAnHour.InAll-1, "x")
	if c.ask(ann, laptop) == "" {
		t.Fatal("the last code of the hour is not made")
	}
	c.refused("the next one", "bob@example.org", store.ErrTooManyCodes)
	c.ago(time.Hour)
	c.ask("bob@example.org", laptop)

	// Two are asked for when one is left.
	fill(codesAnHour.InAll-2, "x")
	id := func() int64 {
		t.Helper()
		id, err := c.svc.Store.CountCodeQuestion(context.Background(), store.CodeQuestion{Address: ann, Mailbox: ann, Browser: laptop}, codesAnHour)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := id(), id()
	if err := c.svc.Store.SetCode(context.Background(), first, "x", codesAnHour.InAll); err != nil {
		t.Fatal(err)
	}
	if err := c.svc.Store.SetCode(context.Background(), second, "x", codesAnHour.InAll); !errors.Is(err, store.ErrTooManyCodes) {
		t.Errorf("one more than the hour has: %v", err)
	}
}

func TestCode_OneCallerAsksForMany(t *testing.T) {
	c := newCodes(t)
	c.svc.MagicLinkPerIPPerHour = 3
	for i := range 3 {
		c.ask(fmt.Sprintf("p%d@example.org", i), laptop)
	}
	c.refused("the fourth address", "p4@example.org", store.ErrTooManyCodes)
	if !strings.Contains(c.log.String(), "asked too often") || strings.Contains(c.log.String(), "203.0.113.7") {
		t.Errorf("the operator does not read it, or reads where the caller is: %s", c.log)
	}
	if err := c.svc.AskForCode(context.Background(), "p4@example.org", laptop, "203.0.113.8", false); err != nil {
		t.Errorf("somebody else: %v", err)
	}
	c.svc.InvitedOnly = true // then a caller hears of the limit of the links
	if _, err := c.svc.RequestMagicLink(context.Background(), ann, "", "203.0.113.7", store.IntentSignIn); err != nil {
		t.Errorf("the links have a count of their own: %v", err)
	}
	c.svc.Wait()
}

// While it is closed, a stranger and a guest hear the same at every step.
func TestCode_Closed(t *testing.T) {
	c := newCodes(t)
	c.invite(ann)
	c.svc.InvitedOnly = true
	const eve = "eve@example.org"
	code := c.ask(ann, laptop)
	if code == "" || c.ask(eve, laptop) != "" {
		t.Fatalf("her code is %q, and the stranger has a mail: %v", code, c.office.sent)
	}
	if n := c.count(`SELECT count(*) FROM sign_in_codes WHERE code_hash <> ''`); n != 1 {
		t.Errorf("%d codes were made", n)
	}
	for i := range 6 {
		hers, his := c.svc.UseCode(context.Background(), ann, laptop, not(code)), c.svc.UseCode(context.Background(), eve, laptop, not(code))
		if hers == nil || his == nil || hers.Error() != his.Error() {
			t.Errorf("wrong try %d: she hears %v, he %v", i+1, hers, his)
		}
	}
	for i := range 6 {
		hers := c.svc.AskForCode(context.Background(), ann, laptop, "203.0.113.7", false)
		his := c.svc.AskForCode(context.Background(), eve, laptop, "203.0.113.7", false)
		if fmt.Sprint(hers) != fmt.Sprint(his) || (i >= 4) != errors.Is(hers, store.ErrTooManyCodes) {
			t.Errorf("question %d: she hears %v, he %v", i+2, hers, his)
		}
	}
	c.svc.Wait()

	// Who was taken off the list meanwhile proves the address, and does not come in.
	c.ago(time.Hour)
	code = c.ask(ann, laptop)
	c.uninvite(ann)
	c.use("off the list", ann, laptop, code, nil)
	c.staysOutside("with a good code", c.atWebsite(SignIn{Kind: store.KindMagicLink, Email: ann}))
	if c.ask(ann, laptop) != "" {
		t.Error("a mail to somebody who is off the list")
	}

	c.invite(ann)
	if _, err := c.db.Exec(context.Background(), `ALTER TABLE invited_addresses RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	if c.ask(ann, laptop) != "" || !strings.Contains(c.log.String(), "read the list of the invited") {
		t.Errorf("a mail while nobody can read the list, or no word of it: %s", c.log)
	}
}

func TestCode_WhenTheMailServiceIsAway(t *testing.T) {
	c := newCodes(t)
	c.invite(ann)
	c.svc.InvitedOnly = true
	c.office.away = errors.New("connection refused")
	for _, email := range []string{ann, "eve@example.org"} {
		c.refused(email, email, ErrNoMail)
	}
	c.svc.Wait()
	if len(c.office.sent) != 0 || c.count(`SELECT count(*) FROM sign_in_codes`) != 0 {
		t.Error("it counts, or mails, what cannot leave")
	}
	// It answers, and then does not take the mail: she hears nothing of it, as nobody does.
	c.office.away, c.office.lost = nil, errors.New("the mail was not sent: recipient-refused")
	code := c.ask(ann, laptop)
	if !strings.Contains(c.log.String(), "recipient-refused") {
		t.Errorf("the log does not say why: %s", c.log)
	}
	if strings.Contains(c.log.String(), code) || strings.Contains(c.log.String(), laptop) {
		t.Errorf("the log has a code or a cookie: %s", c.log)
	}
}

func TestCode_WhatIsStored(t *testing.T) {
	c := newCodes(t)
	code := c.ask(ann, laptop)
	var row string
	if err := c.db.QueryRow(context.Background(), `SELECT r::text FROM sign_in_codes r`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(row, code) || strings.Contains(row, laptop) {
		t.Errorf("the table has the code or the cookie: %s", row)
	}
	// Whoever reads the table does not find the code by trying all of them.
	for _, key := range []string{"", ann} {
		if strings.Contains(row, codeHash(key, ann, code)) {
			t.Error("the hash needs no secret")
		}
	}
	if codeHash(laptop, ann, code) == codeHash(laptop, "bob@example.org", code) || codeHash(laptop, ann, code) == codeHash(other, ann, code) {
		t.Error("the hash is good for another address or browser")
	}
}

func TestCode_NoPlainAddress(t *testing.T) {
	c := newCodes(t)
	for _, typed := range []string{"", "ann", "Ann <ann@example.org>", "ann@example.org,bob@example.org", "ann@example.org\nBcc: b@example.org"} {
		c.refused(typed, typed, mail.ErrNotOneAddress)
	}
	if err := c.svc.AskForCode(context.Background(), ann, "short", "203.0.113.7", false); !errors.Is(err, ErrNoBrowser) {
		t.Errorf("a cookie that anybody guesses: %v", err)
	}
	c.svc.Wait()
	if len(c.office.sent) != 0 {
		t.Errorf("mails: %v", c.office.sent)
	}
}

// Each of the million is as likely as the others, those with a zero in front too.
func TestNewCode(t *testing.T) {
	first := map[byte]int{}
	for range 20_000 {
		code, err := newCode()
		if err != nil || len(code) != 6 {
			t.Fatal(code, err)
		}
		first[code[0]]++
	}
	for digit := byte('0'); digit <= '9'; digit++ {
		if first[digit] < 1_700 || first[digit] > 2_300 {
			t.Errorf("%c is the first digit of %d of 20000", digit, first[digit])
		}
	}
}

// What the watch over guessing counts: the wrong tries of a day over all mailboxes, and no right one.
func TestCode_WrongOnesOfADay(t *testing.T) {
	c := newCodes(t)
	count := func(what string, wrong, mailboxes int) {
		t.Helper()
		if w, m, err := c.svc.Store.WrongCodes(t.Context()); err != nil || w != wrong || m != mailboxes {
			t.Errorf("%s: %d wrong for %d mailboxes (%v), want %d for %d", what, w, m, err, wrong, mailboxes)
		}
	}
	count("nobody", 0, 0)
	code := c.ask(ann, laptop)
	c.use("wrong", ann, laptop, not(code), store.ErrCodeWrong)
	c.use("wrong again", ann, laptop, not(code), store.ErrCodeWrong)
	c.use("right", ann, laptop, code, nil)
	c.use("the wrong one of somebody else", "bob@example.org", laptop, not(c.ask("bob@example.org", laptop)), store.ErrCodeWrong)
	c.ask("carl@example.org", laptop)
	count("three", 3, 2)
	c.ago(23 * time.Hour)
	count("within the day", 3, 2)
	c.ago(61 * time.Minute)
	count("after it", 0, 0)
}

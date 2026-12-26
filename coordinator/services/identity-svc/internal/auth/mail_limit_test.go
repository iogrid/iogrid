package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/ratelimit"
	"github.com/iogrid/iogrid/coordinator/shared/mail"
)

// What the website refuses (web/src/test/sign-in.test.ts), identity-svc refuses too.
func TestPlainAddress(t *testing.T) {
	for typed, want := range map[string]string{
		" Kate.O'Hara+x@Example.org ": "kate.o'hara+x@example.org",
		"jürgen@bücher.example":       "jürgen@bücher.example",
		"ju\u0308rgen@example.org":    "jürgen@example.org",
		"ｋａｔｅ@example.org":            "kate@example.org",
		"kate@ｅxample.org":            "kate@example.org",
		"kate@bu\u0308cher.example":   "kate@bücher.example",
		// Chromium sends a domain with letters as xn--, Firefox as it was typed. Safari
		// takes only ASCII in an e-mail field, so there somebody has to type the xn--.
		"kate@xn--bcher-kva.example": "kate@bücher.example",
		"Kate@XN--BCHER-KVA.example": "kate@bücher.example",
		"kate@BÜCHER.example":        "kate@bücher.example",
		"kate@xn--e1afmkfd.example":  "kate@пример.example",
	} {
		if got, err := plainAddress(typed); got != want || err != nil {
			t.Errorf("%q: %q, %v, want %q", typed, got, err, want)
		}
	}
	for _, typed := range []string{
		"", "kate", "kate@", "@example.org", "ka\u200bte@example.org", "kate @example.org",
		"kate\u00a0x@example.org", "kate@example.org\nother@example.org", "kate@example.org,other@example.org",
		"kate@example.org@other.example", "kate＠example.org@other.example", `"kate@example.org x"@other.example`,
		"Kate <kate@example.org>", "x<kate@example.org>", "kate@example.org (x)", "kate@[192.0.2.1]", "kate@example.org.",
		"kate@xn--a.example", "kate@example。org", "kate@exam\U000e0100ple.org",
		"kate@bücher.example.", "kate@bücher.example。", "kate@xn--bcher-kva.example.",
	} {
		if got, err := plainAddress(typed); !errors.Is(err, mail.ErrNotOneAddress) {
			t.Errorf("%q: %q, %v, want ErrNotOneAddress", typed, got, err)
		}
	}
}

func TestMailbox(t *testing.T) {
	// A name at Gmail has six letters or more, so these are nobody's.
	const gmail, googlemail = "@gmail.com", "@googlemail.com"
	for _, same := range [][]string{
		{"kate@example.org", "kate+news@example.org", "kate+@example.org", "kate+a+b@example.org"},
		{"kat.e" + gmail, "kate" + gmail, "k.a.t.e+x" + googlemail},
		{"ΟΔΟΣ@example.org", "οδος@example.org", "οδοσ@example.org"},
	} {
		for _, address := range same {
			if got, want := mailbox(address), mailbox(same[0]); got != want {
				t.Errorf("%q is counted as %q, want %q", address, got, want)
			}
		}
	}
	counted := map[string]string{}
	for _, address := range []string{
		"kate@example.org", "kate@example.com", "kate@mail.example.org", "kat@example.org",
		"kate.hara@example.org", "katehara@example.org", "kate-news@example.org",
		"+a@example.org", "+b@example.org", "kat.e" + gmail,
		"kate@straße.example", "kate@strasse.example",
	} {
		if other, ok := counted[mailbox(address)]; ok {
			t.Errorf("%q and %q have one count", address, other)
		}
		counted[mailbox(address)] = address
	}
}

// asked is what somebody saw and what was counted, of many asks.
type asked struct{ counted, notCounted, refused int }

func count(t *testing.T, s *Service, door Door, sourceIP string, addresses ...string) (n asked) {
	t.Helper()
	for _, typed := range addresses {
		switch counted, err := s.CountMail(context.Background(), door, typed, sourceIP); {
		case errors.Is(err, ErrTooManyMails):
			n.refused++
		case err != nil:
			t.Errorf("%q: %v", typed, err)
		case counted:
			n.counted++
		default:
			n.notCounted++
		}
	}
	return n
}

const home = "203.0.113.7"

// An address has one count, however it is written, and each door its own. The
// other spellings of its mailbox share one of their own, so they use up nothing of
// it. There is no database here: nothing of this looks who has an account.
func TestCountMail(t *testing.T) {
	const gmail, googlemail = "@gmail.com", "@googlemail.com"
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{Limiter: ratelimit.NewMemory(), Logger: slog.New(slog.DiscardHandler)})
		check := func(what string, got, want asked) {
			t.Helper()
			if got != want {
				t.Errorf("%s: %+v, want %+v", what, got, want)
			}
		}
		for range 2 {
			for _, door := range []Door{DoorAPI, DoorStepUp, DoorWebsite} {
				for _, box := range []struct{ spellings, others []string }{
					{[]string{"kate@example.org", " KATE@Example.org", "ｋａｔｅ@example.org", "Kate@example.org"},
						[]string{"kate+1@example.org", "kate+2@example.org", "KATE+3@example.org", "kate+4@example.org", "kate+5@example.org"}},
					{[]string{"kate@xn--bcher-kva.example", "kate@bücher.example", "Kate@BÜCHER.example", "kate@XN--BCHER-KVA.example"},
						[]string{"kate+1@bücher.example", "kate+2@xn--bcher-kva.example", "kate+3@bücher.example", "kate+4@bücher.example"}},
					{[]string{"kate" + gmail, "KATE" + gmail, "Kate" + gmail, "kate" + gmail},
						[]string{"k.ate" + gmail, "ka.te" + gmail, "kate" + googlemail, "kat.e+x" + gmail}},
				} {
					what := string(door) + ": " + box.spellings[0]
					check(what+", other spellings", count(t, s, door, home, box.others...), asked{3, len(box.others) - 3, 0})
					check(what, count(t, s, door, home, box.spellings...), asked{3, 0, 1})
					check(what+", other spellings again", count(t, s, door, home, box.others...), asked{0, len(box.others), 0})
				}
			}
			time.Sleep(time.Hour)
		}
		for range 9 {
			check("the console", count(t, s, DoorConsole, home, "kate@example.org"), asked{notCounted: 1})
		}
	})
}

// Who keeps asking gets the next link an hour after the first one all the same.
// While the installation is closed only the caller counts, for whomever he asks. There
// is no database here, so the refusal cannot depend on the list.
func TestCountMail_WhileClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{Limiter: ratelimit.NewMemory(), Logger: slog.New(slog.DiscardHandler), InvitedOnly: true})
		check := func(what string, got, want asked) {
			t.Helper()
			if got != want {
				t.Errorf("%s: %+v, want %+v", what, got, want)
			}
		}
		of := func(n int) (addresses []string) {
			for range n {
				addresses = append(addresses, rand.Text()+"@example.org")
			}
			return addresses
		}
		for range 2 {
			for _, door := range []Door{DoorAPI, DoorStepUp, DoorWebsite} {
				check("one address", count(t, s, door, home, slices.Repeat([]string{"kate@example.org"}, 12)...), asked{notCounted: 12})
				check("others", count(t, s, door, home, of(20)...), asked{notCounted: 18, refused: 2})
				check("the first again", count(t, s, door, home, "kate@example.org"), asked{refused: 1})
				check("somebody else", count(t, s, door, "203.0.113.8", "kate@example.org"), asked{notCounted: 1})
				check("nobody knows who", count(t, s, door, "", of(301)...), asked{notCounted: 300, refused: 1})
			}
			check("the console", count(t, s, DoorConsole, home, of(40)...), asked{notCounted: 40})
			time.Sleep(time.Hour)
		}
	})
}

func TestCountMail_ARefusalMovesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, all := New(Options{Limiter: ratelimit.NewMemory()}), asked{}
		for range 180 {
			n := count(t, s, DoorWebsite, home, "kate@example.org")
			all.counted, all.refused = all.counted+n.counted, all.refused+n.refused
			time.Sleep(time.Minute)
		}
		if all != (asked{counted: 9, refused: 171}) {
			t.Errorf("%+v in three hours with a try each minute, want 9 counted and 171 refused", all)
		}
	})
}

// The console has no answer that depends on a count: it asks once the person has
// the page. So nobody sees there for whom a mail leaves.
func TestTheConsoleCountsAfterTheAnswer(t *testing.T) {
	ctx := context.Background()
	s := New(Options{Limiter: ratelimit.NewMemory(), Logger: slog.New(slog.DiscardHandler)})
	leaves := func(address string) bool {
		yes, err := s.MailLeaves(ctx, DoorConsole, address)
		if err != nil {
			t.Error(err)
		}
		return yes
	}
	for i := range 4 {
		if yes := leaves("Kate@example.org"); yes != (i < 3) {
			t.Errorf("mail %d leaves: %v", i+1, yes)
		}
	}
	if err := s.MailFailed(ctx, DoorConsole, "kate@example.org", home, false); err != nil {
		t.Error(err)
	}
	if !leaves("kate@example.org") || leaves("kate@example.org") {
		t.Error("one mail has failed, so one more leaves, and no second one")
	}
	for i := range 3 { // another spelling is another administrator
		if !leaves("kate+shop@example.org") {
			t.Errorf("mail %d to kate+shop@ stays", i+1)
		}
	}
}

func TestPerCaller(t *testing.T) {
	s, left := New(Options{Limiter: ratelimit.NewMemory()}), 0
	for i := range 60 {
		left += mails(s, 1, "2001:db8:1:2::"+string(rune('a'+i%6))+":"+string(rune('0'+i%10)))
	}
	if left != 30 {
		t.Errorf("%d mails for the addresses of one home, want 30", left)
	}
	if mails(s, 1, "2001:db8:1:3::1") != 1 {
		t.Error("the home beside it gets none")
	}
	// At another door the same caller has another count, known or not.
	for _, caller := range []string{"2001:db8:1:2::1", "10.42.0.1"} {
		if s.perCaller(DoorWebsite, caller) == s.perCaller(DoorAPI, caller) {
			t.Errorf("%s: one count for the website and the API", caller)
		}
	}
	// Who has had his mails uses up nothing of an address any more.
	for range 9 {
		if n := count(t, s, DoorAPI, "2001:db8:1:2::1", "kate@example.org"); n != (asked{notCounted: 1}) {
			t.Errorf("%+v, want one ask that is not counted", n)
		}
	}
	if n := count(t, s, DoorAPI, home, "kate@example.org"); n.counted != 1 {
		t.Errorf("%+v from another caller, want one ask that is counted", n)
	}
}

// slowLimiter answers only when nobody waits any longer.
type slowLimiter struct{}

func (slowLimiter) Allow(ctx context.Context, _ time.Duration, _ ...ratelimit.Limit) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func (slowLimiter) GiveBack(ctx context.Context, _ ...ratelimit.Limit) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestCountMail_ALimiterThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		s, ctx := New(Options{Limiter: slowLimiter{}, Logger: slog.New(slog.NewTextHandler(&out, nil))}), context.Background()
		for what, call := range map[string]func() error{
			"count": func() error {
				_, err := s.CountMail(ctx, DoorWebsite, "kate@example.org", home)
				return err
			},
			"give back": func() error { return s.MailFailed(ctx, DoorWebsite, "kate@example.org", home, true) },
		} {
			before := time.Now()
			if err := call(); err != nil {
				t.Errorf("%s: %v", what, err)
			}
			if waited := time.Since(before); waited > 2*time.Second {
				t.Errorf("%s: waited %s", what, waited)
			}
		}
		if log := out.String(); !strings.Contains(log, "not limited") || !strings.Contains(log, "stays counted") || strings.Contains(log, "kate") {
			t.Errorf("the log says %q", log)
		}
	})
}

// A program that asks at the API and does not wait for the answer gets its mail, so
// it is counted.
func TestCountMail_WhoHangsUpIsCounted(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	s := New(Options{Limiter: &strictLimiter{MemoryLimiter: ratelimit.NewMemory()}})
	for i := range 4 {
		counted, err := s.CountMail(gone, DoorAPI, "kate@example.org", home)
		if refused := errors.Is(err, ErrTooManyMails); refused != (i == 3) || counted == refused {
			t.Errorf("call %d: %v, %v", i+1, counted, err)
		}
	}
	if err := s.MailFailed(gone, DoorAPI, "kate@example.org", home, true); err != nil {
		t.Error(err)
	}
	if counted, err := s.CountMail(gone, DoorAPI, "kate@example.org", home); !counted || err != nil {
		t.Errorf("after one was given back: %v, %v", counted, err)
	}
}

// strictLimiter does nothing for a caller who is gone, like a Redis client.
type strictLimiter struct{ *ratelimit.MemoryLimiter }

func (l *strictLimiter) Allow(ctx context.Context, window time.Duration, limits ...ratelimit.Limit) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return l.MemoryLimiter.Allow(ctx, window, limits...)
}

func (l *strictLimiter) GiveBack(ctx context.Context, limits ...ratelimit.Limit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.MemoryLimiter.GiveBack(ctx, limits...)
}

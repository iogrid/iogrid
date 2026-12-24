package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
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

// Every spelling of an address has one count, and each door its own. Neither says
// who has an account: there is no database here to look into.
func TestCountMail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{Limiter: ratelimit.NewMemory()})
		count := func(door Door, spellings ...string) (passed int) {
			for _, typed := range spellings {
				if err := s.CountMail(context.Background(), door, typed); err == nil {
					passed++
				} else if !errors.Is(err, ErrTooManyMails) {
					t.Errorf("%q: %v", typed, err)
				}
			}
			return passed
		}
		for range 2 {
			for _, spellings := range [][]string{
				{"kate@example.org", " KATE@Example.org", "ｋａｔｅ@example.org", "kate+x@example.org", "kate+y@example.org"},
				{"kate@xn--bcher-kva.example", "kate@bücher.example", "Kate@BÜCHER.example", "kate@XN--BCHER-KVA.example"},
			} {
				for _, door := range []Door{DoorAPI, DoorStepUp, DoorWebsite, DoorConsole} {
					if got := count(door, append(spellings, spellings...)...); got != 3 {
						t.Errorf("%d mails to %s at the door %s, want 3", got, spellings[0], door)
					}
				}
			}
			time.Sleep(time.Hour)
		}
	})
}

// Who keeps asking gets the next link an hour after the first one all the same.
func TestCountMail_ARefusalMovesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, passed := New(Options{Limiter: ratelimit.NewMemory()}), 0
		for range 180 {
			if s.CountMail(context.Background(), DoorWebsite, "kate@example.org") == nil {
				passed++
			}
			time.Sleep(time.Minute)
		}
		if passed != 9 {
			t.Errorf("%d mails in three hours with a try each minute, want 9", passed)
		}
	})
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
}

// slowLimiter answers only when nobody waits any longer.
type slowLimiter struct{}

func (slowLimiter) Allow(ctx context.Context, _ time.Duration, _ ...ratelimit.Limit) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

func (slowLimiter) GiveBack(ctx context.Context, _ ...ratelimit.Limit) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestCountMail_ALimiterThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		s := New(Options{Limiter: slowLimiter{}, Logger: slog.New(slog.NewTextHandler(&out, nil))})
		for what, call := range map[string]func(){
			"count": func() {
				if err := s.CountMail(context.Background(), DoorWebsite, "kate@example.org"); err != nil {
					t.Error(err)
				}
			},
			"give back": func() { s.giveBack(context.Background(), s.perMailbox(DoorWebsite, "kate@example.org")) },
		} {
			before := time.Now()
			call()
			if waited := time.Since(before); waited > 2*time.Second {
				t.Errorf("%s: waited %s", what, waited)
			}
		}
		if log := out.String(); !strings.Contains(log, "not limited") || !strings.Contains(log, "stays counted") || strings.Contains(log, "kate") {
			t.Errorf("the log says %q", log)
		}
	})
}

func TestCountMail_WhoHangsUpIsCounted(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	l := &strictLimiter{MemoryLimiter: ratelimit.NewMemory()}
	s := New(Options{Limiter: l})
	for i := range 4 {
		err := s.CountMail(gone, DoorWebsite, "kate@example.org")
		if refused := errors.Is(err, ErrTooManyMails); refused != (i == 3) {
			t.Errorf("call %d: %v", i+1, err)
		}
	}
	s.giveBack(gone, s.perMailbox(DoorWebsite, "kate@example.org"))
	if err := s.CountMail(gone, DoorWebsite, "kate@example.org"); err != nil {
		t.Errorf("after one was given back: %v", err)
	}
}

// strictLimiter does nothing for a caller who is gone, like a Redis client.
type strictLimiter struct{ *ratelimit.MemoryLimiter }

func (l *strictLimiter) Allow(ctx context.Context, window time.Duration, limits ...ratelimit.Limit) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return l.MemoryLimiter.Allow(ctx, window, limits...)
}

func (l *strictLimiter) GiveBack(ctx context.Context, limits ...ratelimit.Limit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return l.MemoryLimiter.GiveBack(ctx, limits...)
}

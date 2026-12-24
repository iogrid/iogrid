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
		"kate@xn--bcher-kva.example", "kate@example。org", "kate@exam\U000e0100ple.org",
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

// Every spelling of an address has one count, at the website and at the console.
func TestCountSignInMail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{Limiter: ratelimit.NewMemory()})
		count := func(console bool, spellings ...string) (passed int) {
			for _, typed := range spellings {
				if s.CountSignInMail(context.Background(), typed, "", console) == nil {
					passed++
				}
			}
			return passed
		}
		spellings := []string{"kate@example.org", " KATE@Example.org", "ｋａｔｅ@example.org", "kate+x@example.org", "kate+y@example.org"}
		if got := count(false, spellings...); got != 3 {
			t.Errorf("%d mails to one address from the website, want 3", got)
		}
		if got := count(true, spellings...); got != 3 {
			t.Errorf("%d mails to one address from the console, want 3", got)
		}
		if err := s.limitMails(context.Background(), mailbox("kate@example.org"), ""); !errors.Is(err, ErrTooManyMails) {
			t.Errorf("a mail of identity-svc after three of the website: %v", err)
		}
		time.Sleep(time.Hour)
		if got := count(false, spellings...); got != 3 {
			t.Errorf("%d mails an hour later, want 3", got)
		}
	})
}

// Who keeps asking gets the next link an hour after the first one all the same.
func TestCountSignInMail_ARefusalMovesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, passed := New(Options{Limiter: ratelimit.NewMemory()}), 0
		for range 180 {
			if s.CountSignInMail(context.Background(), "kate@example.org", "203.0.113.7", false) == nil {
				passed++
			}
			time.Sleep(time.Minute)
		}
		if passed != 9 {
			t.Errorf("%d mails in three hours with a try each minute, want 9", passed)
		}
	})
}

func TestCountSignInMail_AHomeIsOneCaller(t *testing.T) {
	s, passed := New(Options{Limiter: ratelimit.NewMemory()}), 0
	for i := range 20 {
		address := "2001:db8:1:2::" + string(rune('a'+i%6)) + ":" + string(rune('0'+i%10))
		if s.CountSignInMail(context.Background(), strings.Repeat("a", i+1)+"@example.org", address, false) == nil {
			passed++
		}
	}
	if passed != 10 {
		t.Errorf("%d mails for the addresses of one home, want 10", passed)
	}
	if err := s.CountSignInMail(context.Background(), "b@example.org", "2001:db8:1:3::1", false); err != nil {
		t.Errorf("the home beside it: %v", err)
	}
}

// slowLimiter answers only when nobody waits any longer.
type slowLimiter struct{}

func (slowLimiter) Allow(ctx context.Context, _ time.Duration, _ ...ratelimit.Limit) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

func TestCountSignInMail_ALimiterThatHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out bytes.Buffer
		s := New(Options{Limiter: slowLimiter{}, Logger: slog.New(slog.NewTextHandler(&out, nil))})
		before := time.Now()
		if err := s.CountSignInMail(context.Background(), "kate@example.org", "203.0.113.7", false); err != nil {
			t.Error(err)
		}
		if waited := time.Since(before); waited > 2*time.Second {
			t.Errorf("waited %s", waited)
		}
		if log := out.String(); !strings.Contains(log, "not limited") || strings.Contains(log, "kate") {
			t.Errorf("the log says %q", log)
		}
	})
}

func TestCountSignInMail_WhoHangsUpIsCounted(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	l := &strictLimiter{MemoryLimiter: ratelimit.NewMemory()}
	s := New(Options{Limiter: l})
	for i := range 4 {
		err := s.CountSignInMail(gone, "kate@example.org", "203.0.113.7", false)
		if refused := errors.Is(err, ErrTooManyMails); refused != (i == 3) {
			t.Errorf("call %d: %v", i+1, err)
		}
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

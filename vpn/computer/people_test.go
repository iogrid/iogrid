package computer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Several people have an account of their own on one computer. What one of them has signed in to is never another one's.

// AsPerson is the service as one of them reaches it. It and PeopleWorld are for the tests that need the sign-in of the app
// too, which cannot be in this package.
type AsPerson struct {
	w   *world
	Who string
}

func (p AsPerson) says(ctx context.Context, line string) (Status, error) {
	switch a := p.w.engine.answer(ctx, p.Who, []byte(line)).(type) {
	case Status:
		return a, nil
	case Refusal:
		return Status{}, a
	}
	return Status{}, Broken
}

func (p AsPerson) Status(ctx context.Context) (Status, error) { return p.says(ctx, `{"do":"status"}`) }

func (p AsPerson) SignIn(ctx context.Context, device, customer, key string) (Status, error) {
	return p.says(ctx, signInLine(device, customer, key))
}

func (p AsPerson) SignOut(ctx context.Context) (Status, error) {
	return p.says(ctx, `{"do":"sign-out"}`)
}

func (p AsPerson) On(ctx context.Context) (Status, error) {
	return p.says(ctx, `{"do":"on","place":"de-frankfurt"}`)
}

func (w *world) sit(who string) {
	w.pretend.mu.Lock()
	defer w.pretend.mu.Unlock()
	w.sitting = who
}

// PeopleWorld is a computer on which nobody has signed in yet. sit puts somebody at its screen, or with "" nobody.
func PeopleWorld(t *testing.T) (as func(who string) AsPerson, sit func(who string), knows func(key, customer, left string)) {
	w := accountWorld(t)
	return func(who string) AsPerson { return AsPerson{w, who} }, w.sit, func(key, customer, left string) {
		w.ours.mu.Lock()
		defer w.ours.mu.Unlock()
		w.people[key] = &person{customer: customer, left: left}
	}
}

// Root over ssh, or an administrator whose session goes on behind the screen, is always let in. The key that they bring is not
// for whoever sits at the screen, who would see and use up their balance.
func TestNobodySignsInForAnother(t *testing.T) {
	t.Parallel()
	w := accountWorld(t)
	w.sit("1001")
	first, second := AsPerson{w, "0"}, AsPerson{w, "1001"}
	if _, err := first.SignIn(t.Context(), deviceOne, personOne, keyOne); !errors.Is(err, NotAllowed) {
		t.Errorf("the key is taken: %v", err)
	}
	if s, err := first.Status(t.Context()); err != nil || s.Other != Sits || s.SignedIn {
		t.Errorf("%+v %v", s, err)
	}
	if s, err := second.Status(t.Context()); err != nil || s.Other != "" || s.SignedIn || strings.Contains(w.file(t), keyOne) {
		t.Errorf("%+v %v", s, err)
	}

	// The one who sits here signs in. Root may switch the VPN and sees that somebody is signed in, and neither reads their
	// balance nor signs them out.
	if s, err := second.SignIn(t.Context(), deviceTwo, personTwo, keyTwo); err != nil || !s.SignedIn {
		t.Errorf("%+v %v", s, err)
	}
	w.left(t, "900000000", "1001")
	if s, err := first.Status(t.Context()); err != nil || !s.SignedIn || s.Other != Sits || s.Available != "" || s.Price != "" {
		t.Errorf("%+v %v", s, err)
	}
	if _, err := first.SignOut(t.Context()); !errors.Is(err, NotAllowed) {
		t.Error(err)
	}
	if _, err := first.On(t.Context()); err != nil {
		t.Error(err)
	}
	w.until(t, On, "de-frankfurt", 20*time.Second)
	if s, err := second.Status(t.Context()); err != nil || !s.SignedIn || s.State != On {
		t.Errorf("%+v %v", s, err)
	}

	// Nobody sits at a server, so whoever asks there is the one.
	w.sit("")
	if s, err := first.SignIn(t.Context(), deviceOne, personOne, keyOne); err != nil || !s.SignedIn || s.Other != "" {
		t.Errorf("%+v %v", s, err)
	}
}

// While our server is asked about the number somebody else sits down.
func TestSomebodySitsDownDuringTheSignIn(t *testing.T) {
	t.Parallel()
	w, _ := oldWorld(t, false)
	w.ours.status, w.ours.says = 502, "<html>"
	w.start(t)
	w.line(t, `{"do":"off"}`)
	w.until(t, Off, "de-frankfurt", 5*time.Second)
	w.sit("1000")
	w.engine.asking.Lock() // the question waits
	w.ours.mu.Lock()
	w.ours.status = 0
	w.ours.mu.Unlock()
	answer := make(chan error, 1)
	go func() {
		_, err := AsPerson{w, "1000"}.SignIn(t.Context(), deviceOne, personOne, keyOne)
		answer <- err
	}()
	time.Sleep(200 * time.Millisecond)
	w.sit("1001")
	w.engine.asking.Unlock()
	if err := <-answer; !errors.Is(err, NotAllowed) || strings.Contains(w.file(t), keyOne) {
		t.Errorf("1001 has the key of 1000: %v", err)
	}
}

// What the system could not open at the start is in the file until somebody signs in or out, and not after that: it would be
// the account of before that comes back.
func TestTheSealedKeyOfBeforeIsGone(t *testing.T) {
	t.Parallel()
	for _, line := range []string{signInLine(deviceOne, personOne, keyOne), `{"do":"sign-out"}`} {
		w := accountWorld(t)
		w.engine.mu.Lock()
		w.engine.memory.Sealed = []byte("the key of the person before")
		w.engine.mu.Unlock()
		w.line(t, line)
		w.line(t, `{"do":"sign-out"}`)
		if got := w.file(t); strings.Contains(got, `"sealed"`) {
			t.Errorf("%s: %s", line, got)
		}
	}
}

//go:build integration

package auth

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/identity-svc/internal/store"
)

// The address is read once: the count, the table and the mail have the same one.
// What is not one bare address gets no mail and is not counted.
func TestRequestMagicLink_TheAddressIsReadOnce(t *testing.T) {
	p := newPeople(t)
	caller := "203.0.113.7"
	ask := func(typed string) error {
		_, err := p.svc.RequestMagicLink(context.Background(), typed, "", caller, store.IntentSignIn)
		return err
	}
	for i := range 5 {
		for _, typed := range []string{
			fmt.Sprintf("n%d <kate@example.org>", i),
			fmt.Sprintf("kate@example.org (n%d)", i),
			fmt.Sprintf("kate@example.org (a\r\nn%d)", i),
			fmt.Sprintf("kate@example.org,n%d@example.org", i),
		} {
			if err := ask(typed); err == nil {
				t.Errorf("%q was taken", typed)
			} else if strings.Contains(err.Error(), "kate") {
				t.Errorf("the answer repeats what was typed: %v", err)
			}
		}
	}
	p.svc.Wait()
	if n := len(p.sender.Inbox); n != 0 {
		t.Fatalf("%d mails, want none", n)
	}

	// A domain has one spelling, whoever asks.
	for i := range 40 {
		caller = fmt.Sprintf("198.51.100.%d", i)
		for _, typed := range []string{fmt.Sprintf("kate@exam%cple.org", 0xE0100+i), "kate@example。org"} {
			if err := ask(typed); err == nil {
				t.Errorf("%q was taken", typed)
			}
		}
	}
	p.svc.Wait()
	if n := len(p.sender.Inbox); n != 0 {
		t.Fatalf("%d mails, want none", n)
	}

	caller = "203.0.113.7"
	for i, typed := range []string{"kate@example.org", " Kate@Example.org", "KATE@ＥXAMPLE.ORG\n"} {
		if err := ask(typed); err != nil {
			t.Fatalf("%q: %v", typed, err)
		}
		p.svc.Wait()
		if to := p.sender.Inbox[i].To; to != "kate@example.org" {
			t.Errorf("the mail for %q went to %q", typed, to)
		}
	}
	if err := ask("kate@example.org"); err == nil {
		t.Error("a fourth mail in the hour")
	}
	if n := p.count(`SELECT count(*) FROM magic_link_tokens WHERE email = 'kate@example.org'`); n != 3 {
		t.Errorf("%d rows for the address, want 3", n)
	}
	if n := p.count(`SELECT count(*) FROM magic_link_tokens`); n != 3 {
		t.Errorf("%d rows, want 3", n)
	}
}

// A domain with letters outside ASCII has one spelling and one count too.
func TestRequestMagicLink_ADomainOutsideASCII(t *testing.T) {
	p := newPeople(t)
	ask := func(typed string) error {
		_, err := p.svc.RequestMagicLink(context.Background(), typed, "", "203.0.113.7", store.IntentSignIn)
		return err
	}
	for i, typed := range []string{"ann@xn--bcher-kva.example", "Ann@BÜCHER.example", " ann@bu\u0308cher.Example"} {
		if err := ask(typed); err != nil {
			t.Fatalf("%q: %v", typed, err)
		}
		p.svc.Wait()
		if to := p.sender.Inbox[i].To; to != "ann@bücher.example" {
			t.Errorf("the mail for %q went to %q", typed, to)
		}
	}
	for _, typed := range []string{"ann@bücher.example", "ann@XN--Bcher-kva.example", "ann@bu\u0308cher.example", "ann@bücher。example"} {
		if err := ask(typed); err == nil {
			t.Errorf("a fourth mail in the hour, for %q", typed)
		}
	}
	if n := p.count(`SELECT count(*) FROM magic_link_tokens WHERE email = 'ann@bücher.example'`); n != 3 || len(p.sender.Inbox) != 3 {
		t.Errorf("%d rows and %d mails, want 3", n, len(p.sender.Inbox))
	}
}

// A step-up mail goes to the primary address, which is read like every other.
func TestRequestStepUp_TheAddressIsReadOnce(t *testing.T) {
	p := newPeople(t)
	ctx := context.Background()
	kate := p.webLink("kate@example.org")
	if _, err := p.svc.Store.UpdateUserProfile(ctx, nil, kate.ID, "", "Kate <ann@example.org>", ""); err != nil {
		t.Fatal(err)
	}
	if err := p.svc.RequestStepUp(ctx, kate.ID, "203.0.113.7"); err == nil || len(p.sender.Inbox) != 0 {
		t.Errorf("%v, %d mails", err, len(p.sender.Inbox))
	}
	if _, err := p.svc.Store.UpdateUserProfile(ctx, nil, kate.ID, "", "Kate@example.org", ""); err != nil {
		t.Fatal(err)
	}
	if err := p.svc.RequestStepUp(ctx, kate.ID, "203.0.113.7"); err != nil {
		t.Error(err)
	}
	p.svc.Wait()
	if to := p.sender.LastTo(); to != "kate@example.org" {
		t.Errorf("mail to %q", to)
	}
}

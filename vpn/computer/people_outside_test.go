package computer_test

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/account/standin"
	"github.com/iogrid/iogrid/vpn/computer"
)

const newKey = "POST /api/v1/vpn/devices"

// window is the one of somebody on this computer, who is signed in at our server. skip keeps the numbers of two stand-ins
// apart.
func window(t *testing.T, service computer.AsPerson, skip int, left string, knows func(key, customer, left string)) (*account.Account, *standin.Server) {
	t.Helper()
	ours := standin.New()
	ours.Available = left
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ours.ServeHTTP(w, r)
		ours.Set(func(o *standin.Server) { // the server of the service knows each key at once
			for key := range maps.Values(o.Devices) {
				knows(key, standin.Customer, o.Available)
			}
		})
	}))
	t.Cleanup(web.Close)
	a := &account.Account{Server: web.URL, File: filepath.Join(t.TempDir(), "session"), Name: service.Who, Service: service}
	for range skip + 1 {
		a.ChangeEmail()
		if err := a.SendCode(t.Context(), service.Who+"@example.org"); err != nil {
			t.Fatal(err)
		}
		if err := a.UseCode(t.Context(), standin.Digits); err != nil {
			t.Fatal(err)
		}
	}
	return a, ours
}

// look is what a window does all the time.
func look(t *testing.T, a *account.Account, service computer.AsPerson) computer.Status {
	t.Helper()
	s, err := service.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	a.Follow(s)
	return s
}

// The session of the first one goes on behind the screen, and as an administrator they are always let in. Whoever sits down
// then has not signed in, and nobody clicks anything.
func TestTheWindowBehindTheScreen(t *testing.T) {
	as, sit, knows := computer.PeopleWorld(t)
	sit("500")
	first, second := as("500"), as("1001")
	a, ours := window(t, first, 0, "7000000000", knows)
	look(t, a, first)
	made := ours.Asked(newKey)
	sit("1001")
	for range 20 {
		look(t, a, first)
		if s := look(t, &account.Account{File: filepath.Join(t.TempDir(), "none"), Service: second}, second); s.SignedIn || s.Available != "" {
			t.Fatalf("somebody who has never signed in is signed in: %+v", s)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := ours.Asked(newKey); n != made {
		t.Errorf("%d new keys without a click", n-made)
	}
	sit("500")
	if s := look(t, a, first); !s.SignedIn {
		t.Errorf("the first one is back: %+v", s)
	}
}

// Two people have a screen each, and both are signed in with their windows open. The VPN stays with whoever has it until the
// other one presses.
func TestTwoWindows(t *testing.T) {
	as, sit, knows := computer.PeopleWorld(t)
	sit("")
	first, second := as("1000"), as("1001")
	a, oursA := window(t, first, 0, "7000000000", knows)
	b, oursB := window(t, second, 20, "3000000000", knows)
	made := func() int { return oursA.Asked(newKey) + oursB.Asked(newKey) }
	before := made()
	// The second one has signed in while the VPN was the first one's, and that alone takes nothing away.
	for range 20 {
		if _, err := first.On(t.Context()); err != nil {
			t.Fatal(err)
		}
		if s := look(t, a, first); !s.SignedIn || s.Other != "" || s.State == computer.Off || s.State == computer.Failed {
			t.Fatalf("it is taken from the first one: %+v", s)
		}
		if s := look(t, b, second); s.SignedIn || s.Other != computer.Uses {
			t.Fatalf("%+v", s)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := made(); n != before {
		t.Errorf("%d new keys without a click", n-before)
	}
	if err := b.Take(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if s := look(t, b, second); !s.SignedIn || s.Other != "" {
			t.Fatalf("with a press: %+v", s)
		}
		if s := look(t, a, first); s.SignedIn || s.Other != computer.Uses {
			t.Fatalf("%+v", s)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := made(); n != before+1 {
		t.Errorf("%d new keys with one press", n-before)
	}
}

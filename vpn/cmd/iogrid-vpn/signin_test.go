package main

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/vpn/account"
	"github.com/iogrid/iogrid/vpn/account/standin"
	"github.com/iogrid/iogrid/vpn/computer"
)

func TestSignsInWithTheCommand(t *testing.T) {
	ours := standin.New()
	web := httptest.NewServer(ours)
	defer web.Close()
	const device = "0b9c0000-0000-4000-8000-000000000002" // the sign-in is the first number that it gives
	isIn := computer.Status{State: computer.Off, SignedIn: true, Device: device}
	mine := func(answers ...computer.Status) *account.Account {
		return &account.Account{Server: web.URL, File: filepath.Join(t.TempDir(), "session"), Name: "desk", Service: service(t, answers...)}
	}
	var out bytes.Buffer

	// While a month is paid here it says so, and asks for nothing.
	err := signIn(t.Context(), mine(computer.Status{PaidUntil: "2027-02-01T00:00:00Z"}), strings.NewReader("somebody@example.org\n"), &out)
	if err == nil || !strings.Contains(err.Error(), "31 January") || out.Len() > 0 {
		t.Errorf("%v %q", err, out.String())
	}
	// Nothing was entered.
	if err = signIn(t.Context(), mine(computer.Status{}), strings.NewReader(""), &out); err == nil || !strings.Contains(err.Error(), "nobody has signed in") {
		t.Errorf("%v %q", err, out.String())
	}

	a := mine(computer.Status{}, computer.Status{}, isIn)
	out.Reset()
	typed := "somebody\nsomebody@example.org\n999999\n\n" + standin.Digits + "\n"
	if err := signIn(t.Context(), a, strings.NewReader(typed), &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"Email: ", "not an email address", "That is not the code", "Signed in as somebody@example.org.", "Your balance: 2.00 GRID."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("without %q: %s", want, out.String())
		}
	}
	if n := ours.Asked("POST /v1/auth/code"); n != 4 { // two mails and two tries
		t.Errorf("%d", n)
	}
	// Once more: it only says who it is.
	out.Reset()
	if err := signIn(t.Context(), a, strings.NewReader(""), &out); err != nil || !strings.HasPrefix(out.String(), "Signed in as somebody@example.org.") {
		t.Errorf("%v %q", err, out.String())
	}
	out.Reset()
	if err := signOut(t.Context(), a, &out); err != nil || !strings.HasPrefix(out.String(), "Signed out.") || len(ours.Devices) > 0 {
		t.Errorf("%v %q %v", err, out.String(), ours.Devices)
	}
	out.Reset()
	if err := signOut(t.Context(), mine(computer.Status{}), &out); err != nil || !strings.HasPrefix(out.String(), "Nobody") {
		t.Errorf("%v %q", err, out.String())
	}
}

// Two people have signed in to this computer, and only one of them is at its screen or has its VPN.
func TestSomebodyElseIsHere(t *testing.T) {
	ours := standin.New()
	web := httptest.NewServer(ours)
	defer web.Close()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const device = "0b9c0000-0000-4000-8000-000000000002"
	isMine := computer.Status{State: computer.Off, SignedIn: true, Device: device}
	sits := computer.Status{State: computer.On, SignedIn: true, Device: "0b9c0000-0000-4000-8000-0000000000ff", Other: computer.Sits}
	uses := computer.Status{State: computer.On, Other: computer.Uses}
	a := &account.Account{Server: web.URL, File: filepath.Join(t.TempDir(), "session"), Name: "desk", Service: service(t, sits)}
	typed := "somebody@example.org\n" + standin.Digits + "\n"
	var out bytes.Buffer

	// Over ssh, or as root, while somebody sits there: it says so before they type anything.
	if err := signIn(t.Context(), a, strings.NewReader(typed), &out); !errors.Is(err, computer.NotAllowed) || out.Len() > 0 || len(ours.Heard) > 0 {
		t.Errorf("%v %q %v", err, out.String(), ours.Heard)
	}
	if err := signOut(t.Context(), a, &out); !errors.Is(err, computer.NotAllowed) || out.Len() > 0 {
		t.Errorf("%v %q", err, out.String())
	}

	// Somebody else has the VPN. Whoever says sign-in wants to use it.
	a.Service = service(t, uses, uses, uses, isMine)
	if err := signIn(t.Context(), a, strings.NewReader(typed), &out); err != nil || !strings.HasPrefix(out.String(), account.InUse.Error()) ||
		!strings.Contains(out.String(), "Signed in as") || len(ours.Devices) != 1 {
		t.Errorf("%v %q %v", err, out.String(), ours.Devices)
	}
	// The same where they have signed in before.
	out.Reset()
	ours.Set(func(s *standin.Server) { clear(s.Devices) })
	ours.Set(func(s *standin.Server) { s.Devices[device] = "desk" })
	a.Service = service(t, uses, uses, isMine)
	if err := signIn(t.Context(), a, strings.NewReader(""), &out); err != nil || ours.Asked("POST /api/v1/vpn/devices") != 2 || ours.Devices[device] != "" {
		t.Errorf("%v %q %v", err, out.String(), ours.Devices)
	}
	// "on" does not show the VPN of somebody else as one's own.
	if err := settle(t.Context(), service(t, uses)); err == nil || !strings.HasSuffix(err.Error(), "iogrid-vpn sign-in") {
		t.Error(err)
	}
	// Whoever signs out then has changed nothing for the other one.
	out.Reset()
	a.Service = service(t, uses)
	if err := signOut(t.Context(), a, &out); err != nil || out.String() != "Signed out.\n" || len(ours.Devices) != 0 {
		t.Errorf("%v %q %v", err, out.String(), ours.Devices)
	}
	// The sign-in of before is over, and only the key is still here.
	out.Reset()
	a.Service = service(t, isMine)
	if err := signOut(t.Context(), a, &out); err != nil || !strings.Contains(out.String(), "still in your account") {
		t.Errorf("%v %q", err, out.String())
	}
}

func TestWhatItSaysAboutTheAccount(t *testing.T) {
	var out bytes.Buffer
	err := on(t.Context(), service(t, computer.Status{State: computer.Failed, Reason: computer.SignedOut}), "", &out)
	if isMac := runtime.GOOS == "darwin"; err == nil || strings.Contains(err.Error(), "iogrid-vpn sign-in") == isMac {
		t.Error(err)
	}
	if err := on(t.Context(), service(t, computer.Status{State: computer.Failed, Reason: computer.BalanceEmpty}), "", &out); !errors.Is(err, computer.BalanceEmpty) {
		t.Error(err)
	}
	for _, one := range []struct {
		s    computer.Status
		want string
	}{
		{computer.Status{State: computer.On, Place: "de-frankfurt", SignedIn: true, Available: "1609999999"}, "Your balance: 1.60 GRID."},
		{computer.Status{State: computer.On, Place: "de-frankfurt", SignedIn: true, Available: "-5"}, "Your balance: 0.00 GRID."},
		{computer.Status{State: computer.On, Place: "de-frankfurt", PaidUntil: "2027-02-01T00:00:00Z", Free: 2 << 30, Devices: 2}, "Paid until 31 January."},
		{computer.Status{State: computer.On, Place: "de-frankfurt", Free: 2 << 30, Closed: true}, "Free this month: 2.00 of 2 GB left."},
	} {
		if got := sentenceOf(one.s); !strings.HasSuffix(got, "\n"+one.want) {
			t.Errorf("%q", got)
		}
	}
}

// The code of a month and its devices are for a container alone, and there nobody signs in.
func TestWhichCommandsThereAre(t *testing.T) {
	for _, one := range []struct {
		contained          string
		isMonth, isForSelf bool
	}{{"", false, runtime.GOOS != "darwin"}, {"1", true, false}} {
		t.Setenv(isThere, one.contained)
		if got := people(); strings.Contains(got, "month") != one.isMonth || strings.Contains(got, "sign-in") != one.isForSelf {
			t.Errorf("%q: %q", one.contained, got)
		}
		for _, name := range []string{"month", "month-off"} {
			if isOne, _ := whole(t.Context(), []string{name, "x", "y"}, &bytes.Buffer{}); isOne != one.isMonth {
				t.Errorf("%s in %q: %t", name, one.contained, isOne)
			}
		}
		if isOne, err := whole(t.Context(), []string{"sign-in", "somebody@example.org"}, &bytes.Buffer{}); isOne != one.isForSelf || isOne && err == nil {
			t.Errorf("sign-in in %q: %t %v", one.contained, isOne, err)
		}
	}
}

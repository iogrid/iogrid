package account

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/account/standin"
	"github.com/iogrid/iogrid/vpn/computer"
	"github.com/iogrid/iogrid/vpn/secret"
)

const somebody = "somebody@example.org"

// vpn stands in for the service of the computer.
type vpn struct {
	mu    sync.Mutex
	now   computer.Status
	key   string
	err   error
	takes bool
	heard []string
}

func (v *vpn) Status(context.Context) (computer.Status, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.now, v.err
}

func (v *vpn) SignIn(_ context.Context, device, customer, key string) (computer.Status, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.heard = append(v.heard, "in")
	if v.err == nil && v.takes && customer == standin.Customer {
		v.now.SignedIn, v.now.Device, v.now.Other, v.key = true, device, "", key
	}
	return v.now, v.err
}

func (v *vpn) SignOut(context.Context) (computer.Status, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.heard = append(v.heard, "out")
	v.now.SignedIn, v.now.Device, v.key = false, "", ""
	return v.now, v.err
}

func (v *vpn) set(change func(*vpn)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	change(v)
}

func world(t *testing.T) (*Account, *standin.Server, *vpn) {
	t.Helper()
	ours := standin.New()
	web := httptest.NewServer(ours)
	t.Cleanup(web.Close)
	v := &vpn{takes: true}
	return &Account{Server: web.URL, File: filepath.Join(t.TempDir(), "mine", "session"), Name: "desk", Service: v}, ours, v
}

func signedIn(t *testing.T) (*Account, *standin.Server, *vpn) {
	t.Helper()
	a, ours, v := world(t)
	if err := a.SendCode(t.Context(), somebody); err != nil {
		t.Fatal(err)
	}
	if err := a.UseCode(t.Context(), standin.Digits); err != nil {
		t.Fatal(err)
	}
	if s := a.State(); s.Step != In || s.Email != somebody || s.Problem != "" || s.Wrong != "" || s.Available != "2000000000" || !v.now.SignedIn {
		t.Fatalf("%+v %+v", s, v.now)
	}
	return a, ours, v
}

func TestSomebodySignsIn(t *testing.T) {
	a, ours, v := world(t)
	if s := a.State(); s.Step != Email {
		t.Errorf("%+v", s)
	}
	for _, no := range []string{"", "somebody", "@example.org", "somebody@"} {
		if err := a.SendCode(t.Context(), no); err != NoAddress {
			t.Errorf("%q: %v", no, err)
		}
	}
	if err := a.SendCode(t.Context(), " "+somebody+" "); err != nil || a.State().Step != Code || a.State().Email != somebody || a.State().Wrong != "" {
		t.Errorf("%v %+v", err, a.State())
	}
	for _, no := range []string{"", "12345", "12345x", "654321"} {
		if err := a.UseCode(t.Context(), no); err != WrongCode || a.State().Step != Code || a.State().Wrong == "" {
			t.Errorf("%q: %v %+v", no, err, a.State())
		}
	}
	if n := ours.Asked("POST /v1/auth/code/use"); n != 1 {
		t.Errorf("what is no code costs a try at our server: %d", n)
	}
	// As somebody types it, and with a second tap.
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() {
			if err := a.UseCode(t.Context(), "123 456"); err != nil {
				t.Error(err)
			}
		})
	}
	both.Wait()
	if n := ours.Asked("POST /v1/auth/code/use"); n != 2 {
		t.Errorf("the code was used %d times", n)
	}
	if s := a.State(); s.Step != In || s.Email != somebody || s.Available != "2000000000" || s.Wrong != "" || s.Problem != "" {
		t.Errorf("%+v", s)
	}
	if len(ours.Devices) != 1 || ours.Devices[v.now.Device] != v.key || ours.Names[v.now.Device] != "desk" {
		t.Errorf("%v %q", ours.Devices, v.key)
	}
	// The key is with the service alone, and the page gets neither that nor the sign-in.
	kept, err := os.ReadFile(a.File)
	if err != nil || strings.Contains(string(kept), v.key) || secret.Seals == strings.Contains(string(kept), "renews-") {
		t.Errorf("%v %s", err, kept)
	}
	shown, _ := json.Marshal(a.State())
	if strings.Contains(string(shown), "renews-") || strings.Contains(string(shown), "opens-") {
		t.Errorf("%s", shown)
	}
	if runtime.GOOS != "windows" {
		for file, want := range map[string]os.FileMode{a.File: 0o600, filepath.Dir(a.File): 0o700 | os.ModeDir} {
			if info, err := os.Stat(file); err != nil || info.Mode() != want {
				t.Errorf("%s: %v %v", file, info.Mode(), err)
			}
		}
	}
	// It is there after the next start too, for the command as for the window, and nothing is asked.
	asked := len(ours.Heard)
	again := &Account{Server: a.Server, File: a.File, Name: a.Name, Service: v}
	if err := again.Settle(t.Context()); err != nil || again.State().Step != In || again.State().Email != somebody || len(ours.Heard) != asked {
		t.Errorf("%v %+v %v", err, again.State(), ours.Heard[asked:])
	}
}

// The mail went out, and its answer never came back.
func TestALostAnswer(t *testing.T) {
	a, ours, _ := world(t)
	ours.Says["POST /v1/auth/code"] = 0
	if err := a.SendCode(t.Context(), somebody); err == nil || a.State().Step != Email || a.State().Wrong != "ioGrid does not answer. Try again in a minute." {
		t.Errorf("%v %+v", err, a.State())
	}
	ours.Set(func(s *standin.Server) { delete(s.Says, "POST /v1/auth/code") })
	before := a.secret
	if err := a.SendCode(t.Context(), somebody); err != nil || a.secret != before {
		t.Errorf("the first mail is worth nothing any more: %v", err)
	}
	// Another address has nothing to do with it.
	a.ChangeEmail()
	if err := a.SendCode(t.Context(), "other@example.org"); err != nil || a.secret == before || a.State().Email != "other@example.org" {
		t.Errorf("%v %+v", err, a.State())
	}
}

func TestEachRefusalHasItsSentence(t *testing.T) {
	for _, one := range []struct {
		what   string
		status int
		want   string
	}{
		{"POST /v1/auth/code", 400, "That is not an email address."},
		{"POST /v1/auth/code", 429, "Too many tries. Wait an hour."},
		{"POST /v1/auth/code", 502, "ioGrid does not answer. Try again in a minute."},
		{"POST /v1/auth/code/use", 400, "That is not the code. Look at the newest mail."},
		{"POST /v1/auth/code/use", 401, "This address is not invited yet."},
		{"POST /v1/auth/code/use", 403, "That is not the code. Look at the newest mail."},
		{"POST /v1/auth/code/use", 410, "This code is too old. Send a new one."},
		{"POST /v1/auth/code/use", 429, "Too many wrong tries. Send a new code."},
		{"POST /v1/auth/code/use", 503, "ioGrid does not answer. Try again in a minute."},
	} {
		a, ours, v := world(t)
		ours.Says[one.what] = one.status
		err := a.SendCode(t.Context(), somebody)
		if err == nil {
			err = a.UseCode(t.Context(), standin.Digits)
		}
		if err == nil || a.State().Wrong != one.want || a.State().Step == In || len(v.heard) > 0 {
			t.Errorf("%s %d: %v %+v", one.what, one.status, err, a.State())
		}
	}
	a, _, _ := world(t)
	a.Server = "http://nobody.invalid"
	if err := a.SendCode(t.Context(), somebody); err == nil || a.State().Wrong != "You are offline." {
		t.Errorf("%v %+v", err, a.State())
	}
}

// Our server has taken the code, and then there is no key for the VPN. Nobody has to sign in twice for that.
func TestNoKeyYet(t *testing.T) {
	a, ours, v := world(t)
	ours.Says["POST /api/v1/vpn/devices"] = http.StatusConflict
	_ = a.SendCode(t.Context(), somebody)
	if err := a.UseCode(t.Context(), standin.Digits); err != nil {
		t.Fatal(err)
	}
	if s := a.State(); s.Step != In || s.Problem != "The stand-in has said no." || s.Wrong != "" {
		t.Errorf("%+v", s)
	}
	ours.Set(func(s *standin.Server) { delete(s.Says, "POST /api/v1/vpn/devices") })
	// The window hears from the service that it has none, and gets one without being asked.
	for range 3 {
		a.Follow(computer.Status{})
	}
	for range 200 {
		if v.set(func(*vpn) {}); a.State().Problem == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s := a.State(); s.Problem != "" || !v.now.SignedIn || len(ours.Devices) != 1 {
		t.Errorf("%+v %+v %v", s, v.now, ours.Devices)
	}
	// What the service says about the balance is newer than what was asked here.
	a.Follow(computer.Status{SignedIn: true, Device: v.now.Device, Available: "1600000000"})
	if got := a.State().Available; got != "1600000000" {
		t.Error(got)
	}
}

// A key that the service does not take stays good nowhere.
func TestAKeyThatNobodyTakes(t *testing.T) {
	a, ours, v := world(t)
	v.takes = false
	_ = a.SendCode(t.Context(), somebody)
	if err := a.UseCode(t.Context(), standin.Digits); err != nil || a.State().Step != In || len(ours.Devices) != 0 {
		t.Errorf("%v %+v %v", err, a.State(), ours.Devices)
	}
	v.err = computer.Refusal{Why: computer.ServiceDown}
	if err := a.Settle(t.Context()); err == nil || a.State().Problem != "service_down" || len(ours.Devices) != 0 {
		t.Errorf("%v %+v %v", err, a.State(), ours.Devices)
	}
}

// A month from before the accounts goes on until its end: no key is made before.
func TestAPaidMonthGoesFirst(t *testing.T) {
	a, ours, v := world(t)
	v.now.PaidUntil = "2999-02-01T00:00:00Z"
	_ = a.SendCode(t.Context(), somebody)
	if err := a.UseCode(t.Context(), standin.Digits); err != nil || a.State().Step != In || ours.Asked("POST /api/v1/vpn/devices") != 0 {
		t.Errorf("%v %+v", err, a.State())
	}
	v.now.PaidUntil = ""
	if err := a.Settle(t.Context()); err != nil || !v.now.SignedIn {
		t.Errorf("%v %+v", err, v.now)
	}
}

func TestSomebodyElseWasHereMeanwhile(t *testing.T) {
	a, ours, v := signedIn(t)
	before := v.now.Device
	v.now.SignedIn, v.now.Device = false, ""
	if err := a.Settle(t.Context()); err != nil || !v.now.SignedIn || v.now.Device == before || len(ours.Devices) != 1 {
		t.Errorf("%v %+v %v", err, v.now, ours.Devices)
	}
	// The service has one of this person that this file does not know of.
	v.now.Device = "0b9c0000-0000-4000-8000-00000000000a"
	ours.Devices[v.now.Device] = "iog_another_one_of_mine"
	if err := a.Settle(t.Context()); err != nil || v.now.Device != "0b9c0000-0000-4000-8000-00000000000a" || a.read().Device != v.now.Device {
		t.Errorf("%v %+v", err, v.now)
	}
}

func TestSignedOutOnAnotherDevice(t *testing.T) {
	a, ours, v := signedIn(t)
	delete(ours.Devices, v.now.Device)
	v.now.SignedIn, v.now.Device = false, "" // the service has heard it first
	if err := a.Settle(t.Context()); err == nil {
		t.Error("nobody notices")
	}
	if s := a.State(); s.Step != Email || s.Wrong != "This computer was signed out." || s.Available != "" || len(ours.Devices) != 0 {
		t.Errorf("%+v %v", s, ours.Devices)
	}
	if _, err := os.Stat(a.File); !os.IsNotExist(err) {
		t.Error("the sign-in is still there: ", err)
	}
}

// The window and the command have the same sign-in, and each renewal uses up the one before.
func TestTwoProgramsRenewIt(t *testing.T) {
	a, ours, v := signedIn(t)
	ours.Set(func(s *standin.Server) { s.Life = 10 * time.Second }) // less than it has to last, so each question renews it
	_ = a.with(t.Context(), func(_ context.Context, s *session) error { s.Expires = time.Time{}; return a.keep(*s) })
	b := &Account{Server: a.Server, File: a.File, Name: a.Name, Service: v}
	var all sync.WaitGroup
	for i := range 12 {
		all.Go(func() {
			if err := []*Account{a, b}[i%2].Look(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if n := ours.Asked("POST /v1/auth/refresh"); n != 12 || a.State().Step != In {
		t.Errorf("%d %+v", n, a.State())
	}
	// A sign-in that our server has ended before its time is renewed once, and the question is asked again.
	ours.Set(func(s *standin.Server) { s.Life = time.Hour })
	_ = a.Look(t.Context())
	_ = a.with(t.Context(), func(_ context.Context, s *session) error { s.Access = "old"; return a.keep(*s) })
	if err := a.Look(t.Context()); err != nil {
		t.Error(err)
	}
}

// The sign-in has ended, and the VPN has a key of its own: it goes on.
func TestTheSignInHasEnded(t *testing.T) {
	a, _, v := signedIn(t)
	_ = a.with(t.Context(), func(_ context.Context, s *session) error {
		s.Expires, s.Refresh = time.Time{}, "used-up"
		return a.keep(*s)
	})
	if err := a.Look(t.Context()); err == nil || a.State().Step != Email || a.State().Wrong != "Sign in again." || !v.now.SignedIn || slices.Contains(v.heard, "out") {
		t.Errorf("%v %+v %v", err, a.State(), v.heard)
	}
	// Signed in again: the service has the key already, and our server knows it.
	_ = a.SendCode(t.Context(), somebody)
	if err := a.UseCode(t.Context(), standin.Digits); err != nil || len(v.heard) != 1 || a.State().Problem != "" {
		t.Errorf("%v %v %+v", err, v.heard, a.State())
	}
}

func TestTheBalance(t *testing.T) {
	a, ours, _ := signedIn(t)
	ours.Set(func(s *standin.Server) { s.Gift, s.Available, s.IsFrozen = "waiting", "0", true })
	if err := a.Look(t.Context()); err != nil || !a.State().IsGiftWaiting || a.State().Available != "0" || a.State().Problem != "account_frozen" {
		t.Errorf("%v %+v", err, a.State())
	}
	ours.Set(func(s *standin.Server) { s.Gift, s.Available, s.IsFrozen = "given", "2000000000", false })
	if err := a.Look(t.Context()); err != nil || a.State().IsGiftWaiting || a.State().Problem != "" {
		t.Errorf("%v %+v", err, a.State())
	}
}

func TestSomebodySignsOut(t *testing.T) {
	a, ours, v := signedIn(t)
	device := v.now.Device
	// Without our server a copy of the key would stay good, so nothing happens.
	ours.Says["DELETE /api/v1/vpn/devices/"+device] = http.StatusBadGateway
	if err := a.SignOut(t.Context()); err == nil || a.State().Step != In || a.State().Wrong == "" || !v.now.SignedIn {
		t.Errorf("%v %+v", err, a.State())
	}
	ours.Set(func(s *standin.Server) { clear(s.Says); s.Heard = nil })
	if err := a.SignOut(t.Context()); err != nil || a.State().Step != Email || a.State().Wrong != "" || v.now.SignedIn {
		t.Errorf("%v %+v", err, a.State())
	}
	if want := []string{"DELETE /api/v1/vpn/devices/" + device, "POST /v1/auth/sign-out"}; !slices.Equal(ours.Heard, want) {
		t.Errorf("%q", ours.Heard)
	}
	if _, err := os.Stat(a.File); !os.IsNotExist(err) {
		t.Error("the sign-in is still there: ", err)
	}
	// Another one has ended it before: that is good too.
	a, ours, v = signedIn(t)
	delete(ours.Devices, v.now.Device)
	if err := a.SignOut(t.Context()); err != nil || a.State().Step != Email || v.now.SignedIn {
		t.Errorf("%v %+v", err, a.State())
	}
	// Only the service has a key. It goes from here, and the person hears that it is still good.
	v.now.SignedIn, v.now.Device = true, "0b9c0000-0000-4000-8000-00000000000a"
	if err := a.SignOut(t.Context()); !errors.Is(err, Stays) || v.now.SignedIn || a.State().Wrong != string(Stays) {
		t.Errorf("%v %+v %+v", err, v.now, a.State())
	}
}

// Nobody can end the key when the sign-in itself is over. The person hears it, and the next sign-in makes up for it.
func TestSomebodySignsOutTooLate(t *testing.T) {
	for name, hasLooked := range map[string]bool{"at once": false, "after a look": true} {
		t.Run(name, func(t *testing.T) {
			a, ours, v := signedIn(t)
			old := v.now.Device
			_ = a.with(t.Context(), func(_ context.Context, s *session) error {
				s.Expires, s.Refresh = time.Time{}, "used-up"
				return a.keep(*s)
			})
			if hasLooked {
				_ = a.Look(t.Context())
			}
			if err := a.SignOut(t.Context()); !errors.Is(err, Stays) || v.now.SignedIn {
				t.Errorf("%v %+v", err, v.now)
			}
			if s := a.State(); s.Step != Email || s.Wrong != string(Stays) || ours.Devices[old] == "" {
				t.Errorf("%+v %v", s, ours.Devices)
			}
			if err := a.SendCode(t.Context(), somebody); err != nil || a.State().Wrong != "" {
				t.Errorf("%v %+v", err, a.State())
			}
			if err := a.UseCode(t.Context(), standin.Digits); err != nil || ours.Devices[old] != "" || len(ours.Devices) != 1 {
				t.Errorf("the key of before is still good: %v %v", err, ours.Devices)
			}
			if err := a.SignOut(t.Context()); err != nil || len(ours.Devices) != 0 {
				t.Errorf("%v %v", err, ours.Devices)
			}
			if _, err := os.Stat(a.File); !os.IsNotExist(err) {
				t.Error("something is still there: ", err)
			}
		})
	}
}

// What stayed in the account of another address waits for that one.
func TestAKeyOfAnotherAddress(t *testing.T) {
	a, ours, v := signedIn(t)
	old := v.now.Device
	ours.Set(func(s *standin.Server) { s.Says["POST /v1/auth/refresh"] = http.StatusUnauthorized })
	_ = a.with(t.Context(), func(_ context.Context, s *session) error { s.Expires = time.Time{}; return a.keep(*s) })
	_ = a.SignOut(t.Context())
	_ = a.SendCode(t.Context(), "another@example.org")
	if err := a.UseCode(t.Context(), standin.Digits); err != nil || ours.Asked("DELETE /api/v1/vpn/devices/"+old) != 0 {
		t.Errorf("%v %v", err, ours.Heard)
	}
	ours.Set(func(s *standin.Server) { clear(s.Says) })
	if err := a.SignOut(t.Context()); err != nil || ours.Devices[old] == "" || len(ours.Devices) != 1 {
		t.Errorf("%v %v", err, ours.Devices)
	}
	_ = a.SendCode(t.Context(), somebody)
	if err := a.UseCode(t.Context(), standin.Digits); err != nil || ours.Devices[old] != "" {
		t.Errorf("%v %v", err, ours.Devices)
	}
}

// Two people have a screen each. The second one is signed in, and takes the VPN only with a press.
func TestSomebodyElseUsesIt(t *testing.T) {
	a, ours, v := world(t)
	v.now.Other = computer.Uses
	_ = a.SendCode(t.Context(), somebody)
	if err := a.UseCode(t.Context(), standin.Digits); err != nil || a.State().Step != In || a.State().Problem != "" {
		t.Errorf("%v %+v", err, a.State())
	}
	for range 3 {
		a.Follow(v.now)
		time.Sleep(50 * time.Millisecond)
	}
	if err := a.Settle(t.Context()); !errors.Is(err, InUse) || ours.Asked("POST /api/v1/vpn/devices") != 0 || len(v.heard) != 0 {
		t.Errorf("without a press: %v %v %v", err, ours.Heard, v.heard)
	}
	if err := a.Take(t.Context()); err != nil || !v.now.SignedIn || v.now.Other != "" || len(ours.Devices) != 1 {
		t.Errorf("%v %+v %v", err, v.now, ours.Devices)
	}
	// The other one has taken it back, and this one signs out: that ends their own key, and nothing of the other one.
	v.now.SignedIn, v.now.Device, v.now.Other, v.heard = false, "", computer.Uses, nil
	if err := a.SignOut(t.Context()); err != nil || len(ours.Devices) != 0 || len(v.heard) != 0 {
		t.Errorf("%v %v %v", err, ours.Devices, v.heard)
	}
}

// An administrator whose session goes on behind the screen makes no key for whoever sits there.
func TestSomebodyElseSits(t *testing.T) {
	a, ours, v := world(t)
	v.now.Other = computer.Sits
	_ = a.SendCode(t.Context(), somebody)
	_ = a.UseCode(t.Context(), standin.Digits)
	a.Follow(v.now)
	if err := a.Take(t.Context()); !errors.Is(err, computer.NotAllowed) || a.State().Problem != string(computer.NotAllowed) {
		t.Errorf("%v %+v", err, a.State())
	}
	if ours.Asked("POST /api/v1/vpn/devices") != 0 || len(v.heard) != 0 {
		t.Errorf("%v %v", ours.Heard, v.heard)
	}
}

// Before the VPN is taken off a computer, the computer is taken out of the account.
func TestTheVPNIsTakenOff(t *testing.T) {
	a, ours, v := signedIn(t)
	device := v.now.Device
	v.err = computer.ErrNoService // the file knows it too
	if err := a.TakeOut(t.Context(), ""); err != nil || len(ours.Devices) != 0 || a.State().Step != Email {
		t.Errorf("%v %v %+v", err, ours.Devices, a.State())
	}
	if slices.Contains(v.heard, "out") {
		t.Error("the service is on its way out, and nobody waits for it")
	}
	// Where it is there it hears it. So nobody says later that this computer is still in the account.
	a, ours, v = signedIn(t)
	if err := errors.Join(a.TakeOut(t.Context(), v.now.Device), a.TakeOut(t.Context(), "")); err != nil || len(ours.Devices) != 0 || v.now.SignedIn {
		t.Errorf("%v %v %+v", err, ours.Devices, v.now)
	}
	// Our server is not there: it says so, and the person stays signed in for the next time.
	a, ours, _ = signedIn(t)
	ours.Set(func(s *standin.Server) { s.Says["DELETE /api/v1/vpn/devices/"+device] = http.StatusBadGateway })
	if err := a.TakeOut(t.Context(), ""); err == nil || len(ours.Devices) != 1 || a.State().Step != In {
		t.Errorf("%v %v %+v", err, ours.Devices, a.State())
	}
	// The sign-in is over, and only the service has a key.
	a, _, v = world(t)
	v.now.SignedIn, v.now.Device = true, device
	if err := a.TakeOut(t.Context(), ""); !errors.Is(err, Stays) {
		t.Error(err)
	}
	// Or only root knows of it. The next sign-in here ends it.
	a, ours, v = world(t)
	v.err, device = computer.ErrNoService, "0b9c0000-0000-4000-8000-00000000000f"
	ours.Set(func(s *standin.Server) { s.Devices[device] = "desk" })
	if err := a.TakeOut(t.Context(), device); !errors.Is(err, Stays) {
		t.Error(err)
	}
	v.err = nil
	_ = a.SendCode(t.Context(), somebody)
	if err := a.UseCode(t.Context(), standin.Digits); err != nil || len(ours.Devices) != 1 || ours.Devices[device] != "" {
		t.Errorf("%v %v", err, ours.Devices)
	}
	// Somebody who has never signed in here hears nothing, and gets no folder. The key is somebody else's.
	a, _, v = world(t)
	v.now.SignedIn, v.now.Device, v.now.Other = true, device, computer.Sits
	if err := a.TakeOut(t.Context(), ""); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Dir(a.File)); !os.IsNotExist(err) {
		t.Error("a folder: ", err)
	}
}

// The trials on a real Windows ask how many keys are left, also where everybody gets the same one.
func TestTheRealKeyIsCounted(t *testing.T) {
	a, ours, v := world(t)
	ours.Real = standin.Device{ID: "0b9c0000-0000-4000-8000-00000000000e", Customer: standin.Customer, Key: "iog_real"}
	left := func(want int) {
		t.Helper()
		ours.Set(func(s *standin.Server) {
			if n := s.Left(); n != want {
				t.Errorf("%d are left, not %d", n, want)
			}
		})
	}
	left(0)
	in := func() {
		t.Helper()
		if err := errors.Join(a.SendCode(t.Context(), somebody), a.UseCode(t.Context(), standin.Digits)); err != nil || !v.now.SignedIn {
			t.Fatal(err, v.now)
		}
	}
	in()
	left(1)
	v.now.SignedIn, v.now.Device = false, "" // the service was installed again: a new key, and the one before is ended
	if err := a.Settle(t.Context()); err != nil {
		t.Error(err)
	}
	left(1)
	if err := a.TakeOut(t.Context(), ""); err != nil {
		t.Error(err)
	}
	left(0)
	in()
	left(1)
}

// On Windows nobody replaces a file while somebody reads it, so it is tried again for a moment.
func TestPatiently(t *testing.T) {
	busy, other := errors.New("busy"), errors.New("no such folder")
	isBusy := func(err error) bool { return errors.Is(err, busy) }
	n := 0
	if err := patiently(isBusy, func() error {
		if n++; n < 5 {
			return busy
		}
		return nil
	}); err != nil || n != 5 {
		t.Error(err, n)
	}
	n = 0
	if err := patiently(isBusy, func() error { n++; return other }); !errors.Is(err, other) || n != 1 {
		t.Error(err, n)
	}
	begun := time.Now()
	if err := patiently(isBusy, func() error { return busy }); !errors.Is(err, busy) || time.Since(begun) > 4*time.Second {
		t.Error(err, time.Since(begun))
	}
}

// A file that is cut off or comes from another person is no sign-in, and keeps nobody from a new one.
func TestAFileThatNobodyCanRead(t *testing.T) {
	a, _, _ := signedIn(t)
	if err := os.WriteFile(a.File, []byte(`{"refresh_tok`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := a.State(); s.Step != Email || s.Available != "" {
		t.Errorf("%+v", s)
	}
	_ = a.SendCode(t.Context(), somebody)
	if err := a.UseCode(t.Context(), standin.Digits); err != nil || a.State().Step != In {
		t.Errorf("%v %+v", err, a.State())
	}
}

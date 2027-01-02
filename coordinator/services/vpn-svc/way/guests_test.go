package way

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// guestWorld is a world in which homes may be there for others. It looks again at each line ten times a second.
func guestWorld(t *testing.T, change func(*Config)) (*world, *MemoryGuests) {
	t.Helper()
	guests := &MemoryGuests{}
	return newWorld(t, &Memory{}, func(c *Config) {
		c.Guests, c.Hosts, c.Recheck = guests, []string{Everybody}, 100*time.Millisecond
		if change != nil {
			change(c)
		}
	}), guests
}

// shares is a home that lets guests in.
func (w *world) shares(id, account string, key byte, takes int) *end {
	return w.end("home:"+id+":"+account, fmt.Sprintf(`{"t":"home","v":1,"key":"%s","version":"0.2.0","lists":true,"takes":%d}`, testKey(key), takes))
}

// guest is somebody who has asked for a home and got this one.
func (w *world) guest(guests *MemoryGuests, key byte) (session, credential string, at Place) {
	w.t.Helper()
	session = uuid.NewString()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var err error
		if at, err = w.hub.Pick(w.t.Context(), session, ""); err == nil {
			break
		} else if time.Now().After(deadline) {
			w.t.Fatal(err)
		}
	}
	credential, secret := Credential(session)
	guests.Add(Guest{Session: session, Computer: at.Computer, PublicKey: bytes.Repeat([]byte{key}, 32), SecretHash: secret})
	return session, credential, at
}

func (w *world) refuses(credential string) {
	w.t.Helper()
	ws, resp, err := websocket.Dial(w.t.Context(), w.url+"/v1/vpn/way", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + credential}}})
	if err == nil {
		_ = ws.CloseNow()
		w.t.Fatal("it is let in")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		w.t.Fatalf("%v", err)
	}
}

func (m *MemoryGuests) seenSoFar() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seen
}

// sharedBy is what the owner's page shows of an account's computers.
func (w *world) sharedBy(account string) any {
	w.t.Helper()
	code, said := w.call("GET", "/internal/v1/vpn/accounts/"+account+"/shared", token, nil)
	if code != http.StatusOK {
		w.t.Fatal(code)
	}
	return said["homes"]
}

const asDevice = `{"t":"device","v":1}`

// A connection that has ended for a newer one of the same customer frees its place at once, also when nobody has come yet.
func TestThePlaceOfAGuestThatIsOverIsFree(t *testing.T) {
	w, guests := guestWorld(t, func(c *Config) { c.Recheck = time.Hour })
	home := w.shares("pc-1", "ann", 9, 2)
	home.next("welcome")
	here, credential, _ := w.guest(guests, 1)
	guest := w.end(credential, asDevice)
	guest.next("welcome")
	guest.say(`{"t":"connect"}`)
	home.next("meet")
	coming, _, _ := w.guest(guests, 2)
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
		t.Fatalf("two are there, and a third one is let in: %v", err)
	}
	w.hub.GuestsOver([]string{here, coming})
	for range 2 {
		if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); err != nil {
			t.Fatal(err)
		}
	}
	if said := home.next("removed"); said.Device != here {
		t.Errorf("the home hears that %q is out", said.Device)
	}
	guest.say(`{"t":"connect"}`)
	if said := guest.next("gone"); said.Why != "removed" {
		t.Errorf("%+v", said)
	}
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
		t.Errorf("whoever is out has come back: %v", err)
	}
}

func TestAGuestReachesTheOneHomeItWasGivenAndLearnsNoMore(t *testing.T) {
	w, guests := guestWorld(t, nil)
	home := w.shares("pc-1", "ann", 9, 5)
	if welcome := home.next("welcome"); welcome.Guests == nil || len(*welcome.Guests) != 0 {
		t.Fatalf("%+v", welcome)
	}
	other := w.home("pc-2", "ann", 8) // it does not share
	other.next("welcome")
	session, credential, at := w.guest(guests, 1)
	if at.Computer != "pc-1" || at.Country != "de" || at.Key != testKey(9) {
		t.Fatalf("%+v", at)
	}
	guest := w.end(credential, asDevice)
	if welcome := guest.next("welcome"); len(*welcome.Homes) != 1 || (*welcome.Homes)[0].ID != session {
		t.Fatalf("a guest is told more than its own connection: %+v", *welcome.Homes)
	}
	guest.say(`{"t":"connect","home":"` + session + `"}`)
	atHome, atGuest := home.next("meet"), guest.next("meet")
	if !atHome.Guest || atHome.Device != session || atHome.Name != "" || atHome.Key != testKey(1) {
		t.Errorf("the home hears %+v", atHome)
	}
	if atGuest.Home != session || atGuest.Guest || atGuest.Conn != atHome.Conn || atGuest.PSK != atHome.PSK || atGuest.Key != testKey(9) {
		t.Errorf("the guest hears %+v", atGuest)
	}
	guest.packets(atHome.Conn, "out")
	if got := home.binary(5 * time.Second); got != "out" {
		t.Fatalf("%q", got)
	}
	// By the number of the computer, of another one or of somebody's device it gets nowhere.
	for _, ask := range []string{"pc-1", "pc-2", uuid.NewString()} {
		guest.say(`{"t":"connect","home":"` + ask + `"}`)
		if no := guest.next("no"); no.Why != "home_away" {
			t.Errorf("%s: %+v", ask, no)
		}
	}

	// The owner's page counts it, and does not name it among the devices.
	_, list := w.call("GET", "/internal/v1/vpn/accounts/ann/devices", token, nil)
	if got := fmt.Sprint(list["devices"], w.sharedBy("ann")); got != "[] [map[guests:1 id:pc-1 takes:5]]" {
		t.Error(got)
	}
	if homes, devices := w.hub.count(); homes != 2 || devices != 0 {
		t.Errorf("%d homes and %d devices", homes, devices)
	}
	w.refuses(credential[:len(credential)-1] + "!")
	w.refuses(guestToken + uuid.NewString() + "_" + credential[len(guestToken)+37:])
}

func TestTheOwnersOwnDevicesAndAGuestDoNotDisturbEachOther(t *testing.T) {
	w, guests := guestWorld(t, nil)
	phone, own := w.device("ann", "phone", 2)
	home := w.shares("pc-1", "ann", 9, 5)
	home.next("welcome")
	_, credential, _ := w.guest(guests, 1)
	guest, device := w.end(credential, asDevice), w.end(own, asDevice)
	guest.say(`{"t":"connect"}`)
	session := home.next("meet").Device
	device.say(`{"t":"connect"}`)
	if meet := home.next("meet"); meet.Guest || meet.Device != phone || meet.Name != "phone" {
		t.Errorf("%+v", meet)
	}
	// The owner shares no more: the own phone stays, the guest goes.
	home.say(`{"t":"takes"}`)
	if removed := home.next("removed"); removed.Device != session {
		t.Errorf("%+v", removed)
	}
	if gone := guest.next("gone"); gone.Why != "removed" {
		t.Errorf("%+v", gone)
	}
	guest.ends()
	device.say(`{"t":"connect","home":"pc-1"}`)
	if meet := home.next("meet"); meet.Device != phone {
		t.Errorf("%+v", meet)
	}
}

// Whatever ends a guest ends it at once, at both ends, and it does not come in again.
func TestAHomeMayBeThereForGuestsAlone(t *testing.T) {
	w, guests := guestWorld(t, nil)
	_, own := w.device("ann", "phone", 2)
	home := w.end("home:pc-1:ann", `{"t":"home","v":1,"key":"`+testKey(9)+`","lists":true,"takes":5,"only_guests":true}`)
	home.next("welcome")
	device := w.end(own, asDevice)
	if welcome := device.next("welcome"); len(*welcome.Homes) != 0 {
		t.Errorf("the owner's phone sees %+v", *welcome.Homes)
	}
	for _, ask := range []string{`{"t":"connect"}`, `{"t":"connect","home":"pc-1"}`} {
		device.say(ask)
		if no := device.next("no"); no.Why != "home_away" {
			t.Errorf("%+v", no)
		}
	}
	session, credential, _ := w.guest(guests, 1)
	guest := w.end(credential, asDevice)
	guest.say(`{"t":"connect"}`)
	if meet := home.next("meet"); meet.Device != session {
		t.Errorf("%+v", meet)
	}

	// The owner's other yes, and its no: the guest notices neither.
	home.say(`{"t":"takes","takes":5}`)
	if now := device.next("homes"); len(*now.Homes) != 1 {
		t.Errorf("%+v", *now.Homes)
	}
	device.say(`{"t":"connect"}`)
	if meet := home.next("meet"); meet.Guest {
		t.Errorf("%+v", meet)
	}
	to := device.next("meet").Conn
	home.say(`{"t":"takes","takes":5,"only_guests":true}`)
	if now := device.next("homes"); len(*now.Homes) != 0 {
		t.Errorf("%+v", *now.Homes)
	}
	device.packets(to, "late")
	guest.packets(guest.next("meet").Conn, "out")
	if got := home.binary(5 * time.Second); got != "out" {
		t.Errorf("%q", got)
	}
}

func TestAGuestWhoseConnectionIsOverIsOut(t *testing.T) {
	w, guests := guestWorld(t, nil)
	home := w.shares("pc-1", "ann", 9, 5)
	session, credential, _ := w.guest(guests, 1)
	guest := w.end(credential, asDevice)
	guest.say(`{"t":"connect"}`)
	conn := home.next("meet").Conn
	for deadline := time.Now().Add(5 * time.Second); guests.seenSoFar() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nobody notes until when it was there")
		}
	}
	guests.End(session)
	if removed := home.next("removed"); removed.Device != session {
		t.Errorf("%+v", removed)
	}
	if gone := guest.next("gone"); gone.Why != "removed" {
		t.Errorf("%+v", gone)
	}
	home.packets(conn, "late")
	if got := guest.binary(time.Second); got != "" {
		t.Errorf("%q", got)
	}
	w.refuses(credential)
}

// A guest may have gone while its home was away, or the other way round: the home hears whom it may still have.
func TestAHomeThatComesBackHearsWhomItMayStillHave(t *testing.T) {
	w, guests := guestWorld(t, nil)
	w.shares("pc-1", "ann", 9, 5).next("welcome")
	stays, credential, _ := w.guest(guests, 1)
	goes, _, _ := w.guest(guests, 2)
	guest := w.end(credential, asDevice)
	again := w.shares("pc-1", "ann", 9, 5)
	if welcome := again.next("welcome"); !slices.Contains(*welcome.Guests, stays) || !slices.Contains(*welcome.Guests, goes) {
		t.Fatalf("%+v", welcome.Guests)
	}
	guests.End(goes)
	// The one that was never introduced on this line goes as well: it may still be on its direct way.
	if removed := again.next("removed"); removed.Device != goes {
		t.Errorf("%+v", removed)
	}
	guest.say(`{"t":"connect"}`)
	if meet := again.next("meet"); meet.Device != stays {
		t.Errorf("%+v", meet)
	}
}

func TestTheOwnersNoFromTheWebsite(t *testing.T) {
	const off = "/internal/v1/vpn/accounts/ann/homes/pc-1/guests"
	noHome := func(w *world) {
		w.t.Helper()
		if at, err := w.hub.Pick(w.t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
			w.t.Fatalf("somebody is brought there: %+v, %v", at, err)
		}
	}
	t.Run("the computer is here", func(t *testing.T) {
		w, guests := guestWorld(t, nil)
		home := w.shares("pc-1", "ann", 9, 5)
		session, credential, _ := w.guest(guests, 1)
		guest := w.end(credential, asDevice)
		guest.say(`{"t":"connect"}`)
		home.next("meet")
		if code, _ := w.call("DELETE", "/internal/v1/vpn/accounts/bob/homes/pc-1/guests", token, nil); code != http.StatusNotFound {
			t.Errorf("somebody else: %d", code)
		}
		if code, _ := w.call("DELETE", off, "another-token", nil); code != http.StatusUnauthorized {
			t.Errorf("without a token: %d", code)
		}
		if code, _ := w.call("DELETE", off, token, nil); code != http.StatusNoContent {
			t.Fatal(code)
		}
		home.next("stop")
		if removed := home.next("removed"); removed.Device != session {
			t.Errorf("%+v", removed)
		}
		guest.ends()
		noHome(w)
		w.refuses(credential)
		// A yes that was on its way does not count, and a later one does when the computer has written the no down.
		home.say(`{"t":"takes","takes":5}`)
		home.next("stop")
		noHome(w)
		home.say(`{"t":"stopped"}`)
		home.say(`{"t":"takes","takes":5}`)
		w.guest(guests, 1)
	})
	t.Run("the computer is away", func(t *testing.T) {
		w, guests := guestWorld(t, nil)
		w.stands("pc-1", "ann", "DE")
		if code, _ := w.call("DELETE", off, token, nil); code != http.StatusNoContent {
			t.Fatal(code)
		}
		home := w.shares("pc-1", "ann", 9, 5)
		home.next("stop")
		noHome(w)
		home.say(`{"t":"stopped"}`)
		home.say(`{"t":"takes","takes":5}`)
		w.guest(guests, 1)
	})
}

func TestWhereNobodyIsBrought(t *testing.T) {
	for name, c := range map[string]struct {
		country string
		held    bool
		takes   int
		asked   string
	}{
		"a country where we do not offer it": {country: "OM", takes: 5},
		"a country nobody knows":             {country: "", takes: 5},
		"its owner has paused it":            {country: "DE", held: true, takes: 5},
		"it does not share":                  {country: "DE"},
		"somebody asks for another country":  {country: "DE", takes: 5, asked: "fr"},
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := guestWorld(t, func(cfg *Config) { cfg.Held = func(context.Context, string) bool { return c.held } })
			w.stands("pc-1", "ann", c.country)
			home := w.shares("pc-1", "ann", 9, c.takes)
			welcome, here := home.next("welcome"), c.country == "DE"
			if barred := welcome.Why == "not_offered"; barred == here || welcome.Shares != here {
				t.Errorf("the home hears whether it may: %+v", welcome)
			}
			time.Sleep(300 * time.Millisecond)
			if at, err := w.hub.Pick(t.Context(), uuid.NewString(), c.asked); !errors.Is(err, ErrNoHome) {
				t.Errorf("%+v, %v", at, err)
			}
			if in := w.hub.Countries(); c.asked == "" && len(in) != 0 {
				t.Errorf("the apps would show a home in %v", in)
			}
		})
	}
}

// A computer that is paused or moves while it has guests has none any more.
func TestWhatIsTrueNoMoreEndsTheGuests(t *testing.T) {
	for name, happens := range map[string]func(*world, *atomic.Bool){
		"paused":               func(_ *world, held *atomic.Bool) { held.Store(true) },
		"in another country":   func(w *world, _ *atomic.Bool) { w.stands("pc-1", "ann", "OM") },
		"somebody else has it": func(w *world, _ *atomic.Bool) { w.stands("pc-1", "bob", "DE") },
	} {
		t.Run(name, func(t *testing.T) {
			var held atomic.Bool
			w, guests := guestWorld(t, func(c *Config) { c.Held = func(context.Context, string) bool { return held.Load() } })
			home := w.shares("pc-1", "ann", 9, 5)
			_, credential, _ := w.guest(guests, 1)
			guest := w.end(credential, asDevice)
			guest.say(`{"t":"connect"}`)
			home.next("meet")
			happens(w, &held)
			if name == "paused" {
				home.next("removed") // what goes straight to the home would go on without us
				guest.ends()
			} else if left := home.next("welcome").Guests; len(*left) != 0 {
				t.Errorf("the home may still have %v", *left)
			}
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if left, _ := guests.GuestsOf(t.Context(), "pc-1"); len(left) == 0 {
					break
				} else if time.Now().After(deadline) {
					t.Fatal("its connection still counts")
				}
			}
		})
	}
}

func TestAHomeGetsNoMoreGuestsThanItTakes(t *testing.T) {
	w, guests := guestWorld(t, nil)
	w.shares("pc-1", "ann", 9, 1).next("welcome")
	w.shares("pc-2", "bob", 8, 2).next("welcome")
	at := map[string]int{}
	for range 3 {
		_, _, place := w.guest(guests, 1)
		at[place.Computer]++
	}
	if at["pc-1"] != 1 || at["pc-2"] != 2 {
		t.Errorf("%v", at)
	}
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) || len(w.hub.Countries()) != 0 {
		t.Errorf("both are full: %v, %v", err, w.hub.Countries())
	}
	// Who does not come in a minute loses the place.
	w.hub.mu.Lock()
	for id := range w.hub.homes["pc-1"].expected {
		w.hub.homes["pc-1"].expected[id] = time.Now().Add(-2 * arrives)
	}
	w.hub.mu.Unlock()
	if in := w.hub.Countries(); !slices.Equal(in, []string{"de"}) {
		t.Errorf("a place is free again in %v", in)
	}
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); err != nil {
		t.Error(err)
	}
}

func TestAHomeToWhichFewFindAWayComesLast(t *testing.T) {
	w, guests := guestWorld(t, nil)
	w.shares("pc-1", "ann", 9, 50).next("welcome")
	w.shares("pc-2", "bob", 8, 50).next("welcome")
	w.hub.mu.Lock()
	w.hub.homes["pc-1"].isFar = true
	w.hub.mu.Unlock()
	for range 20 {
		if _, _, at := w.guest(guests, 1); at.Computer != "pc-2" {
			t.Fatal("somebody is brought to the one that the last ones have not reached")
		}
	}
	// One whose router gives each other end another port comes last as well, and one without UDP never has a place.
	w.hub.mu.Lock()
	w.hub.homes["pc-1"].isFar = false
	w.hub.homes["pc-1"].look = look{"hard", false}
	w.hub.mu.Unlock()
	for range 20 {
		if _, _, at := w.guest(guests, 1); at.Computer != "pc-2" {
			t.Fatal("somebody is brought to the one that only some reach")
		}
	}
	w.hub.mu.Lock()
	for _, home := range w.hub.homes {
		home.look = look{"none", false}
	}
	w.hub.mu.Unlock()
	if at, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) || len(w.hub.Countries()) != 0 {
		t.Errorf("somebody is brought to a home without UDP: %+v %v", at, err)
	}
}

// Who hides his address goes no direct way, so nobody is brought together. That says nothing about the home. Of all others
// it is counted what goes through us.
func TestWhoHidesFindsNoDirectWay(t *testing.T) {
	w, guests := guestWorld(t, nil)
	home := w.shares("pc-1", "ann", 9, 5)
	home.next("welcome")
	_, own := w.device("ann", "phone", 2)
	met := func(credential, hello string) *end {
		t.Helper()
		e := w.end(credential, hello)
		e.next("welcome")
		e.say(`{"t":"connect"}`)
		conn := home.next("meet").Conn
		w.hub.mu.Lock()
		w.hub.meetings[conn].since = time.Now().Add(-2 * tries)
		w.hub.mu.Unlock()
		e.packets(conn, "out")
		if got := home.binary(5 * time.Second); got != "out" {
			t.Fatalf("%q", got)
		}
		home.packets(conn, "and back")
		if got := e.binary(5 * time.Second); got != "and back" {
			t.Fatalf("%q", got)
		}
		return e
	}
	isFar := func() bool {
		time.Sleep(300 * time.Millisecond) // it is looked at ten times a second
		w.hub.mu.Lock()
		defer w.hub.mu.Unlock()
		return w.hub.homes["pc-1"].isFar
	}
	_, hidden, _ := w.guest(guests, 1)
	for who, credential := range map[string]string{"guest": hidden, "own": own} {
		e := w.end(credential, `{"t":"device","v":1,"hide":true}`)
		e.say(`{"t":"connect"}`)
		if no := e.next("no"); no.Why != noDirectWay {
			t.Errorf("%s: %+v", who, no)
		}
		if n := testutil.ToFloat64(w.hub.opens.WithLabelValues(who, noDirectWay)); n != 1 {
			t.Errorf("%s: %v", who, n)
		}
	}
	w.hub.mu.Lock()
	if n := len(w.hub.meetings); n != 0 {
		t.Errorf("%d introductions", n)
	}
	w.hub.mu.Unlock()
	if isFar() {
		t.Error("the home counts as one that nobody reaches")
	}
	_, open, _ := w.guest(guests, 3)
	met(open, asDevice)
	if !isFar() {
		t.Error("one who tries the direct way for so long counts")
	}
	_ = met(own, asDevice)
	for _, who := range []string{"guest", "own"} {
		if out, back := testutil.ToFloat64(w.hub.relayed.WithLabelValues("device", who)), testutil.ToFloat64(w.hub.relayed.WithLabelValues("home", who)); out != 13 || back != 18 {
			t.Errorf("%s: %v there, %v back", who, out, back)
		}
	}
}

// Whoever shares for a day has the month for nothing.
func TestTheTimeOfSharingIsCounted(t *testing.T) {
	w, guests := guestWorld(t, func(c *Config) { c.Visit = getsOut })
	w.shares("pc-1", "ann", 9, 5).next("welcome")
	w.home("pc-2", "bob", 8).next("welcome")
	shared := func(account string) map[string]any {
		t.Helper()
		code, said := w.call("GET", "/internal/v1/vpn/accounts/"+account+"/shared", token, nil)
		if code != http.StatusOK {
			t.Fatal(code)
		}
		return said
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if d, _ := guests.SharedSince(t.Context(), "ann", 7); d >= 300*time.Millisecond {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("%v", d)
		}
	}
	if said := shared("ann"); said["enough"] != false || said["needs_minutes"] != 1440.0 || said["days"] != 7.0 {
		t.Errorf("%v", said)
	}
	_ = guests.Shared(t.Context(), "ann", "pc-3", 24*time.Hour)
	if said := shared("ann"); said["enough"] != true || said["minutes"] != 1440.0 {
		t.Errorf("%v", said)
	}
	if d, _ := guests.SharedSince(t.Context(), "bob", 7); d != 0 {
		t.Errorf("a computer that does not share: %v", d)
	}
}

// A home whose owner has said yes and that takes nobody now is on the page with the reason, and hears a no there.
func TestTheOwnerSeesWhyAHomeWaitsAndCanSwitchItOff(t *testing.T) {
	w, _ := guestWorld(t, nil)
	home := w.end("home:pc-1:ann", fmt.Sprintf(`{"t":"home","v":1,"key":"%s","lists":true,"only_guests":true,"waits":"battery"}`, testKey(9)))
	home.next("welcome")
	shows := func(want string) {
		t.Helper()
		var got string
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if got = fmt.Sprint(w.sharedBy("ann")); got == want {
				return
			}
		}
		t.Fatalf("the page shows %s and not %s", got, want)
	}
	shows("[map[guests:0 id:pc-1 takes:0 waits:battery]]")
	if got := fmt.Sprint(w.sharedBy("bob")); got != "[]" {
		t.Error(got)
	}
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
		t.Error(err)
	}
	home.say(`{"t":"takes","takes":5,"only_guests":true}`)
	shows("[map[guests:0 id:pc-1 takes:5]]")
	home.say(`{"t":"takes","only_guests":true,"waits":"<b>"}`)
	shows("[map[guests:0 id:pc-1 takes:0 waits:other]]")
	home.say(`{"t":"takes","only_guests":true,"waits":"lists"}`)
	shows("[map[guests:0 id:pc-1 takes:0 waits:lists]]")

	if code, _ := w.call("DELETE", "/internal/v1/vpn/accounts/ann/homes/pc-1/guests", token, nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	home.next("stop")
	shows("[]")
	// It has not written the no down and comes again: it hears it again.
	_ = home.ws.CloseNow()
	home = w.end("home:pc-1:ann", fmt.Sprintf(`{"t":"home","v":1,"key":"%s","lists":true,"only_guests":true,"waits":"battery"}`, testKey(9)))
	home.next("stop")
	shows("[]")
	home.say(`{"t":"stopped"}`)
	home.say(`{"t":"takes","only_guests":true,"waits":"elsewhere"}`)
	shows("[map[guests:0 id:pc-1 takes:0 waits:elsewhere]]")
}

// People ask for a home: a line that counts as one of a data center is none, and its owner hears why nobody comes. One
// that nobody can tell is taken.
func TestALineOfADataCenterIsNoHome(t *testing.T) {
	var now atomic.Value
	now.Store(uplink.DataCenter)
	w, guests := guestWorld(t, func(c *Config) {
		c.Uplink = func(string) (uplink.Uplink, bool) { return uplink.Uplink{Kind: now.Load().(string)}, now.Load() != "" }
	})
	home := w.shares("pc-1", "ann", 9, 5)
	home.next("welcome")
	shows := func(want string) {
		t.Helper()
		var got string
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if got = fmt.Sprint(w.sharedBy("ann")); got == want {
				return
			}
		}
		t.Fatalf("the page shows %s and not %s", got, want)
	}
	shows("[map[guests:0 id:pc-1 takes:0 waits:datacenter]]")
	if at, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
		t.Errorf("%+v, %v", at, err)
	}
	for _, kind := range []string{uplink.Unknown, "", uplink.Home} {
		now.Store(kind)
		shows("[map[guests:0 id:pc-1 takes:5]]")
	}
	_, credential, _ := w.guest(guests, 1)
	guest := w.end(credential, asDevice)
	guest.next("welcome")
	now.Store(uplink.DataCenter)
	guest.ends()
	shows("[map[guests:0 id:pc-1 takes:0 waits:datacenter]]")
	home.say(`{"t":"takes","takes":0}`)
	shows("[]")
}

// The programs of before know nothing of the lists of bad hosts, so nobody goes out through them, whatever they say.
func TestAProgramWithoutTheListsGetsNoGuests(t *testing.T) {
	w, _ := guestWorld(t, nil)
	home := w.end("home:pc-1:ann", `{"t":"home","v":1,"key":"`+testKey(9)+`","version":"0.1.24","takes":5}`)
	home.next("welcome")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		got := fmt.Sprint(w.sharedBy("ann"))
		if got == "[map[guests:0 id:pc-1 takes:0 waits:program]]" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(got)
		}
	}
	home.say(`{"t":"takes","takes":5}`)
	w.shares("pc-2", "bob", 8, 5).next("welcome")
	for range 3 {
		if at, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); err != nil || at.Computer != "pc-2" {
			t.Errorf("%+v, %v", at, err)
		}
	}
}

// While it is tried out, only the computers of some accounts are homes for others. The others hear and show what they do
// while homes are off, whatever they say.
func TestOnlyTheAccountsOfTheListAreHomes(t *testing.T) {
	hosts := []string{"ann"}
	w, guests := guestWorld(t, func(c *Config) { c.Hosts = hosts })
	w.stands("pc-1", "ann", "DE")
	w.stands("pc-2", "bob", "TR")
	credential, secret := Credential("of-before")
	guests.Add(Guest{Session: "of-before", Computer: "pc-2", PublicKey: bytes.Repeat([]byte{7}, 32), SecretHash: secret})

	bobs := w.shares("pc-2", "bob", 8, 5)
	if said := bobs.next("welcome"); said.Shares || said.Guests == nil || len(*said.Guests) != 0 {
		t.Errorf("bob's home hears that it is one: %+v", said)
	}
	w.refuses(credential)
	if home := w.shares("pc-1", "ann", 9, 5).next("welcome"); !home.Shares {
		t.Error("ann's home hears that it is none")
	}
	bobs.say(`{"t":"takes","takes":6}`)
	for n := range 5 {
		if _, _, at := w.guest(guests, byte(20+n)); at.Computer != "pc-1" {
			t.Fatalf("somebody is brought to %s", at.Computer)
		}
	}
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
		t.Errorf("ann's home is full, and there is another one: %v", err)
	}
	if got := w.hub.Countries(); slices.Contains(got, "tr") {
		t.Errorf("there is a home in %v", got)
	}
	if code, _ := w.call("GET", "/internal/v1/vpn/accounts/bob/shared", token, nil); code != http.StatusNotFound {
		t.Errorf("bob's page offers it: %d", code)
	}
	w.sharedBy("ann")
	// Whoever wants to say no may always do it.
	if code, _ := w.call("DELETE", "/internal/v1/vpn/accounts/bob/homes/pc-2/guests", token, nil); code != http.StatusNoContent {
		t.Errorf("bob cannot say no: %d", code)
	}
	bobs.next("stop")
}

func TestWithAnEmptyListNobodyIsAHome(t *testing.T) {
	w, _ := guestWorld(t, func(c *Config) { c.Hosts = nil })
	w.stands("pc-1", "ann", "DE")
	if home := w.shares("pc-1", "ann", 9, 5).next("welcome"); home.Shares {
		t.Error("it hears that it is one")
	}
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
		t.Error(err)
	}
}

// While the homes of others are off, a home says what it wants and nothing comes of it.
func TestWithoutGuestsAHomeIsThereForItsOwnerAlone(t *testing.T) {
	w := newWorld(t, &Memory{}, nil)
	home := w.shares("pc-1", "ann", 9, 5)
	home.next("welcome")
	home.say(`{"t":"takes","takes":5}`)
	home.say(`{"t":"stopped"}`)
	if _, err := w.hub.Pick(t.Context(), uuid.NewString(), ""); !errors.Is(err, ErrNoHome) {
		t.Error(err)
	}
	credential, _ := Credential(uuid.NewString())
	w.refuses(credential)
}

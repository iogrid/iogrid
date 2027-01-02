package way

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/iogrid/iogrid/coordinator/shared/direct"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

func key32(b byte) [32]byte { return [32]byte(bytes.Repeat([]byte{b}, 32)) }

// signer signs passes, and shows its keys at url.
type signer struct {
	t     *testing.T
	url   string
	key   ed25519.PrivateKey
	keys  atomic.Pointer[direct.Keys] // nil: nobody answers
	asked atomic.Int32
}

func newSigner(t *testing.T) *signer {
	t.Helper()
	s := &signer{t: t}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.url = srv.URL
	s.newKey()
	return s
}

func (s *signer) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.asked.Add(1)
	keys := s.keys.Load()
	if keys == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	_ = json.NewEncoder(w).Encode(*keys)
}

// RoundTrip answers without a network, for a test with a made-up clock. An answer takes a moment.
func (s *signer) RoundTrip(r *http.Request) (*http.Response, error) {
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-time.After(50 * time.Millisecond):
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w.Result(), nil
}

// newKey signs with another key from now on.
func (s *signer) newKey() {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		s.t.Fatal(err)
	}
	s.key = private
	s.keys.Store(&direct.Keys{direct.KeyID(public): public})
}

// pass is one for the computer pc-1.
func (s *signer) pass(from, to byte, change func(*direct.Pass)) string {
	s.t.Helper()
	now := time.Now().Truncate(time.Second)
	p := direct.Pass{JTI: strings.Repeat("a", 32), From: key32(from), Signs: key32(99), To: key32(to), Kind: direct.AI,
		Run: strings.Repeat("b", 32), For: strings.Repeat("c", 32), Most: 1000, Issued: now, Expires: now.Add(direct.Longest)}
	p.ToID = direct.ComputerMark(p.JTI, "pc-1")
	if change != nil {
		change(&p)
	}
	text, err := direct.Sign(p, direct.KeyID(s.key.Public().(ed25519.PublicKey)), s.key)
	if err != nil {
		s.t.Fatal(err)
	}
	return text
}

// doorWorld is a world with customers' doors.
func doorWorld(t *testing.T, change func(*Config)) (*world, *signer) {
	t.Helper()
	s := newSigner(t)
	doors, err := Passes(t.Context(), s.url)
	if err != nil {
		t.Fatal(err)
	}
	return newWorld(t, &Memory{}, func(c *Config) {
		c.Doors, c.Recheck = doors, 100*time.Millisecond
		if change != nil {
			change(c)
		}
	}), s
}

// works is a computer that takes customers; more are further words of its first ones.
func (w *world) works(id, account string, key byte, more string) *end {
	w.t.Helper()
	e := w.end("home:"+id+":"+account, `{"t":"home","v":1,"key":"`+testKey(key)+`","customers":true`+more+`}`)
	e.next("welcome")
	return e
}

func TestADoorComesToTheOneComputerOfItsPass(t *testing.T) {
	w, s := doorWorld(t, nil)
	// It stands where the VPN is not offered, which is nothing for customers' work.
	w.stands("pc-1", "ann", "OM")
	w.address = "198.51.100.9"
	home, other := w.works("pc-1", "ann", 9, ""), w.works("pc-2", "ann", 8, "")
	pass := s.pass(1, 9, nil)
	w.address = "203.0.113.7"
	door := w.end(pass, asDevice)
	name := text32(bytes.Repeat([]byte{9}, 32))
	if welcome := door.next("welcome"); len(*welcome.Homes) != 1 || (*welcome.Homes)[0].ID != name || len(welcome.STUN) != 2 {
		t.Fatalf("%+v", welcome)
	}
	for _, elsewhere := range []string{"pc-1", "pc-2", text32(bytes.Repeat([]byte{8}, 32))} {
		door.say(`{"t":"connect","home":"` + elsewhere + `"}`)
		if no := door.next("no"); no.Why != "home_away" {
			t.Errorf("%s: %+v", elsewhere, no)
		}
	}
	door.say(`{"t":"connect"}`)
	atHome, atDoor := home.next("meet"), door.next("meet")
	if atHome.Pass != pass || atHome.At != "203.0.113.7" || atHome.Key != testKey(1) || atHome.Guest || atHome.PSK != atDoor.PSK || atHome.Conn != atDoor.Conn {
		t.Errorf("the computer hears %+v", atHome)
	}
	if atDoor.Key != testKey(9) || atDoor.Home != name || atDoor.Pass != "" || atDoor.At != "198.51.100.9" {
		t.Errorf("the door hears %+v", atDoor)
	}
	door.packets(atDoor.Conn, "here am I")
	if got := home.binary(5 * time.Second); got != "here am I" {
		t.Errorf("%q", got)
	}
	// It is no device and no guest.
	if homes, devices := w.hub.count(); homes != 2 || devices != 0 {
		t.Errorf("%d homes and %d devices", homes, devices)
	}
	if _, guests := w.hub.sharing(); guests != 0 {
		t.Errorf("%d guests", guests)
	}
	// The computer checks the pass itself, and its word comes back.
	home.say(fmt.Sprintf(`{"t":"no","conn":%d,"why":"pass"}`, atHome.Conn))
	if no := door.next("no"); no.Why != "pass" {
		t.Errorf("%+v", no)
	}
	// Its owner takes no customers any more, and then some again.
	home.say(`{"t":"takes"}`)
	if now := door.next("homes"); len(*now.Homes) != 0 {
		t.Errorf("%+v", *now.Homes)
	}
	door.say(`{"t":"connect"}`)
	if no := door.next("no"); no.Why != "home_away" {
		t.Errorf("%+v", no)
	}
	home.say(`{"t":"takes","customers":true}`)
	if now := door.next("homes"); len(*now.Homes) != 1 {
		t.Errorf("%+v", *now.Homes)
	}
	// It goes, and comes back.
	_ = home.ws.CloseNow()
	if now := door.next("homes"); len(*now.Homes) != 0 {
		t.Errorf("%+v", *now.Homes)
	}
	w.works("pc-1", "ann", 9, "")
	if now := door.next("homes"); len(*now.Homes) != 1 {
		t.Errorf("%+v", *now.Homes)
	}
	if got := other.binary(100 * time.Millisecond); got != "" {
		t.Errorf("the other computer hears %q", got)
	}
}

// The key of a computer is no secret, so another one can say that it is its own. It is not in the way of the right one, and
// gets none of its doors while that is away: no pass, and no address of a customer.
func TestAnotherComputerNamesTheSameKey(t *testing.T) {
	w, s := doorWorld(t, nil)
	home, other := w.works("pc-1", "ann", 9, ""), w.works("pc-2", "eve", 9, "")
	door := w.end(s.pass(1, 9, nil), asDevice)
	if welcome := door.next("welcome"); len(*welcome.Homes) != 1 {
		t.Errorf("%+v", *welcome.Homes)
	}
	door.say(`{"t":"connect"}`)
	if meet := home.next("meet"); meet.Key != testKey(1) {
		t.Errorf("%+v", meet)
	}
	_ = home.ws.CloseNow()
	if now := door.next("homes"); len(*now.Homes) != 0 {
		t.Errorf("%+v", *now.Homes)
	}
	door.say(`{"t":"connect"}`)
	if no := door.next("no"); no.Why != "home_away" {
		t.Errorf("%+v", no)
	}
	// Its own doors it gets.
	ours := w.end(s.pass(2, 9, func(p *direct.Pass) { p.ToID = direct.ComputerMark(p.JTI, "pc-2") }), asDevice)
	ours.say(`{"t":"connect"}`)
	if meet := other.next("meet"); meet.Key != testKey(2) {
		t.Errorf("the other computer hears of the first one's door: %+v", meet)
	}
}

func TestAPassThatDoesNotCount(t *testing.T) {
	w, s := doorWorld(t, nil)
	stranger := newSigner(t)
	good := s.pass(1, 9, nil)
	old := s.pass(1, 9, func(p *direct.Pass) { p.Issued, p.Expires = p.Issued.Add(-time.Hour), p.Issued.Add(-50*time.Minute) })
	for what, pass := range map[string]string{"old": old, "of another signer": stranger.pass(1, 9, nil), "cut off": good[:len(good)-4]} {
		if code, said := w.call("GET", "/v1/vpn/way", pass, nil); code != http.StatusUnauthorized || said["code"] != "pass" {
			t.Errorf("%s: %d %v", what, code, said)
		}
	}
	if code, _ := w.call("GET", "/v1/vpn/way", good, nil); code == http.StatusUnauthorized || code >= 500 {
		t.Errorf("the good one: %d", code)
	}
	// While there are no doors at all, a pass opens nothing either.
	without := newWorld(t, &Memory{}, nil)
	if code, _ := without.call("GET", "/v1/vpn/way", good, nil); code != http.StatusUnauthorized {
		t.Errorf("without doors: %d", code)
	}
}

// A line ends with its pass, also one that says nothing. With the next pass it is there again.
func TestALineEndsWithItsPass(t *testing.T) {
	w, s := doorWorld(t, nil)
	home := w.works("pc-1", "ann", 9, "")
	const good = 2 * time.Second
	soon := func(p *direct.Pass) { p.Issued, p.Expires = p.Issued.Add(good-direct.Longest), p.Issued.Add(good) }
	door, quiet := w.end(s.pass(1, 9, soon), asDevice), w.end(s.pass(2, 9, soon), asDevice)
	door.say(`{"t":"connect"}`)
	door.packets(home.next("meet").Conn, "here am I")
	if got := home.binary(5 * time.Second); got != "here am I" {
		t.Errorf("%q", got)
	}
	began := time.Now()
	door.ends()
	quiet.ends()
	if took := time.Since(began); took > good+time.Second {
		t.Errorf("after %v", took)
	}
	w.until("they are still in the list", func() bool {
		w.hub.mu.Lock()
		defer w.hub.mu.Unlock()
		return len(w.hub.devices) == 0
	})
	again := w.end(s.pass(1, 9, nil), asDevice)
	again.say(`{"t":"connect"}`)
	home.next("meet")
}

// Nobody's packets go through us: not those of an own device, of a guest or of a customer. WireGuard's begin with 1, 2, 3
// or 4 and three zeros.
func TestOnlySealedWordsGoThroughUs(t *testing.T) {
	w, s := doorWorld(t, func(c *Config) { c.Guests, c.Hosts = &MemoryGuests{}, []string{Everybody} })
	guests := w.hub.cfg.Guests.(*MemoryGuests)
	home := w.works("pc-1", "ann", 9, `,"lists":true,"takes":5`)
	_, own := w.device("ann", "phone", 2)
	_, guest, _ := w.guest(guests, 3)
	refused := 0.0
	for who, credential := range map[string]string{"own": own, "guest": guest, "door": s.pass(1, 9, nil)} {
		e := w.end(credential, asDevice)
		e.say(`{"t":"connect"}`)
		conn := home.next("meet").Conn
		e.next("meet")
		greeting, data := carried("\x01\x00\x00\x00"+strings.Repeat("x", 144)), carried("\x04\x00\x00\x00"+strings.Repeat("x", 1200))
		for _, bad := range []string{greeting, data, greeting + data, packet(strings.Repeat("x", mostWord)), "x", carried(""), "\xff\xffiog1"} {
			e.sends(conn, bad)
			home.sends(conn, bad)
			refused += 2
		}
		refused += 2 // one message had two
		// The good one among the bad ones arrives alone.
		e.sends(conn, greeting+packet("to home")+data)
		if got := home.binary(5 * time.Second); got != "to home" {
			t.Errorf("%s: the home got %.80q", who, got)
		}
		home.sends(conn, greeting+packet("from home")+data)
		if got := e.binary(5 * time.Second); got != "from home" {
			t.Errorf("%s: it got %.80q", who, got)
		}
		refused += 4
		if got := testutil.ToFloat64(w.hub.refused); got != refused {
			t.Errorf("%s: %v packets are refused, not %v", who, got, refused)
		}
		_ = e.ws.CloseNow()
	}
	// What the two ends say to each other has an end in each minute.
	e := w.end(s.pass(4, 9, nil), asDevice)
	e.say(`{"t":"connect"}`)
	conn := home.next("meet").Conn
	const size = 1000
	for range 100 {
		e.packets(conn, strings.Repeat("x", size))
	}
	n := 0
	for home.binary(time.Second) != "" {
		n++
	}
	if most := mostSaid / (size + 6); n != most {
		t.Errorf("%d words arrive, and not %d", n, most)
	}
}

// Who finds no direct way hears that at once, where the two networks say so.
func TestWhichNetworksMeet(t *testing.T) {
	for _, c := range []struct {
		home, door string
		meet       bool
	}{
		{"", "", true},
		{`"reach":"usual"`, `"reach":"usual"`, true},
		{`"reach":"hard"`, `"reach":"usual"`, true},
		{`"reach":"usual"`, `"reach":"hard"`, true},
		{`"reach":"hard"`, `"reach":"hard"`, false},
		{`"reach":"hard","v6":true`, `"reach":"hard"`, false},
		{`"reach":"hard","v6":true`, `"reach":"hard","v6":true`, true},
		{`"reach":"none","v6":true`, `"reach":"none","v6":true`, true},
		{`"reach":"none"`, "", false},
		{"", `"reach":"none"`, false},
		{"", `"reach":"a new word"`, false},
	} {
		t.Run(c.home+"|"+c.door, func(t *testing.T) {
			w, s := doorWorld(t, nil)
			with := func(more string) string {
				if more == "" {
					return ""
				}
				return "," + more
			}
			home := w.works("pc-1", "ann", 9, with(c.home))
			hello := `{"t":"device","v":1` + with(c.door) + `}`
			door, ours := w.end(s.pass(1, 9, nil), hello), w.end(s.pass(2, 9, func(p *direct.Pass) { p.Own = true }), hello)
			door.say(`{"t":"connect"}`)
			if !c.meet {
				if no := door.next("no"); no.Why != noDirectWay {
					t.Errorf("%+v", no)
				}
				if n := testutil.ToFloat64(w.hub.opens.WithLabelValues("door", noDirectWay)); n != 1 {
					t.Errorf("%v are counted", n)
				}
			} else if meet := home.next("meet"); meet.Key != testKey(1) {
				t.Errorf("%+v", meet)
			}
			// Two ends of one person may stand in the same house, so they always try.
			ours.say(`{"t":"connect"}`)
			if meet := home.next("meet"); meet.Key != testKey(2) {
				t.Errorf("%+v", meet)
			}
		})
	}
}

// An end measures its network when our first word has told it where, so it says how it looks later, and again when it has
// gone elsewhere. In the numbers each line counts once.
func TestAnEndSaysHowItLooks(t *testing.T) {
	w, s := doorWorld(t, nil)
	home := w.works("pc-1", "ann", 9, "")
	door := w.end(s.pass(1, 9, nil), asDevice)
	door.next("welcome")
	home.say(`{"t":"reach","reach":"hard"}`)
	door.say(`{"t":"reach","reach":"hard"}`)
	shown := func() string {
		_, list := w.call("GET", "/internal/v1/vpn/way/computers?id=pc-1&id=pc-2", token, nil)
		return fmt.Sprint(list)
	}
	want := func(reach string, v6 bool) string {
		return fmt.Sprintf("map[computers:[map[customers:true id:pc-1 key:%s reach:%s v6:%v]]]", text32(bytes.Repeat([]byte{9}, 32)), reach, v6)
	}
	w.until("the list does not show it", func() bool { return shown() == want("hard", false) })
	door.say(`{"t":"connect"}`)
	if no := door.next("no"); no.Why != noDirectWay {
		t.Errorf("%+v", no)
	}
	door.say(`{"t":"reach","reach":"usual"}`)
	door.say(`{"t":"connect"}`)
	conn := home.next("meet").Conn
	for range 2 { // a way that breaks and opens again is one introduction
		home.say(fmt.Sprintf(`{"t":"way","conn":%d,"direct":true}`, conn))
		home.say(fmt.Sprintf(`{"t":"way","conn":%d,"direct":false}`, conn))
	}
	home.say(`{"t":"reach","reach":"none","v6":true}`)
	w.until("the list does not show it", func() bool { return shown() == want("none", true) })
	for end, want := range map[[3]string]float64{{"home", "hard", "false"}: 1, {"door", "hard", "false"}: 1, {"door", "usual", "false"}: 0, {"home", "none", "true"}: 0} {
		if n := testutil.ToFloat64(w.hub.reaches.WithLabelValues(end[:]...)); n != want {
			t.Errorf("%v: %v", end, n)
		}
	}
	if n := testutil.ToFloat64(w.hub.opens.WithLabelValues("door", "direct")); n != 1 {
		t.Errorf("%v direct ways", n)
	}
	w.hub.stillNone(conn, w.hub.meetings[conn])
	if n := testutil.ToFloat64(w.hub.opens.WithLabelValues("door", noDirectWay)); n != 1 {
		t.Errorf("one that has opened counts as none as well: %v", n)
	}
	// Nobody passes packets on for two others yet.
	if code, said := w.call("GET", "/internal/v1/vpn/way/carriers", token, nil); code != http.StatusOK || said["free"] != 0.0 {
		t.Errorf("%d %v", code, said)
	}
	for _, path := range []string{"computers", "carriers"} {
		if code, _ := w.call("GET", "/internal/v1/vpn/way/"+path, "", nil); code != http.StatusUnauthorized {
			t.Errorf("%s for everybody: %d", path, code)
		}
	}
	if _, list := newWorld(t, &Memory{}, nil).call("GET", "/internal/v1/vpn/way/computers", token, nil); fmt.Sprint(list) != "map[computers:[]]" {
		t.Error(list)
	}
}

// A Mac that is there for other work than the VPN is no home, and works for customers all the same.
func TestAComputerForOtherWorkTakesCustomers(t *testing.T) {
	var vpn atomic.Bool
	w, s := doorWorld(t, func(c *Config) {
		home := c.Home
		c.Works = home
		c.Home = func(ctx context.Context, credential string) (string, error) {
			if !vpn.Load() && strings.HasPrefix(credential, "home:pc-1:") {
				return "", &providerauth.KindError{}
			}
			return home(ctx, credential)
		}
	})
	_, own := w.device("ann", "phone", 2)
	home := w.end("home:pc-1:ann", `{"t":"home","v":1,"key":"`+testKey(9)+`","customers":true}`)
	if welcome := home.next("welcome"); len(*welcome.Devices) != 0 || welcome.Why != "" {
		t.Errorf("%+v", welcome)
	}
	device, door := w.end(own, asDevice), w.end(s.pass(1, 9, nil), asDevice)
	device.say(`{"t":"connect"}`)
	if no := device.next("no"); no.Why != "home_away" {
		t.Errorf("%+v", no)
	}
	door.say(`{"t":"connect"}`)
	if meet := home.next("meet"); meet.Key != testKey(1) {
		t.Errorf("%+v", meet)
	}
	// It may be a home now, so it comes again and is one.
	vpn.Store(true)
	home.ends()
	if welcome := w.works("pc-1", "ann", 9, ""); welcome == nil {
		t.Error("it does not come")
	}
	device.say(`{"t":"connect"}`)
	device.next("meet")
}

func TestTheKeysOfThePasses(t *testing.T) {
	s := newSigner(t)
	synctest.Test(t, func(t *testing.T) { theKeysOfThePasses(t, s) })
	for _, wrong := range []string{"", "program-gateway:8080", "ftp://x/keys", "http://"} {
		if _, err := Passes(t.Context(), wrong); err == nil {
			t.Errorf("%q is an address", wrong)
		}
	}
	if isPass(base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","typ":"JWT"}`)) + ".e30.x") {
		t.Error("what a computer shows is a pass")
	}
}

// ring are the keys of s, with the clock of the test.
func (s *signer) ring() *keyring {
	return &keyring{url: s.url, client: &http.Client{Transport: s, Timeout: 3 * time.Second}}
}

func theKeysOfThePasses(t *testing.T, s *signer) {
	k := s.ring()
	reads := func(what, pass string, want error, asked int32) {
		t.Helper()
		if _, err := k.read(t.Context(), pass); !errors.Is(err, want) {
			t.Errorf("%s: %v", what, err)
		}
		if n := s.asked.Load(); n != asked {
			t.Errorf("%s: the keys were asked for %d times, not %d", what, n, asked)
		}
	}
	reads("the first one", s.pass(1, 9, nil), nil, 1)
	reads("the second one", s.pass(2, 9, nil), nil, 1)
	first := s.pass(1, 9, nil)
	s.newKey()
	reads("a new key, a moment after the last question", s.pass(1, 9, nil), ErrNoPass, 1)
	time.Sleep(keysAgain)
	reads("a new key", s.pass(1, 9, nil), nil, 2)
	reads("the key from before", first, ErrNoPass, 2)
	// Nobody answers for a day.
	s.keys.Store(nil)
	time.Sleep(keysLast - time.Minute)
	reads("nobody answers", s.pass(1, 9, nil), nil, 3)
	time.Sleep(2 * time.Minute)
	if _, err := k.read(t.Context(), s.pass(1, 9, nil)); err == nil || errors.Is(err, ErrNoPass) {
		t.Errorf("after a day nobody can say whether it counts, and the answer is %v", err)
	}
}

// Somebody shows what looks like a pass and breaks off at once, again and again, just before the good ones come.
func TestNobodyKeepsTheKeysAway(t *testing.T) {
	s := newSigner(t)
	madeUp := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"EdDSA","typ":"iogrid-direct+jwt"}`)) + ".e30.x"
	synctest.Test(t, func(t *testing.T) {
		k := s.ring()
		gone, leave := context.WithCancel(t.Context())
		leave()
		for range 200 {
			_, _ = k.read(gone, madeUp)
			time.Sleep(time.Second)
			if _, err := k.read(t.Context(), s.pass(1, 9, nil)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(keysAgain - time.Second)
		}
		// Whoever comes while the question is on its way waits for it, and asks no second time.
		time.Sleep(keysFresh)
		asked := s.asked.Load()
		_, _ = k.read(gone, madeUp)
		if _, err := k.read(t.Context(), s.pass(1, 9, nil)); err != nil || s.asked.Load() != asked+1 {
			t.Errorf("%v, asked for %d times", err, s.asked.Load()-asked)
		}
	})
}

// The keys are there before the first door comes, and nobody has to ask for newer ones. When nobody answers it asks again soon.
func TestTheKeysComeByThemselves(t *testing.T) {
	s := newSigner(t)
	synctest.Test(t, func(t *testing.T) {
		k := s.ring()
		go k.keep(t.Context())
		for n := range int32(6) {
			time.Sleep(time.Second)
			if _, err := k.read(t.Context(), s.pass(1, 9, nil)); err != nil || s.asked.Load() != n+1 {
				t.Errorf("%v, asked for %d times, not %d", err, s.asked.Load(), n+1)
			}
			time.Sleep(keysFresh - time.Second + 100*time.Millisecond)
		}
		s.keys.Store(nil)
		time.Sleep(keysFresh)
		s.newKey()
		time.Sleep(keysAgain + time.Second)
		if keys, _ := k.known(); len(keys) != 1 || keys[direct.KeyID(s.key.Public().(ed25519.PublicKey))] == nil {
			t.Error("the new key is not there")
		}
	})
}

package way

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/iogrid/iogrid/coordinator/shared/ownhome"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
)

const token = "a-token-of-our-services"

type world struct {
	t   *testing.T
	hub *Hub
	url string

	// address is where the lines come from that are opened now, as our edge writes it down behind what a caller says.
	address string
	// says is what the caller writes there himself, with a comma behind it.
	says string

	mu        sync.Mutex
	computers map[string]ownhome.Computer
}

// Every credential "home:<id>:<account>" is a computer of that account, in Germany until it moves.
func newWorld(t *testing.T, store Store, change func(*Config)) *world {
	t.Helper()
	w := &world{t: t, address: "203.0.113.1", computers: map[string]ownhome.Computer{}}
	cfg := Config{Store: store, ServiceToken: token, NotOfferedIn: ownhome.NotOffered}
	cfg.Home = func(_ context.Context, credential string) (string, error) {
		parts := strings.Split(credential, ":")
		if len(parts) != 3 || parts[0] != "home" {
			return "", providerauth.ErrInvalid
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		if _, there := w.computers[parts[1]]; !there {
			w.computers[parts[1]] = ownhome.Computer{Owner: parts[2], Country: "DE"}
		}
		return parts[1], nil
	}
	cfg.Computer = func(_ context.Context, id string) (ownhome.Computer, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.computers[id], nil
	}
	if change != nil {
		change(&cfg)
	}
	w.hub = New(cfg)
	r := chi.NewRouter()
	w.hub.Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	w.url = srv.URL
	return w
}

// stands says whose a computer is from now on, and where.
func (w *world) stands(id, owner, country string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.computers[id] = ownhome.Computer{Owner: owner, Country: country}
}

func (w *world) call(method, path, bearer string, body any) (int, map[string]any) {
	w.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, w.url+path, bytes.NewReader(b))
	req.Header.Set("X-Forwarded-For", w.address)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	text, _ := io.ReadAll(resp.Body)
	var answer map[string]any
	_ = json.Unmarshal(text, &answer)
	return resp.StatusCode, answer
}

// device joins with a new code and returns its id and credential.
func (w *world) device(account, name string, key byte) (id, credential string) {
	w.t.Helper()
	code, made := w.call("POST", "/internal/v1/vpn/accounts/"+account+"/device-codes", token, nil)
	if code != http.StatusCreated {
		w.t.Fatalf("a code: %d %v", code, made)
	}
	code, joined := w.call("POST", "/v1/vpn/devices", "", map[string]string{"code": made["code"].(string), "name": name, "public_key": testKey(key)})
	if code != http.StatusCreated {
		w.t.Fatalf("joining: %d %v", code, joined)
	}
	return joined["device"].(string), joined["credential"].(string)
}

func testKey(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

type end struct {
	t  *testing.T
	ws *websocket.Conn
}

func (w *world) end(credential, hello string) *end {
	w.t.Helper()
	ws, _, err := websocket.Dial(w.t.Context(), w.url+"/v1/vpn/way", &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + credential}, "X-Forwarded-For": {w.says + w.address}, "X-Real-Ip": {w.says}},
		Subprotocols: []string{protocol}})
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = ws.CloseNow() })
	ws.SetReadLimit(mostMessage)
	e := &end{w.t, ws}
	e.say(hello)
	return e
}

func (w *world) home(id, account string, key byte) *end {
	return w.end("home:"+id+":"+account, `{"t":"home","v":1,"key":"`+testKey(key)+`","version":"0.2.0"}`)
}

func (e *end) say(text string) {
	e.t.Helper()
	if err := e.ws.Write(e.t.Context(), websocket.MessageText, []byte(text)); err != nil {
		e.t.Fatal(err)
	}
}

// next reads the next words of the kind t.
func (e *end) next(t string) words {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 5*time.Second)
	defer cancel()
	for {
		kind, message, err := e.ws.Read(ctx)
		if err != nil {
			e.t.Fatalf("waiting for %q: %v", t, err)
		}
		var w words
		if kind == websocket.MessageText && json.Unmarshal(message, &w) == nil && w.T == t {
			return w
		}
	}
}

// packet is a sealed word as far as we see it: its length, and how it begins.
func packet(body string) string { return carried("iog1" + body) }

// carried is any packet with its length in front.
func carried(body string) string {
	return string(binary.BigEndian.AppendUint16(nil, uint16(len(body)))) + body
}

func (e *end) packets(conn uint32, body string) { e.t.Helper(); e.sends(conn, packet(body)) }

// sends sends a message with just these bytes.
func (e *end) sends(conn uint32, all string) {
	e.t.Helper()
	if err := e.ws.Write(e.t.Context(), websocket.MessageBinary, append(binary.BigEndian.AppendUint32(nil, conn), all...)); err != nil {
		e.t.Fatal(err)
	}
}

// binary reads what the next message with packets says behind "iog1", or "" when none comes.
func (e *end) binary(wait time.Duration) string {
	ctx, cancel := context.WithTimeout(e.t.Context(), wait)
	defer cancel()
	for {
		kind, message, err := e.ws.Read(ctx)
		if err != nil {
			return ""
		}
		if kind == websocket.MessageBinary {
			return strings.TrimPrefix(string(message[6:]), "iog1")
		}
	}
}

func TestTheTwoEndsAreIntroducedAndNobodyElse(t *testing.T) {
	w := newWorld(t, &Memory{}, nil)
	phone, credential := w.device("ann", "phone", 1)
	home := w.home("pc-1", "ann", 9)
	if welcome := home.next("welcome"); len(welcome.STUN) != 2 || welcome.Devices == nil || len(*welcome.Devices) != 1 || (*welcome.Devices)[0] != phone {
		t.Fatalf("%+v", welcome)
	}
	device := w.end(credential, `{"t":"device","v":1}`)
	if welcome := device.next("welcome"); welcome.Homes == nil || len(*welcome.Homes) != 1 || (*welcome.Homes)[0].ID != "pc-1" {
		t.Fatalf("%+v", welcome)
	}
	device.say(`{"t":"connect"}`)
	atHome, atDevice := home.next("meet"), device.next("meet")
	if atHome.Conn != atDevice.Conn || atHome.PSK != atDevice.PSK || len(atHome.PSK) != 44 ||
		atHome.Key != testKey(1) || atDevice.Key != testKey(9) || atHome.Device != phone || atHome.Name != "phone" || atDevice.Home != "pc-1" {
		t.Fatalf("\n%+v\n%+v", atHome, atDevice)
	}
	conn := atHome.Conn
	device.packets(conn, "to home")
	if got := home.binary(5 * time.Second); got != "to home" {
		t.Fatalf("%q", got)
	}
	home.packets(conn, "to the device")
	if got := device.binary(5 * time.Second); got != "to the device" {
		t.Fatalf("%q", got)
	}

	// Each introduction has a secret of its own.
	device.say(`{"t":"connect","home":"pc-1"}`)
	if again := home.next("meet"); again.PSK == atHome.PSK || again.Conn <= conn {
		t.Fatalf("%+v", again)
	}

	// Somebody else neither reaches this home nor gets a packet into the introduction.
	_, foreign := w.device("bob", "laptop", 2)
	other := w.end(foreign, `{"t":"device","v":1}`)
	if welcome := other.next("welcome"); len(*welcome.Homes) != 0 {
		t.Fatalf("%+v", welcome)
	}
	for _, ask := range []string{`{"t":"connect"}`, `{"t":"connect","home":"pc-1"}`} {
		other.say(ask)
		if no := other.next("no"); no.Why != "home_away" {
			t.Fatalf("%+v", no)
		}
	}
	other.packets(conn, "let me in")
	device.packets(conn, "after it")
	if got := home.binary(5 * time.Second); got != "after it" {
		t.Fatalf("the home got %q", got)
	}

	// The home says which way it is, and the owner's page shows it.
	home.say(fmt.Sprintf(`{"t":"way","conn":%d,"direct":true}`, conn+1))
	for i := 0; ; i++ {
		_, list := w.call("GET", "/internal/v1/vpn/accounts/ann/devices", token, nil)
		d := list["devices"].([]any)[0].(map[string]any)
		if d["direct"] == true && d["here"] == true && d["home"] == "pc-1" && d["last_seen_at"] != nil {
			break
		}
		if i > 100 {
			t.Fatalf("%v", list)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestADeviceThatIsRemovedIsOutAtOnce(t *testing.T) {
	w := newWorld(t, &Memory{}, nil)
	phone, credential := w.device("ann", "phone", 1)
	home := w.home("pc-1", "ann", 9)
	home.next("welcome")
	device := w.end(credential, `{"t":"device","v":1}`)
	device.say(`{"t":"connect"}`)
	conn := home.next("meet").Conn
	if code, _ := w.call("DELETE", "/internal/v1/vpn/accounts/bob/devices/"+phone, token, nil); code != http.StatusNotFound {
		t.Fatalf("somebody else: %d", code)
	}
	if code, _ := w.call("DELETE", "/internal/v1/vpn/accounts/ann/devices/"+phone, token, nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	if gone := home.next("gone"); gone.Conn != conn {
		t.Fatalf("%+v", gone)
	}
	if removed := home.next("removed"); removed.Device != phone {
		t.Fatalf("%+v", removed)
	}
	if gone := device.next("gone"); gone.Why != "removed" {
		t.Fatalf("%+v", gone)
	}
	home.packets(conn, "late")
	if got := device.binary(time.Second); got != "" {
		t.Fatalf("%q", got)
	}
	_, resp, err := websocket.Dial(t.Context(), w.url+"/v1/vpn/way", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + credential}}})
	if err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("it comes in again: %v", err)
	}
}

func TestWhoComesAgainTakesTheOldPlace(t *testing.T) {
	w := newWorld(t, &Memory{}, nil)
	_, credential := w.device("ann", "phone", 1)
	device := w.end(credential, `{"t":"device","v":1}`)
	device.next("welcome")
	first := w.home("pc-1", "ann", 9)
	first.next("welcome")
	if homes := device.next("homes"); len(*homes.Homes) != 1 {
		t.Fatalf("%+v", homes)
	}
	second := w.home("pc-1", "ann", 9)
	second.next("welcome")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := first.ws.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("the first line is still open: %v", err)
	}
	// It sees that this is another line.
	if again := device.next("homes"); (*again.Homes)[0].Line == 0 {
		t.Fatalf("%+v", again)
	}
	device.say(`{"t":"connect"}`)
	second.next("meet")
	_ = second.ws.CloseNow()
	for len(*device.next("homes").Homes) != 0 {
	}
}

// ends waits until our server has ended the line.
func (e *end) ends() {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 10*time.Second)
	defer cancel()
	for {
		if _, _, err := e.ws.Read(ctx); err != nil {
			if ctx.Err() != nil {
				e.t.Fatal("the line is still open")
			}
			return
		}
	}
}

// slow is a store in which something happens between a look at the devices and the answer.
type slow struct {
	Store
	meanwhile func()
}

func (s *slow) Devices(ctx context.Context, account string) ([]Device, error) {
	all, err := s.Store.Devices(ctx, account)
	if do := s.meanwhile; do != nil {
		s.meanwhile = nil
		do()
	}
	return all, err
}

// The owner removes a device in the very moment in which one of the two ends comes in. The one word that ends
// everything of the device finds no line then.
func TestADeviceThatIsRemovedWhileAnEndComesIn(t *testing.T) {
	for _, who := range []string{"the home", "the device"} {
		t.Run(who, func(t *testing.T) {
			store := &slow{Store: &Memory{}}
			w := newWorld(t, store, nil)
			phone, credential := w.device("ann", "phone", 1)
			removes := func() {
				if code, _ := w.call("DELETE", "/internal/v1/vpn/accounts/ann/devices/"+phone, token, nil); code != http.StatusNoContent {
					t.Error(code)
				}
			}
			if who == "the home" {
				store.meanwhile = removes
				home := w.home("pc-1", "ann", 9)
				if removed := home.next("removed"); removed.Device != phone {
					t.Fatalf("%+v", removed)
				}
				return
			}
			home := w.home("pc-1", "ann", 9)
			home.next("welcome")
			store.meanwhile = removes
			device := w.end(credential, `{"t":"device","v":1}`)
			device.ends()
			if _, devices := w.hub.count(); devices != 0 {
				t.Errorf("%d devices are here", devices)
			}
		})
	}
}

// Another process of ours has removed it, or a person at the database.
func TestADeviceThatIsRemovedSomewhereElse(t *testing.T) {
	store := &Memory{}
	w := newWorld(t, store, func(c *Config) { c.Recheck = 100 * time.Millisecond })
	phone, credential := w.device("ann", "phone", 1)
	home := w.home("pc-1", "ann", 9)
	home.next("welcome")
	device := w.end(credential, `{"t":"device","v":1}`)
	device.say(`{"t":"connect"}`)
	home.next("meet")
	if err := store.Remove(t.Context(), "ann", phone); err != nil {
		t.Fatal(err)
	}
	if removed := home.next("removed"); removed.Device != phone {
		t.Fatalf("%+v", removed)
	}
	if gone := device.next("gone"); gone.Why != "removed" {
		t.Fatalf("%+v", gone)
	}
	device.ends()
}

// The computer was set up again: the program from before ends everything, also what goes straight to it.
func TestAHomeWhoseKeyCountsNoMore(t *testing.T) {
	var is atomic.Pointer[error]
	w := newWorld(t, &Memory{}, func(c *Config) {
		c.Recheck = 100 * time.Millisecond
		who := c.Home
		c.Home = func(ctx context.Context, credential string) (string, error) {
			if err := is.Load(); err != nil && providerauth.WantsNewest(ctx) {
				return "", *err
			}
			return who(ctx, credential) // a cache has the key
		}
	})
	_, credential := w.device("ann", "phone", 1)
	home := w.home("pc-1", "ann", 9)
	home.next("welcome")
	device := w.end(credential, `{"t":"device","v":1}`)
	device.say(`{"t":"connect"}`)
	conn := home.next("meet").Conn
	device.next("meet")
	away := errors.New("nobody can say")
	is.Store(&away)
	time.Sleep(300 * time.Millisecond)
	home.packets(conn, "it goes on")
	if got := device.binary(5 * time.Second); got != "it goes on" {
		t.Fatalf("while nobody can say it: %q", got)
	}
	is.Store(&providerauth.ErrInvalid)
	if welcome := home.next("welcome"); welcome.Devices == nil || len(*welcome.Devices) != 0 {
		t.Fatalf("%+v", welcome)
	}
	home.ends()
}

// Where a computer stands and whose it is counts as long as its line is open, and also for what goes straight to it.
func TestAComputerThatMayNotBeUsed(t *testing.T) {
	w := newWorld(t, &Memory{}, func(c *Config) { c.Recheck = 100 * time.Millisecond })
	phone, credential := w.device("ann", "phone", 1)
	home := w.home("pc-1", "ann", 9)
	if welcome := home.next("welcome"); len(*welcome.Devices) != 1 {
		t.Fatalf("%+v", welcome)
	}
	device := w.end(credential, `{"t":"device","v":1}`)
	device.say(`{"t":"connect"}`)
	conn := home.next("meet").Conn
	for _, country := range []string{"OM", ""} {
		w.stands("pc-1", "ann", country)
		// A home ends whatever is not in its list, also a direct way.
		if welcome := home.next("welcome"); welcome.Devices == nil || len(*welcome.Devices) != 0 {
			t.Fatalf("%+v", welcome)
		}
		home.packets(conn, "late")
		home.ends()
		home = w.home("pc-1", "ann", 9)
		if welcome := home.next("welcome"); welcome.Devices == nil || len(*welcome.Devices) != 0 {
			t.Fatalf("%+v", welcome)
		}
		for _, ask := range []string{`{"t":"connect"}`, `{"t":"connect","home":"pc-1"}`} {
			device.say(ask)
			if no := device.next("no"); no.Why != "not_offered" {
				t.Fatalf("%+v", no)
			}
		}
		if _, list := w.call("GET", "/internal/v1/vpn/accounts/ann/devices", token, nil); len(list["homes"].([]any)) != 0 || !strings.Contains(fmt.Sprint(list["not_offered_in"]), "OM") {
			t.Errorf("%v", list)
		}
		// At home again it goes on by itself.
		w.stands("pc-1", "ann", "DE")
		home.ends()
		home = w.home("pc-1", "ann", 9)
		if welcome := home.next("welcome"); len(*welcome.Devices) != 1 || (*welcome.Devices)[0] != phone {
			t.Fatalf("%+v", welcome)
		}
		device.say(`{"t":"connect"}`)
		conn = home.next("meet").Conn
	}
	// It goes to another account, and then to none.
	w.stands("pc-1", "bob", "DE")
	if welcome := home.next("welcome"); len(*welcome.Devices) != 0 {
		t.Fatalf("%+v", welcome)
	}
	home.ends()
	device.say(`{"t":"connect","home":"pc-1"}`)
	if no := device.next("no"); no.Why != "home_away" {
		t.Fatalf("%+v", no)
	}
	w.stands("pc-1", "", "DE")
	if code, _ := w.call("GET", "/v1/vpn/way", "home:pc-1:ann", nil); code != http.StatusUnauthorized {
		t.Error(code)
	}
}

// A Mac that is a home gets a limit without the VPN, and its program does not start again: nobody goes out through it
// any more, also not on a direct way, and it does not come back.
func TestAHomeThatMayNotBeOneAnyMore(t *testing.T) {
	var limited atomic.Bool
	w := newWorld(t, &Memory{}, func(c *Config) {
		c.Recheck = 50 * time.Millisecond
		home := c.Home
		c.Home = func(ctx context.Context, credential string) (string, error) {
			if limited.Load() && credential == "home:pc-1:ann" {
				return "", &providerauth.KindError{}
			}
			return home(ctx, credential)
		}
	})
	_, credential := w.device("ann", "phone", 1)
	home, other := w.home("pc-1", "ann", 9), w.home("pc-2", "ann", 8)
	home.next("welcome")
	other.next("welcome")
	device := w.end(credential, `{"t":"device","v":1}`)
	device.say(`{"t":"connect","home":"pc-1"}`)
	home.next("meet")
	limited.Store(true)
	if welcome := home.next("welcome"); welcome.Devices == nil || len(*welcome.Devices) != 0 {
		t.Fatalf("%+v", welcome)
	}
	home.ends()
	device.say(`{"t":"connect","home":"pc-1"}`)
	if no := device.next("no"); no.Why != "home_away" {
		t.Fatalf("%+v", no)
	}
	if code, said := w.call("GET", "/v1/vpn/way", "home:pc-1:ann", nil); code != http.StatusForbidden || said["code"] != "kind_not_allowed" {
		t.Errorf("it comes again: %d %v", code, said)
	}
	device.say(`{"t":"connect"}`)
	other.next("meet")
}

// Nobody has said no when nobody answers.
func TestNobodyIsPutOutWhenNobodyAnswers(t *testing.T) {
	var away atomic.Bool
	w := newWorld(t, &Memory{}, func(c *Config) {
		c.Recheck = 20 * time.Millisecond
		home, computer := c.Home, c.Computer
		c.Home = func(ctx context.Context, credential string) (string, error) {
			if away.Load() && credential == "home:pc-1:ann" {
				return "", errors.New("no answer")
			}
			return home(ctx, credential)
		}
		c.Computer = func(ctx context.Context, id string) (ownhome.Computer, error) {
			if away.Load() {
				return ownhome.Computer{}, errors.New("no answer")
			}
			return computer(ctx, id)
		}
	})
	_, credential := w.device("ann", "phone", 1)
	home := w.home("pc-1", "ann", 9)
	home.next("welcome")
	away.Store(true)
	time.Sleep(200 * time.Millisecond)
	w.end(credential, `{"t":"device","v":1}`).say(`{"t":"connect"}`)
	home.next("meet")
	if code, _ := w.call("GET", "/v1/vpn/way", "home:pc-2:ann", nil); code < 500 {
		t.Errorf("a new one: %d", code)
	}
}

func TestSomebodyDeletesTheirAccount(t *testing.T) {
	w := newWorld(t, &Memory{}, nil)
	w.device("ann", "phone", 1)
	laptop, credential := w.device("ann", "laptop", 2)
	other, _ := w.device("bob", "phone", 3)
	home := w.home("pc-1", "ann", 9)
	home.next("welcome")
	device := w.end(credential, `{"t":"device","v":1}`)
	device.say(`{"t":"connect"}`)
	home.next("meet")
	if code, _ := w.call("DELETE", "/internal/v1/vpn/accounts/ann", "", nil); code != http.StatusUnauthorized {
		t.Fatal(code)
	}
	for range 2 {
		if code, _ := w.call("DELETE", "/internal/v1/vpn/accounts/ann", token, nil); code != http.StatusNoContent {
			t.Fatal(code)
		}
	}
	for home.next("removed").Device != laptop {
	}
	if gone := device.next("gone"); gone.Why != "removed" {
		t.Fatalf("%+v", gone)
	}
	if _, list := w.call("GET", "/internal/v1/vpn/accounts/bob/devices", token, nil); !strings.Contains(fmt.Sprint(list), other) {
		t.Errorf("%v", list)
	}
}

// Whoever sends more than they may waits, also with what goes nowhere.
func TestWhatOneLineSendsUsHasALimit(t *testing.T) {
	w := newWorld(t, &Memory{}, func(c *Config) { c.RelayRate = 1 << 20 })
	_, credential := w.device("ann", "phone", 1)
	home := w.home("pc-1", "ann", 9)
	device := w.end(credential, `{"t":"device","v":1}`)
	device.next("welcome")
	home.next("welcome")
	device.say(`{"t":"connect"}`)
	conn := home.next("meet").Conn
	const messages, size = 60, 32 << 10
	began := time.Now()
	go func() {
		for range messages {
			device.sends(conn, string(make([]byte, size-4)))
		}
		device.packets(conn, "at last")
	}()
	if got := home.binary(10 * time.Second); got != "at last" {
		t.Fatalf("%.50q", got)
	}
	// A quarter of a second's worth goes at once.
	want := time.Duration(float64(messages*size-1<<18) / (1 << 20) * float64(time.Second))
	if took := time.Since(began); took < want*9/10 || took > want*3/2 {
		t.Fatalf("%v, and not about %v", took, want)
	}
}

// stores are what keeps devices and codes. With the tag "integration" the one in PostgreSQL is there as well.
var stores = map[string]func(t *testing.T) Store{"memory": func(*testing.T) Store { return &Memory{} }}

func TestCodes(t *testing.T) {
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			store := store(t)
			w := newWorld(t, store, nil)
			account := uuid.NewString()
			codes := "/internal/v1/vpn/accounts/" + account + "/device-codes"
			if code, _ := w.call("POST", codes, "", nil); code != http.StatusUnauthorized {
				t.Fatalf("a code for nobody: %d", code)
			}
			_, made := w.call("POST", codes, token, nil)
			typed := strings.ToLower(strings.ReplaceAll(made["code"].(string), "-", " "))
			order := map[string]string{"code": typed, "name": "Laptop\n", "public_key": testKey(1)}
			if code, _ := w.call("POST", "/v1/vpn/devices", "", map[string]string{"code": typed, "public_key": "x"}); code != http.StatusBadRequest {
				t.Fatalf("without a key: %d", code)
			}
			if code, joined := w.call("POST", "/v1/vpn/devices", "", order); code != http.StatusCreated || joined["name"] != "Laptop" {
				t.Fatalf("%d %v", code, joined)
			}
			if code, _ := w.call("POST", "/v1/vpn/devices", "", order); code != http.StatusNotFound {
				t.Fatalf("a second time: %d", code)
			}
			// One that is too old.
			if err := store.AddCode(t.Context(), hash("AAAAA-AAAAA"), account, time.Now().Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			d := Device{ID: uuid.NewString(), Name: "x", PublicKey: make([]byte, 32), SecretHash: hash("x")}
			if _, err := store.UseCode(t.Context(), hash("AAAAA-AAAAA"), d); !errors.Is(err, ErrNoCode) {
				t.Fatal(err)
			}
			// Many codes at the same moment: one of them counts, and that one is over as well when the next one comes.
			add := func(i int) error {
				return store.AddCode(t.Context(), hash(fmt.Sprint(account, i)), account, time.Now().Add(time.Minute))
			}
			use := func(i int) error {
				h := hash(fmt.Sprint(account, i))
				_, err := store.UseCode(t.Context(), h, Device{ID: uuid.NewString(), Name: "x", PublicKey: make([]byte, 32), SecretHash: h})
				return err
			}
			const many = 20
			done := make(chan error)
			for i := range many {
				go func() { done <- add(i) }()
			}
			for range many {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			in := 1
			for i := range many {
				if err := use(i); err == nil {
					in++
				} else if !errors.Is(err, ErrNoCode) {
					t.Fatal(err)
				}
			}
			if in != 2 {
				t.Fatalf("%d codes of %d counted", in-1, many)
			}
			if err := errors.Join(add(0), add(1)); err != nil {
				t.Fatal(err)
			}
			if err := use(0); !errors.Is(err, ErrNoCode) {
				t.Fatal("an older code counts beside the newest one:", err)
			}
			// Another account's stays.
			if err := store.AddCode(t.Context(), hash(account), uuid.NewString(), time.Now().Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := use(1); err != nil {
				t.Fatal(err)
			}
			if _, err := store.UseCode(t.Context(), hash(account), d); err != nil {
				t.Fatal(err)
			}
			// As many devices as an account may have, and a code more, which stays unused.
			for in++; in <= MostDevices; in++ {
				err := errors.Join(add(in), use(in))
				if full := in == MostDevices; full != errors.Is(err, ErrTooMany) || (!full && err != nil) {
					t.Fatalf("after %d devices: %v", in, err)
				}
			}
			all, err := store.Devices(t.Context(), account)
			if err != nil || len(all) != MostDevices {
				t.Fatalf("%d devices, %v", len(all), err)
			}
			if err := store.Seen(t.Context(), all[0].ID); err != nil {
				t.Fatal(err)
			}
			if d, err := store.Device(t.Context(), all[0].ID); err != nil || time.Since(d.LastSeen) > time.Minute || d.Account != account {
				t.Fatalf("%+v %v", d, err)
			}
			for _, id := range []string{uuid.NewString(), "no-id"} {
				if _, err := store.Device(t.Context(), id); !errors.Is(err, ErrNoDevice) {
					t.Fatal(err)
				}
				if err := store.Remove(t.Context(), account, id); !errors.Is(err, ErrNoDevice) {
					t.Fatal(err)
				}
			}
			// Whoever deletes their account leaves neither a device nor a code.
			if gone, err := store.RemoveAll(t.Context(), account); err != nil || len(gone) != MostDevices || !slices.Contains(gone, all[0].ID) {
				t.Fatal(gone, err)
			}
			if gone, err := store.RemoveAll(t.Context(), account); err != nil || len(gone) != 0 {
				t.Fatal(gone, err)
			}
			if _, err := store.Device(t.Context(), all[0].ID); !errors.Is(err, ErrNoDevice) {
				t.Fatal(err)
			}
			if err := use(MostDevices); !errors.Is(err, ErrNoCode) {
				t.Fatal(err)
			}
		})
	}
}

// tries joins with a code that is none.
func (w *world) tries(code string) int {
	w.t.Helper()
	answer, _ := w.call("POST", "/v1/vpn/devices", "", map[string]string{"code": code, "public_key": testKey(1)})
	return answer
}

func TestNobodyTriesManyCodes(t *testing.T) {
	w := newWorld(t, &Memory{}, nil)
	// Many good ones from one address are nothing bad.
	for i := range 15 {
		w.device(fmt.Sprint("somebody-", i), "phone", 1)
	}
	for range 10 {
		if code := w.tries("AAAAA-BBBBB"); code != http.StatusNotFound {
			t.Fatal(code)
		}
	}
	for _, next := range []string{"AAAAA-BBBBB", "x"} {
		if code := w.tries(next); code != http.StatusTooManyRequests {
			t.Fatal(code)
		}
	}
	w.address = "203.0.113.2"
	w.device("ann", "phone", 1)
	for is, want := range map[string]float64{"made": 16, "used": 16, "wrong": 10, "refused": 2, "full": 0} {
		if got := testutil.ToFloat64(w.hub.codes.WithLabelValues(is)); got != want {
			t.Errorf("%s: %v", is, got)
		}
	}
}

// Where the edge does not say who comes, one caller with wrong codes keeps nobody out.
func TestWrongCodesKeepNobodyElseOut(t *testing.T) {
	w := newWorld(t, &Memory{}, nil)
	w.address = ""
	for i := range 300 {
		if code := w.tries("AAAAA-BBBBB"); code != http.StatusNotFound {
			t.Fatal(code)
		}
		if i%30 == 29 {
			w.device(fmt.Sprint("somebody-", i), "phone", 1)
		}
	}
}

func TestWordsAndCredentialsThatAreNone(t *testing.T) {
	w := newWorld(t, &Memory{}, nil)
	phone, credential := w.device("ann", "phone", 1)
	for _, bad := range []string{"", "x", "home:a", deviceToken + phone + "_x", deviceToken + "x", credential[:len(credential)-1], credential + "x"} {
		if code, _ := w.call("GET", "/v1/vpn/way", bad, nil); code != http.StatusUnauthorized {
			t.Errorf("%q: %d", bad, code)
		}
	}
	for _, hello := range []string{`{}`, `x`, `{"t":"home","v":1,"key":"` + testKey(1) + `"}`, `{"t":"device","v":2}`} {
		e := w.end(credential, hello)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		if _, _, err := e.ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Errorf("%s: %v", hello, err)
		}
		cancel()
	}
}

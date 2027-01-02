package computer

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// person is what our server knows about a key.
type person struct {
	customer, left string
	refuses        int    // the answer to whoever wants a way, if it is not 0
	code           string // and its code
	ended          string // the connection that is on has ended, and why
}

const (
	keyOne      = "iog_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	keyTwo      = "iog_fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	deviceOne   = "0b9c0000-0000-4000-8000-000000000001"
	deviceTwo   = "0b9c0000-0000-4000-8000-000000000002"
	personOne   = "5d1f0000-0000-4000-8000-000000000001"
	personTwo   = "5d1f0000-0000-4000-8000-000000000002"
	connection1 = "77aa0000-0000-4000-8000-000000000001"
)

func signInLine(device, customer, key string) string {
	return fmt.Sprintf(`{"do":"sign-in","device":%q,"customer":%q,"key":%q}`, device, customer, key)
}

// account answers to a key. Whoever asks with one that it does not know is signed out.
func (o *ours) account(w http.ResponseWriter, r *http.Request, key string) {
	p := o.people[key]
	isMine := p != nil && (strings.HasSuffix(r.URL.Path, "/sessions/"+connection1) || strings.HasSuffix(r.URL.Path, "/customers/"+p.customer+"/plan"))
	switch {
	case p == nil:
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"a valid API key is required"}`)
	case !isMine:
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"code":"not_found"}`)
	default:
		says := map[string]any{"balance": purse{p.left, "1000000000"}}
		if p.ended != "" && !strings.HasSuffix(r.URL.Path, "/plan") {
			says["ended"] = p.ended
		}
		_ = json.NewEncoder(w).Encode(says)
	}
}

// person changes what our server knows about a key.
func (w *world) person(key string, change func(*person)) {
	w.ours.mu.Lock()
	defer w.ours.mu.Unlock()
	change(w.people[key])
}

// accountWorld is a Mac on which nobody has signed in yet, and a server that knows two people.
func accountWorld(t *testing.T) *world {
	w := offWorld(t)
	w.asks = true
	w.people = map[string]*person{keyOne: {customer: personOne, left: "1600000000"}, keyTwo: {customer: personTwo, left: "900000000"}}
	w.start(t)
	return w
}

// AccountWorld is for the test of the panel, which cannot be in this package: a computer with Windows or Linux on which
// nobody has signed in yet. knows tells its server of a key.
func AccountWorld(t *testing.T) (c Client, knows func(key, customer, left string)) {
	w := accountWorld(t)
	return w.client, func(key, customer, left string) {
		w.ours.mu.Lock()
		defer w.ours.mu.Unlock()
		w.people[key] = &person{customer: customer, left: left}
	}
}

// line says one line to the service, and reads the status.
func (w *world) line(t *testing.T, line string) (s Status, answer string) {
	t.Helper()
	b, err := w.client.Say(t.Context(), []byte(line))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "iog_") {
		t.Errorf("a key comes out: %s", b)
	}
	_ = json.Unmarshal(b, &s)
	return s, strings.TrimSpace(string(b))
}

// left waits until the service knows the balance. It asks in the name of the account who, if there is one.
func (w *world) left(t *testing.T, amount string, who ...string) {
	t.Helper()
	for range 100 {
		s, _ := w.line(t, `{"do":"status"}`)
		if len(who) > 0 {
			s = w.engine.Status(t.Context(), who[0])
		}
		if s.Available == amount && s.Price == "1000000000" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("not %s left", amount)
}

func (w *world) file(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(memoryOf(w.folder))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// asked are all numbers and keys that our server has heard.
func (w *world) asked() []string {
	w.ours.mu.Lock()
	defer w.ours.mu.Unlock()
	return slices.Clone(w.heard)
}

func TestAMacAsksForAnAccount(t *testing.T) {
	t.Parallel()
	w := accountWorld(t)
	is := func(s Status, state State, why Problem, signedIn bool) {
		t.Helper()
		if s.State != state || s.Reason != why || s.SignedIn != signedIn || (s.Device != "") != signedIn || !signedIn && s.Available != "" || s.WasOn {
			t.Errorf("not %s %q %t: %+v", state, why, signedIn, s)
		}
	}
	s, _ := w.line(t, `{"do":"status"}`)
	is(s, Off, "", false) // nobody was signed out here
	s, _ = w.line(t, `{"do":"on","place":"de-frankfurt"}`)
	is(s, Failed, SignedOut, false)
	w.line(t, `{"do":"off"}`)
	for _, line := range []string{`{"do":"month","code":"7K3M7K3M7K3M7K3M7K3M"}`, `{"do":"month-off"}`, `{"do":"sign-in"}`, `{"do":"status","key":"` + keyOne + `"}`,
		signInLine("../etc", personOne, keyOne), signInLine(deviceOne, "", keyOne), signInLine(deviceOne, personOne, "0123456789012345")} {
		if _, got := w.line(t, line); got != `{"error":"not_understood"}` {
			t.Errorf("%s: %s", line, got)
		}
	}
	if got := w.asked(); len(got) > 0 {
		t.Fatal("nobody is signed in, and our server hears ", got)
	}

	s, _ = w.line(t, signInLine(deviceOne, personOne, keyOne))
	is(s, Off, "", true)
	w.left(t, "1600000000")
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.soon(t, "frankfurt")
	// The same once more changes nothing: an app that did not get the answer says it again.
	if s, _ = w.line(t, signInLine(deviceOne, personOne, keyOne)); s.State != On {
		t.Errorf("%+v", s)
	}
	w.person(keyOne, func(p *person) { p.left = "1590000000" })
	w.engine.look(t.Context())
	w.left(t, "1590000000")

	// It is used up: the VPN goes off, says why, and does not come back by itself.
	w.person(keyOne, func(p *person) { p.left, p.ended, p.refuses, p.code = "0", "balance_empty", 402, "balance_empty" })
	w.engine.look(t.Context())
	is(w.until(t, Failed, "de-frankfurt", 10*time.Second), Failed, BalanceEmpty, true)
	w.left(t, "0")
	w.soon(t, "the open internet")
	w.on(t, "")
	is(w.until(t, Failed, "de-frankfurt", 10*time.Second), Failed, BalanceEmpty, true)
	w.person(keyOne, func(p *person) { p.code, p.refuses = "account_frozen", 403 })
	w.on(t, "")
	time.Sleep(50 * time.Millisecond)
	is(w.until(t, Failed, "de-frankfurt", 10*time.Second), Failed, AccountFrozen, true)
	w.person(keyOne, func(p *person) { p.left, p.ended, p.refuses, p.code = "2000000000", "", 0, "" })
	w.on(t, "")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.left(t, "2000000000")

	// It starts again and is still signed in.
	w.end()
	w.start(t)
	s = w.until(t, On, "de-frankfurt", 20*time.Second)
	is(s, On, "", true)

	// The person takes this Mac off from another device.
	w.ours.mu.Lock()
	delete(w.people, keyOne)
	w.ours.mu.Unlock()
	w.engine.look(t.Context())
	is(w.until(t, Failed, "de-frankfurt", 10*time.Second), Failed, SignedOut, false)
	w.soon(t, "the open internet")
	if strings.Contains(w.file(t), "iog_") {
		t.Error("the key is still there")
	}
	s, _ = w.line(t, `{"do":"on"}`)
	is(s, Failed, SignedOut, false)
	w.end()
	w.start(t)
	s, _ = w.line(t, `{"do":"status"}`)
	is(s, Off, SignedOut, false)

	// Somebody signs in and out themselves, with the VPN on: after that there is nothing to complain about.
	w.line(t, signInLine(deviceTwo, personTwo, keyTwo))
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.line(t, `{"do":"sign-out"}`)
	is(w.until(t, Off, "de-frankfurt", 10*time.Second), Off, "", false)
	w.soon(t, "the open internet")
	if strings.Contains(w.file(t), "iog_") {
		t.Error("the key is still there")
	}
	s, _ = w.line(t, `{"do":"sign-out"}`) // once more
	is(s, Off, "", false)
	w.end()
	w.start(t)
	s, _ = w.line(t, `{"do":"status"}`)
	is(s, Off, "", false)

	for _, one := range w.asked() {
		if one != keyOne && one != keyTwo {
			t.Error("our server hears ", one)
		}
	}
	if b, err := os.ReadFile(w.folder + "/log"); err != nil || strings.Contains(string(b), "iog_") {
		t.Error("the key is in the log ", err)
	}
}

// A key that has ended while nobody uses the VPN is no reason for the next "on" to try the number.
func TestTheKeyEndsWhileItIsOff(t *testing.T) {
	t.Parallel()
	w := accountWorld(t)
	w.line(t, signInLine(deviceOne, personOne, keyOne))
	w.left(t, "1600000000")
	w.ours.mu.Lock()
	delete(w.people, keyOne)
	w.ours.mu.Unlock()
	w.on(t, "de-frankfurt") // before anybody has looked
	if s := w.until(t, Failed, "de-frankfurt", 10*time.Second); s.Reason != SignedOut || s.SignedIn {
		t.Errorf("%+v", s)
	}
	w.line(t, signInLine(deviceTwo, personTwo, keyOne)) // and this one our server does not know either
	w.engine.look(t.Context())
	if s, _ := w.line(t, `{"do":"status"}`); s.State != Off || s.Reason != SignedOut || s.SignedIn {
		t.Errorf("%+v", s)
	}
}

// A version until 0.1.24 knew only the number. Its file is as that version has written it.
func TestAMacWithANumberIsSignedOut(t *testing.T) {
	t.Parallel()
	w := accountWorld(t)
	w.end()
	before, err := newWho()
	if err != nil {
		t.Fatal(err)
	}
	old, err := json.Marshal(map[string]any{"number": before.Number, "key": before.Key, "place": "de-frankfurt", "on": true, "boot": "one", "month": "7K3M7K3M7K3M7K3M7K3M"})
	if err != nil {
		t.Fatal(err)
	}
	if err := write(memoryOf(w.folder), old); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		w.start(t)
		if s := w.until(t, Off, "de-frankfurt", time.Second); s.Reason != SignedOut || s.SignedIn || s.MonthReason != "" || !s.WasOn {
			t.Errorf("%+v", s)
		}
		w.on(t, "")
		w.line(t, `{"do":"off"}`)
		w.end()
	}
	if got := w.asked(); len(got) > 0 {
		t.Error("our server hears ", got)
	}
	w.start(t)
	if s, _ := w.line(t, signInLine(deviceOne, personOne, keyOne)); s.WasOn {
		t.Errorf("somebody has signed in: %+v", s)
	}
	w.on(t, "")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	m, err := remember(memoryOf(w.folder))
	if err != nil || m.Number != before.Number || m.Month != "7K3M7K3M7K3M7K3M7K3M" {
		t.Error("the number with the paid month is gone ", err)
	}
	if slices.Equal(m.Account.Own, before.Key) {
		t.Error("the key of WireGuard says which number this was")
	}
	if got := slices.Compact(w.asked()); !slices.Equal(got, []string{keyOne}) {
		t.Error("our server hears ", got)
	}
	// Taken away, the number stays alone.
	w.end()
	if err := rest(w.folder); err != nil {
		t.Fatal(err)
	}
	if got := w.file(t); got != fmt.Sprintf(`{"number":%q}`, before.Number) {
		t.Error("what stays: ", got)
	}
}

func TestTheAccountBelongsToWhoeverSits(t *testing.T) {
	t.Parallel()
	w := accountWorld(t)
	sits := func(who string) {
		w.pretend.mu.Lock()
		w.sitting = who
		w.pretend.mu.Unlock()
	}
	says := func(who, line string) Status {
		s, _ := w.engine.answer(t.Context(), who, []byte(line)).(Status)
		return s
	}
	sits("501")
	says("501", signInLine(deviceOne, personOne, keyOne))
	w.left(t, "1600000000", "501")
	says("501", `{"do":"on","place":"de-frankfurt"}`)
	w.until(t, On, "de-frankfurt", 20*time.Second)
	sits("502")
	s := says("502", `{"do":"on"}`)
	if s.State != Failed || s.Reason != SignedOut || s.SignedIn || s.Device != "" || s.Available != "" {
		t.Errorf("somebody else uses it up: %+v", s)
	}
	w.soon(t, "the open internet")
	sits("501")
	if s = says("501", `{"do":"status"}`); !s.SignedIn || s.Device != deviceOne {
		t.Errorf("the first one comes back: %+v", s)
	}
	sits("502")
	says("502", signInLine(deviceTwo, personTwo, keyTwo))
	sits("501")
	if s = says("501", `{"do":"status"}`); s.SignedIn || strings.Contains(w.file(t), keyOne) {
		t.Errorf("two are signed in: %+v", s)
	}
}

func TestASignInThatCannotBeWrittenDown(t *testing.T) {
	t.Parallel()
	w := accountWorld(t)
	w.line(t, signInLine(deviceOne, personOne, keyOne))
	w.engine.mu.Lock()
	file := w.engine.memory.file
	w.engine.memory.file = file + "/state.json" // a folder that is a file
	w.engine.mu.Unlock()
	for _, line := range []string{signInLine(deviceTwo, personTwo, keyTwo), `{"do":"sign-out"}`} {
		if _, got := w.line(t, line); got != `{"error":"broken"}` {
			t.Errorf("%s", got)
		}
	}
	if s, _ := w.line(t, `{"do":"status"}`); !s.SignedIn || s.Device != deviceOne {
		t.Errorf("%+v", s)
	}
	w.engine.mu.Lock()
	w.engine.memory.file = file
	w.engine.mu.Unlock()
}

// In a container there is no account.
func TestNobodySignsInToAContainer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, line := range []string{signInLine(deviceOne, personOne, keyOne), `{"do":"sign-out"}`} {
		if _, got := w.line(t, line); got != `{"error":"not_understood"}` {
			t.Errorf("%s", got)
		}
	}
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
}

func TestWhatOurServerSaysAboutAnAccount(t *testing.T) {
	for body, want := range map[string]struct {
		status int
		ended  Problem
		err    error
	}{
		`{"code":"unauthenticated"}`:                                         {401, "", SignedOut},
		`<html>Unauthorized</html>`:                                          {401, "", nil}, // somebody on the way: nobody is signed out by that
		`{"code":"balance_empty","balance":{"available":"0","x":1}}`:         {402, "", BalanceEmpty},
		`{"code":"account_frozen","message":"We have stopped your account"}`: {403, "", AccountFrozen},
		`{"code":"permission_denied"}`:                                       {403, "", nil},
		`{"code":"unavailable"}`:                                             {503, "", nil},
		`{"code":"resource_exhausted"}`:                                      {429, "", ServiceDown},
		`{"ended":"balance_empty"}`:                                          {200, BalanceEmpty, nil},
		`{"ended":"replaced"}`:                                               {200, "", nil},
	} {
		b, ended, err := ofAccount(want.status, []byte(body))
		if b != nil || ended != want.ended || err != want.err {
			t.Errorf("%s: %v %q %v", body, b, ended, err)
		}
	}
	if b, _, _ := ofAccount(200, []byte(`{"balance":{"available":"1600000000","price_per_gb":"1000000000"}}`)); b == nil || *b != (purse{"1600000000", "1000000000"}) {
		t.Error(b)
	}
	if b, _, _ := ofAccount(200, []byte(`{"balance":{"available":"<b>1</b>","price_per_gb":"1"}}`)); b != nil {
		t.Error("that is no amount: ", b)
	}
}

// From a version that knows only the number to one that asks for an account, with the VPN on: it goes off and says so, and
// that is no reason to go back to the old version.
func TestTheVersionThatAsksForAnAccount(t *testing.T) {
	t.Parallel()
	c := newTrial(t)
	c.until(t, "1.0.0", Off)
	if _, err := c.client.On(t.Context(), "de-frankfurt"); err != nil {
		t.Fatal(err)
	}
	c.until(t, "1.0.0", On)
	c.release("1.1.0", "asks for an account")
	if s := c.until(t, "1.1.0", Off); s.Reason != SignedOut || s.SignedIn || !s.WasOn {
		t.Errorf("%+v", s)
	}
	soon(t, "everything is done", c.isReady)
	if s := c.until(t, "1.1.0", Off); s.Reason != SignedOut || c.has(t, "program") != c.version("1.1.0", "asks for an account") {
		t.Errorf("%+v", s)
	}
	soon(t, "a program is on the open internet", func() bool { return strings.HasSuffix(c.has(t, "did"), "1.1.0 reads the open internet\n") })
}

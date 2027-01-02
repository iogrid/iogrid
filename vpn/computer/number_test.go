package computer

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/vpn/secret"
)

// oldWorld is a computer with Windows or Linux whose version 0.1.24 was on, and a server that knows two people. isPaid: a
// month is paid on its number.
func oldWorld(t *testing.T, isPaid bool) (w *world, number string) {
	w = offWorld(t)
	w.asks, w.keepsMonth = true, true
	w.people = map[string]*person{keyOne: {customer: personOne, left: "1600000000"}, keyTwo: {customer: personTwo, left: "900000000"}}
	before, err := newWho()
	if err != nil {
		t.Fatal(err)
	}
	w.months = map[string]*paid{}
	if isPaid {
		w.months[fingerprint("code", codeOne)] = &paid{on: []string{before.Number}}
	}
	old, err := json.Marshal(map[string]any{"number": before.Number, "key": before.Key, "place": "de-frankfurt", "on": true, "boot": "one", "month": codeOne, "months_before": []string{codeTwo}})
	if err != nil {
		t.Fatal(err)
	}
	if err := write(memoryOf(w.folder), old); err != nil {
		t.Fatal(err)
	}
	return w, before.Number
}

func (w *world) paid(change func(*paid)) {
	w.ours.mu.Lock()
	defer w.ours.mu.Unlock()
	change(w.months[fingerprint("code", codeOne)])
}

// Whoever has paid keeps it until it is over, on the number. Then there is the account, and never both.
func TestAPaidMonthGoesOnUntilItIsOver(t *testing.T) {
	t.Parallel()
	w, number := oldWorld(t, true)
	w.start(t)
	s := w.until(t, On, "de-frankfurt", 20*time.Second)
	if s.SignedIn || s.PaidUntil != "2999-02-01T00:00:00Z" || s.Reason != "" {
		t.Errorf("%+v", s)
	}
	w.soon(t, "frankfurt")
	w.line(t, `{"do":"sign-out"}`) // nobody is signed in, so this changes nothing
	// Our server does not answer after the next start: what it has said before is enough to be on.
	w.end()
	w.start(t)
	if s, _ := w.line(t, `{"do":"status"}`); s.PaidUntil != "2999-02-01T00:00:00Z" {
		t.Errorf("%+v", s)
	}
	w.until(t, On, "de-frankfurt", 20*time.Second)

	w.paid(func(m *paid) { m.isClosed = true })
	w.engine.look(t.Context())
	if s = w.until(t, Failed, "de-frankfurt", 10*time.Second); s.Reason != MonthEnded || s.PaidUntil != "" || s.Free != 0 || s.WasOn {
		t.Errorf("%+v", s)
	}
	w.soon(t, "the open internet")
	if got := w.file(t); strings.Contains(got, codeOne) || strings.Contains(got, codeTwo) {
		t.Error("the codes are still there: ", got)
	}
	if s, _ = w.line(t, `{"do":"on"}`); s.State != Failed || s.Reason != SignedOut {
		t.Errorf("%+v", s)
	}
	w.end()
	w.start(t)
	if s, _ = w.line(t, `{"do":"status"}`); s.State != Off || s.Reason != "" || s.Place != "de-frankfurt" {
		t.Errorf("%+v", s)
	}
	heard := len(w.asked())

	w.line(t, signInLine(deviceOne, personOne, keyOne))
	w.on(t, "")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.line(t, `{"do":"sign-out"}`)
	w.line(t, `{"do":"on"}`)
	w.engine.look(t.Context())
	if got := w.asked()[heard:]; slices.Contains(got, number) {
		t.Error("the number is used beside the account: ", got)
	}
}

// The free amount of the number has ended with the version before.
func TestANumberWithNothingPaidIsNotUsed(t *testing.T) {
	t.Parallel()
	w, number := oldWorld(t, false)
	w.start(t)
	if s := w.until(t, Failed, "de-frankfurt", 10*time.Second); s.Reason != SignedOut || s.PaidUntil != "" || s.Free != 0 || !s.WasOn {
		t.Errorf("%+v", s)
	}
	w.ours.mu.Lock()
	isIn := len(w.askers) > 0
	w.ours.mu.Unlock()
	if isIn {
		t.Error("it was on with the number")
	}
	heard := len(w.asked())
	w.end()
	w.start(t)
	if s, _ := w.line(t, `{"do":"status"}`); s.State != Off || s.Reason != "" {
		t.Errorf("%+v", s)
	}
	w.line(t, `{"do":"on"}`)
	w.engine.look(t.Context())
	if got := w.asked()[heard:]; len(got) > 0 {
		t.Error("it is asked about more than once: ", got)
	}
	// Taken away, nothing stays: no month is on this number.
	w.end()
	if err := rest(w.folder); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(memoryOf(w.folder)); !os.IsNotExist(err) {
		t.Error("the number stays: ", err)
	}
	_ = number
}

// As long as our server does not say what is paid, nobody is sent away and nothing is used up.
func TestNobodyKnowsYetWhatIsPaid(t *testing.T) {
	t.Parallel()
	w, _ := oldWorld(t, true)
	w.ours.status, w.ours.says = 502, "<html>"
	w.start(t)
	w.line(t, `{"do":"off"}`)
	if s := w.until(t, Off, "de-frankfurt", 5*time.Second); s.Reason != "" {
		t.Errorf("%+v", s)
	}
	w.on(t, "")
	w.until(t, Failed, "de-frankfurt", 10*time.Second)
	if s, _ := w.line(t, signInLine(deviceOne, personOne, keyOne)); s.SignedIn || !strings.Contains(w.file(t), codeOne) {
		t.Errorf("the month may be lost: %+v", s)
	}
	w.ours.mu.Lock()
	w.ours.status = 0
	w.ours.mu.Unlock()
	w.on(t, "")
	w.until(t, On, "de-frankfurt", 20*time.Second)
}

// Installed again after it was taken away in the middle of a month: only the number has stayed.
func TestTheMonthIsFoundAgain(t *testing.T) {
	t.Parallel()
	w, number := oldWorld(t, true)
	if err := write(memoryOf(w.folder), fmt.Appendf(nil, `{"number":%q}`, number)); err != nil {
		t.Fatal(err)
	}
	w.start(t)
	w.engine.look(t.Context())
	if s, _ := w.line(t, `{"do":"status"}`); s.State != Off || s.PaidUntil == "" {
		t.Errorf("%+v", s)
	}
	w.on(t, "de-frankfurt")
	w.until(t, On, "de-frankfurt", 20*time.Second)
	// Whoever signs in now does not lose it. The account begins when it is over.
	if s, _ := w.line(t, signInLine(deviceOne, personOne, keyOne)); s.SignedIn || s.PaidUntil == "" || s.State != On {
		t.Errorf("%+v", s)
	}
	w.paid(func(m *paid) { m.isClosed = true })
	w.engine.look(t.Context())
	w.until(t, Failed, "de-frankfurt", 10*time.Second)
	if s, _ := w.line(t, signInLine(deviceOne, personOne, keyOne)); !s.SignedIn || s.PaidUntil != "" {
		t.Errorf("%+v", s)
	}
	w.line(t, `{"do":"sign-out"}`)
	if s, _ := w.line(t, `{"do":"on"}`); s.Reason != SignedOut {
		t.Errorf("back on the number: %+v", s)
	}
}

func TestANewComputerHasNoNumberToAskFor(t *testing.T) {
	t.Parallel()
	w := offWorld(t)
	w.asks, w.keepsMonth = true, true
	w.people, w.months = map[string]*person{}, map[string]*paid{}
	w.start(t)
	w.engine.look(t.Context())
	if s, _ := w.line(t, `{"do":"status"}`); s.State != Off || s.Reason != "" || s.SignedIn {
		t.Errorf("%+v", s)
	}
	if got := w.asked(); len(got) > 0 {
		t.Error(got)
	}
}

// On a server nobody sits at a screen: there each account of it speaks for itself.
func TestTwoPeopleOfAServer(t *testing.T) {
	t.Parallel()
	w := accountWorld(t)
	says := func(who, line string) Status {
		s, ok := w.engine.answer(t.Context(), who, []byte(line)).(Status)
		if !ok {
			t.Fatalf("%s: no status", line)
		}
		return s
	}
	if s := says("1000", signInLine(deviceOne, personOne, keyOne)); !s.SignedIn {
		t.Errorf("%+v", s)
	}
	w.left(t, "1600000000", "1000")
	says("1000", `{"do":"on","place":"de-frankfurt"}`)
	w.until(t, On, "de-frankfurt", 20*time.Second)
	if s := says("1001", `{"do":"status"}`); s.SignedIn || s.Device != "" || s.Available != "" {
		t.Errorf("the second one sees the first one's: %+v", s)
	}
	if s := says("1001", `{"do":"on"}`); s.State != Failed || s.Reason != SignedOut {
		t.Errorf("the second one uses it up: %+v", s)
	}
	// Somebody sits down at the screen of the server while it is on.
	says("1000", `{"do":"on","place":"de-frankfurt"}`)
	w.until(t, On, "de-frankfurt", 20*time.Second)
	w.pretend.mu.Lock()
	w.sitting = "1001"
	w.pretend.mu.Unlock()
	w.engine.wake()
	if s := w.until(t, Failed, "de-frankfurt", 10*time.Second); s.Reason != OtherPerson {
		t.Errorf("%+v", s)
	}
}

// Where the system can seal it, the key is not in the file, and whoever cannot open it leaves it as it is.
func TestTheKeyInTheFile(t *testing.T) {
	m, err := remember(memoryOf(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	m.Account = &account{Device: deviceOne, Customer: personOne, Key: keyOne, Own: m.Key, For: "1"}
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(m.file)
	if err != nil || secret.Seals == strings.Contains(string(b), keyOne) {
		t.Errorf("the system seals: %t, and the key is in the file: %t %v", secret.Seals, strings.Contains(string(b), keyOne), err)
	}
	if again, err := remember(m.file); err != nil || again.Account == nil || again.Account.Key != keyOne || again.Sealed != nil {
		t.Errorf("%+v %v", again, err)
	}
	m.Account, m.Sealed = nil, []byte("of another computer")
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	if again, err := remember(m.file); err != nil || secret.Seals && (again.Account != nil || string(again.Sealed) != "of another computer") {
		t.Errorf("%+v %v", again, err)
	}
}

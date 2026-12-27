package meet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct"
)

func at(round uint32, ip string) direct.Message {
	return direct.Message{Kind: direct.At, Round: round, Candidate: "candidate:1 1 udp 2130706431 " + ip + " 4000 typ host"}
}

// An address inside a home is told only to somebody in the same home, and who that is we see ourselves.
func TestWhatIsToldToTheOtherEnd(t *testing.T) {
	const all = "192.168.1.2 198.51.100.1 100.64.1.1 fd00::1 2001:db8::1"
	const outside = "198.51.100.1 2001:db8::1"
	for name, c := range map[string]struct{ customer, home, told string }{
		"two homes":                {"198.51.100.1", "198.51.100.2", outside},
		"one home":                 {"198.51.100.1", "::ffff:198.51.100.1", all},
		"one home by IPv6":         {"2001:db8::1", "2001:db8::2", all},
		"two homes by IPv6":        {"2001:db8::1", "2001:db8:0:1::1", outside},
		"we do not know the home":  {"198.51.100.1", "", outside},
		"we do not know it of any": {"", "", outside},
	} {
		h := &home{customer: &customer{words: make(chan []byte, 99)}, slot: 1, words: make(chan []byte, 99)}
		from := func(s string) netip.Addr { a, _ := netip.ParseAddr(s); return a }
		h.isTogether.Store(together(from(c.customer), from(c.home)))
		for _, ip := range append(strings.Fields(all), "some-name.local", "home.example") {
			h.introduce(at(1, ip), h.sayCustomer)
		}
		var told []string
		for len(h.customer.words) > 0 {
			m, err := direct.Read(<-h.customer.words)
			if err != nil || m.Slot != 1 {
				t.Fatal(m, err)
			}
			var ip string
			if _, _ = fmt.Sscanf(m.Candidate, "candidate:1 1 udp 2130706431 %s", &ip); ip != "" {
				told = append(told, ip)
			}
		}
		if strings.Join(told, " ") != c.told {
			t.Errorf("%s: %v", name, told)
		}
	}
}

func TestWhatACallCosts(t *testing.T) {
	is := func(units uint64) direct.Statement { return direct.Statement{Units: units} }
	broken := direct.Statement{Broken: true}
	for _, c := range []struct {
		customer, home direct.Statement
		units          uint64
		ok             bool
	}{
		{is(3), is(3), 3, true}, {is(3), is(4), 3, false}, {is(0), is(4), 0, false},
		{broken, is(4), 4, true}, {is(3), broken, 3, true}, {broken, broken, 0, true},
	} {
		if units, ok := agreed(c.customer, c.home); units != c.units || ok != c.ok {
			t.Errorf("%+v: %d %v", c, units, ok)
		}
	}
}

// book is a ledger for a test.
type book struct {
	mu       sync.Mutex
	charged  map[string]uint64
	disagree int
	fails    bool
}

func (b *book) Budget(context.Context, Run) (uint64, error) { return 100, nil }

func (b *book) Charge(_ context.Context, _ Run, id string, units uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fails {
		return errors.New("the ledger is away")
	}
	b.charged[id] = units
	return nil
}

func (b *book) Disagree(context.Context, Run, string, uint64, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.disagree++
}

// has says how many calls are charged, and about how many the two did not agree.
func (b *book) has(charged, disagree int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.charged) == charged && b.disagree == disagree
}

func (b *book) fail(yes bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails = yes
}

// later lets time pass, and all that then happens.
func later(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// two is one customer's end and one home, each with its key.
type two struct {
	h              *home
	customer, home *direct.Key
}

func newTwo(t *testing.T, service *Service, b *book, who, provider string) *two {
	service.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &two{customer: newKey(t), home: newKey(t)}
	w.h = &home{
		customer: &customer{service: service, cert: w.customer.Cert(), to: To{Counter: b, Who: who}, words: make(chan []byte, 99)},
		run:      Run{ID: "run", ProviderID: provider}, cert: w.home.Cert(), words: make(chan []byte, 99),
	}
	return w
}

func (w *two) say(from int, key *direct.Key, call, units uint64) {
	w.h.count(from, key.Count(w.customer.Cert(), w.home.Cert(), direct.Statement{Call: call, Units: units}))
}

// A call is charged once, when both have signed it, whichever comes first and however often.
func TestACallIsChargedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &book{charged: map[string]uint64{}}
		w := newTwo(t, &Service{}, b, "a", "p")
		w.say(homesEnd, w.home, 1, 5)
		w.say(homesEnd, w.home, 1, 5)
		if !b.has(0, 0) {
			t.Fatal("charged by the word of one end")
		}
		w.say(customersEnd, w.home, 1, 5) // signed by the wrong one
		if !b.has(0, 0) {
			t.Fatal("charged by a signature of another")
		}
		b.fail(true)
		w.say(customersEnd, w.customer, 1, 5)
		w.say(customersEnd, w.customer, 2, 7)
		b.fail(false)
		w.say(homesEnd, w.home, 2, 7)
		later(waitFor + time.Second) // the one that failed is charged later
		if !b.has(2, 0) {
			t.Fatal("charged wrongly")
		}
	})
}

// Who signs nothing pays what the other end has counted.
func TestToSignNothingIsNotFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &book{charged: map[string]uint64{}}
		w := newTwo(t, &Service{}, b, "a", "p")
		w.say(homesEnd, w.home, 1, 5)
		later(waitFor - time.Second)
		if !b.has(0, 0) {
			t.Fatal("too early")
		}
		later(2 * time.Second)
		if !b.has(1, 0) {
			t.Fatal("it was free")
		}
		w.say(customersEnd, w.customer, 1, 5) // and what comes late is the same call
		later(waitFor + time.Second)
		if !b.has(1, 0) {
			t.Fatal("charged twice")
		}
	})
}

// To count differently does not pay: these two do not meet again, and who does it with three meets nobody.
func TestWhoCountsDifferently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, service := &book{charged: map[string]uint64{}}, &Service{}
		for n, provider := range []string{"p1", "p2", "p3"} {
			if !service.trust.has("liar", "p9") || !service.trust.has("liar", provider) {
				t.Fatalf("out after %d", n)
			}
			w := newTwo(t, service, b, "liar", provider)
			w.say(homesEnd, w.home, 1, 9)
			w.say(customersEnd, w.customer, 1, 1)
			if !b.has(0, n+1) {
				t.Fatal("charged wrongly")
			}
			if service.trust.has("liar", provider) {
				t.Fatal("they meet again")
			}
		}
		if service.trust.has("liar", "p9") {
			t.Error("he goes on")
		}
		if !service.trust.has("honest", "p1") {
			t.Error("a home is out because of one customer")
		}
		later(strikesFor + time.Second)
		if !service.trust.has("liar", "p1") || len(service.trust.with) != 2 {
			t.Error("it is never forgotten")
		}
	})
}

func newKey(t *testing.T) *direct.Key {
	key, err := direct.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

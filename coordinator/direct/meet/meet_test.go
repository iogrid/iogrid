package meet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"testing"

	"github.com/iogrid/iogrid/coordinator/direct"
)

func at(round uint32, ip string) direct.Message {
	return direct.Message{Kind: direct.At, Round: round, Candidate: "candidate:1 1 udp 2130706431 " + ip + " 4000 typ host"}
}

// An address inside a home is told only to somebody in the same home.
func TestWhatIsToldToTheOtherEnd(t *testing.T) {
	type said struct {
		from int
		ip   string
	}
	for name, c := range map[string]struct {
		said []said
		told [2][]string // to the customer's end, to the home
	}{
		"two homes": {
			[]said{{homesEnd, "192.168.1.2"}, {homesEnd, "198.51.100.1"}, {customersEnd, "10.0.0.3"}, {customersEnd, "198.51.100.2"}, {homesEnd, "100.64.1.1"}, {homesEnd, "fd00::1"}},
			[2][]string{{"198.51.100.1"}, {"198.51.100.2"}},
		},
		"one home": {
			[]said{{homesEnd, "192.168.1.2"}, {customersEnd, "192.168.1.3"}, {homesEnd, "198.51.100.1"}, {customersEnd, "198.51.100.1"}, {homesEnd, "192.168.1.4"}},
			[2][]string{{"198.51.100.1", "192.168.1.2", "192.168.1.4"}, {"198.51.100.1", "192.168.1.3"}},
		},
		"nobody knows yet":   {[]said{{homesEnd, "192.168.1.2"}, {homesEnd, "127.0.0.1"}, {customersEnd, "0.0.0.0"}}, [2][]string{}},
		"IPv6 needs no more": {[]said{{homesEnd, "2001:db8::1"}}, [2][]string{{"2001:db8::1"}, nil}},
		"no address":         {[]said{{homesEnd, "some-name.local"}, {homesEnd, "home.example"}}, [2][]string{}},
	} {
		h := &home{customer: &customer{words: make(chan []byte, 99)}, slot: 1, words: make(chan []byte, 99)}
		for _, s := range c.said {
			say := h.sayHome
			if s.from == homesEnd {
				say = h.sayCustomer
			}
			h.introduce(s.from, at(1, s.ip), say)
		}
		var told [2][]string
		for i, words := range []chan []byte{h.customer.words, h.words} {
			for len(words) > 0 {
				m, err := direct.Read(<-words)
				if err != nil {
					t.Fatal(err)
				}
				var ip string
				_, _ = fmt.Sscanf(m.Candidate, "candidate:1 1 udp 2130706431 %s", &ip)
				told[i] = append(told[i], ip)
			}
		}
		if !reflect.DeepEqual(told, c.told) {
			t.Errorf("%s: %v", name, told)
		}
	}
}

// What an older round says is not mixed into a newer one.
func TestAnOldRoundIsOver(t *testing.T) {
	h := &home{customer: &customer{words: make(chan []byte, 9)}, slot: 1, words: make(chan []byte, 9)}
	h.introduce(customersEnd, at(2, "198.51.100.1"), h.sayHome)
	h.introduce(homesEnd, at(1, "198.51.100.2"), h.sayCustomer)
	if len(h.words) != 1 || len(h.customer.words) != 0 {
		t.Error(len(h.words), len(h.customer.words))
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
	charged  map[string]uint64
	disagree int
	fails    bool
}

func (b *book) Budget(context.Context, Run) (uint64, error) { return 100, nil }
func (b *book) Charge(_ context.Context, _ Run, id string, units uint64) error {
	if b.fails {
		return errors.New("the ledger is away")
	}
	b.charged[id] = units
	return nil
}
func (b *book) Disagree(context.Context, Run, string, uint64, uint64) { b.disagree++ }

// A call is charged once, when both have signed it, whichever comes first and however often.
func TestACallIsChargedOnce(t *testing.T) {
	b := &book{charged: map[string]uint64{}}
	customerKey, homeKey := newKey(t), newKey(t)
	h := &home{
		customer: &customer{
			service: &Service{Log: slog.New(slog.NewTextHandler(io.Discard, nil))},
			cert:    customerKey.Cert(), to: To{Counter: b}, words: make(chan []byte, 99),
		},
		cert: homeKey.Cert(), words: make(chan []byte, 99),
	}
	say := func(from int, key *direct.Key, call, units uint64) {
		h.count(t.Context(), from, key.Count(customerKey.Cert(), homeKey.Cert(), direct.Statement{Call: call, Units: units}))
	}
	say(homesEnd, homeKey, 1, 5)
	say(homesEnd, homeKey, 1, 5)
	if len(b.charged) != 0 {
		t.Fatal("charged by the word of one end")
	}
	say(customersEnd, homeKey, 1, 5) // signed by the wrong one
	if len(b.charged) != 0 {
		t.Fatal("charged by a signature of another")
	}
	b.fails = true
	say(customersEnd, customerKey, 1, 5)
	b.fails = false
	say(homesEnd, homeKey, 1, 5) // on its next link it says it again
	say(customersEnd, customerKey, 2, 7)
	say(homesEnd, homeKey, 2, 7)
	if len(b.charged) != 2 || b.disagree != 0 {
		t.Fatalf("%v, %d", b.charged, b.disagree)
	}
	say(customersEnd, customerKey, 3, 1)
	say(homesEnd, homeKey, 3, 9)
	if len(b.charged) != 2 || b.disagree != 1 {
		t.Fatalf("%v, %d", b.charged, b.disagree)
	}
}

func newKey(t *testing.T) *direct.Key {
	key, err := direct.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

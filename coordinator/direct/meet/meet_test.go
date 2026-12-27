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
	"sync/atomic"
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
	const nobodys = " 127.0.0.1 ::1 169.254.169.254 0.0.0.0 224.0.0.1 some-name.local home.example"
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
		h.introduce(homesEnd, direct.Message{Kind: direct.Try, Round: 1}, func(direct.Message) {})
		for _, ip := range strings.Fields(all + nobodys) {
			h.introduce(homesEnd, at(1, ip), h.sayCustomer)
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

// The other end sends packets to the addresses that it is told: so many, and so often.
func TestHowMuchOneEndCanAskOfTheOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &home{customer: &customer{words: make(chan []byte, 99)}, slot: 1}
		told := map[string]int{}
		say := func(m direct.Message) { told[m.Kind]++ }
		flood := func(round uint32) {
			for range 100 {
				h.introduce(customersEnd, direct.Message{Kind: direct.Try, Round: round}, say)
			}
			for n := range 2000 {
				h.introduce(customersEnd, at(round, netip.AddrFrom4([4]byte{198, 51, byte(n >> 8), byte(n)}).String()), say)
			}
		}
		flood(1)
		if told[direct.Try] != direct.LooksAtOnce || told[direct.At] != direct.MostAddresses {
			t.Fatalf("at once: %v", told)
		}
		h.introduce(homesEnd, direct.Message{Kind: direct.Try, Round: 1}, say)
		h.introduce(homesEnd, at(1, "198.51.100.1"), say)
		h.introduce(homesEnd, at(2, "198.51.100.1"), say) // of a round that it has not begun
		if told[direct.Try] != direct.LooksAtOnce+1 || told[direct.At] != direct.MostAddresses+1 {
			t.Fatalf("one end takes the turn of the other: %v", told)
		}
		clear(told)
		later(direct.LookEvery)
		flood(2)
		if told[direct.Try] != 1 || told[direct.At] != direct.MostAddresses {
			t.Fatalf("later: %v", told)
		}
		for range 100 {
			if err := h.fromHome(t.Context(), direct.Message{Kind: direct.Again}); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(h.customer.words); n > direct.LooksAtOnce {
			t.Fatalf("%d times again", n)
		}
	})
}

// A number that a home has is not given to another one, also after 255 homes have come and gone.
func TestEachHomeHasItsNumber(t *testing.T) {
	c := &customer{homes: map[string]*home{"stays": {slot: 3}}}
	seen := map[byte]bool{}
	for last, n := byte(0), 0; n < 254; n++ {
		last = c.slot(last)
		if last == 0 || last == 3 || seen[last] {
			t.Fatalf("%d is given again", last)
		}
		seen[last] = true
	}
	if next := c.slot(255); next != 1 {
		t.Errorf("after the last one comes %d", next)
	}
}

// ledger is one for a test.
type ledger struct {
	mu      sync.Mutex
	charged map[string]uint64
	fails   error
}

func newLedger() *ledger { return &ledger{charged: map[string]uint64{}} }

func (b *ledger) Budget(context.Context, Run) (uint64, error) { return budget, nil }

const budget = 100

func (b *ledger) Charge(_ context.Context, _ Run, id string, units uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fails != nil {
		return b.fails
	}
	if _, ok := b.charged[id]; !ok {
		b.charged[id] = units
	}
	return nil
}

// sum is how many calls are charged, and what they cost together.
func (b *ledger) sum() (calls int, units uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, u := range b.charged {
		units += u
	}
	return len(b.charged), units
}

func (b *ledger) fail(why error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails = why
}

// later lets time pass, and all that then happens.
func later(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// two is one customer's end and one home, each with its key.
type two struct {
	t              *testing.T
	h              *home
	ledger         *ledger
	customer, home *direct.Key
}

func newTwo(t *testing.T, service *Service, l *ledger, who, provider string) *two {
	service.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &two{t: t, ledger: l, customer: newKey(t), home: newKey(t)}
	w.h = &home{
		customer: &customer{service: service, cert: w.customer.Cert(), to: To{Counter: l, Who: who}, words: make(chan []byte, 999)},
		run:      Run{ID: "run", ProviderID: provider}, words: make(chan []byte, 999),
	}
	if err := w.h.fromHome(t.Context(), direct.Message{Kind: direct.Ready, Cert: w.home.Cert()}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *two) say(from int, key *direct.Key, call, units uint64) {
	w.h.count(from, key.Count(w.customer.Cert(), w.home.Cert(), direct.Statement{Call: call, Units: units}))
}

func (w *two) both(call, customer, home uint64) {
	w.say(homesEnd, w.home, call, home)
	w.say(customersEnd, w.customer, call, customer)
}

func (w *two) is(calls int, units uint64) {
	w.t.Helper()
	synctest.Wait()
	if c, u := w.ledger.sum(); c != calls || u != units {
		w.t.Fatalf("%d calls for %d units are charged, not %d for %d", c, u, calls, units)
	}
}

// heard is how many words of a kind the home has got.
func (w *two) heard(kind string) (n int) {
	for len(w.h.words) > 0 {
		if m, err := direct.Read(<-w.h.words); err != nil {
			w.t.Fatal(err)
		} else if m.Kind == kind {
			n++
		}
	}
	return n
}

// A call is charged once, when both have signed it, whichever comes first and however often.
func TestACallIsChargedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTwo(t, &Service{}, newLedger(), "a", "p")
		w.say(homesEnd, w.home, 1, 5)
		w.say(homesEnd, w.home, 1, 5)
		w.say(customersEnd, w.home, 1, 5) // signed by the wrong one
		w.is(0, 0)
		w.ledger.fail(errors.New("the ledger is away"))
		w.say(customersEnd, w.customer, 1, 5)
		w.say(customersEnd, w.customer, 2, 7)
		w.say(homesEnd, w.home, 2, 7)
		w.is(0, 0)
		w.ledger.fail(nil)
		later(again + time.Second)
		w.is(2, 12)
		w.both(1, 5, 5)
		w.both(2, 7, 7)
		later(2 * waitFor)
		w.is(2, 12)
	})
}

// A home alone cannot charge anybody: neither for calls that nobody made, nor more than the customer has seen, nor
// more than one connection may have open.
func TestAHomeAloneChargesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTwo(t, &Service{}, newLedger(), "a", "p")
		for call := range uint64(1000) {
			w.say(homesEnd, w.home, call+1, 1_000_000)
		}
		later(2 * waitFor)
		w.is(0, 0)
		w.both(2001, 3, 1_000_000)
		w.is(1, 3)
		w.both(2002, 1_000_000, 1_000_000)
		w.is(2, 3+budget)
	})
}

// What the two did not agree on is not charged later because one of them says it again.
func TestACallThatWasDisputedIsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := &Service{}
		w := newTwo(t, service, newLedger(), "a", "p")
		w.both(1, 2, 9)
		w.say(homesEnd, w.home, 2, 9) // the customer says nothing
		later(waitFor + time.Second)
		for range 10 {
			w.say(homesEnd, w.home, 1, 9)
			w.say(homesEnd, w.home, 2, 9)
			w.say(customersEnd, w.customer, 1, 9) // the first word counts
			later(waitFor + time.Second)
		}
		w.is(1, 2)
		if o := service.trust.with["ca"]["p"]; o == nil || o.calls != 2 {
			t.Errorf("two calls were seen differently: %+v", o)
		}
		// The link was away for long. Both have signed it, so it is charged.
		w.say(customersEnd, w.customer, 2, 9)
		w.is(2, 11)
	})
}

// Who signs little for calls that are still to come pays that little once, and is not served on: the home hears a word
// only when we have taken it, and compares it.
func TestToSignEarlyDoesNotPay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := &Service{}
		w := newTwo(t, service, newLedger(), "a", "p")
		for call := range uint64(1000) {
			w.say(customersEnd, w.customer, call+1, 1)
		}
		if n := w.heard(direct.Count); n != mostWaiting {
			t.Fatalf("%d words were passed on", n)
		}
		for call := range uint64(oddCalls) {
			if !service.trust.has("a", "p") {
				t.Fatalf("apart after %d calls", call)
			}
			w.say(homesEnd, w.home, call+1, 9)
		}
		w.is(oddCalls, oddCalls)
		if service.trust.has("a", "p") {
			t.Error("they go on")
		}
	})
}

// Who takes answers and does not sign them gets no new connection with another certificate, however often it comes. The
// old one may come back, and with its words the way is free again.
func TestWhoOwesBeginsNoNewConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := &Service{}
		w := newTwo(t, service, newLedger(), "a", "p")
		again := func(tool, its *direct.Key) error {
			c := &customer{service: service, cert: tool.Cert(), to: w.h.customer.to, words: make(chan []byte, 9)}
			h := &home{customer: c, run: w.h.run, words: make(chan []byte, 9)}
			return h.fromHome(t.Context(), direct.Message{Kind: direct.Ready, Cert: its.Cert()})
		}
		for call := range uint64(oddCalls) {
			if err := again(newKey(t), newKey(t)); err != nil {
				t.Fatalf("after %d: %v", call, err)
			}
			w.say(homesEnd, w.home, call+1, 9)
			w.say(homesEnd, w.home, call+1, 9)
		}
		if err := again(newKey(t), newKey(t)); !errors.Is(err, errUnpaid) {
			t.Errorf("a new one with %d calls that are not signed: %v", oddCalls, err)
		}
		if err := again(w.customer, w.home); err != nil {
			t.Errorf("the old one: %v", err)
		}
		newTwo(t, service, newLedger(), "b", "p") // nobody else has to do with it
		w.say(customersEnd, w.customer, 1, 9)
		if err := again(newKey(t), newKey(t)); err != nil {
			t.Errorf("after a word: %v", err)
		}
		later(waitFor + time.Second)
		if n := service.trust.owes("a", "p", 0); n != 0 || len(service.trust.owed) != 0 {
			t.Errorf("%d wait for ever", n)
		}
	})
}

// One connection cannot fill the memory of all others.
func TestABookHasAnEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := &Service{}
		w, other := newTwo(t, service, newLedger(), "a", "p"), newTwo(t, service, newLedger(), "b", "q")
		for call := range uint64(3000) {
			w.say(homesEnd, w.home, 10_000+call, 1)
			w.both(call+1, 1, 1)
		}
		w.h.mu.Lock()
		k := w.h.counted
		w.h.mu.Unlock()
		if n := len(k.calls); n > callsKept+2*mostWaiting+1 || len(k.order) != n {
			t.Errorf("%d calls are kept, %d in order", n, len(k.order))
		}
		other.both(1, 5, 5)
		other.is(1, 5)
	})
}

// A customer without credit gets nothing more on this connection.
func TestWithoutCredit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTwo(t, &Service{}, newLedger(), "a", "p")
		w.ledger.fail(ErrNoCredit)
		w.both(1, 5, 5)
		synctest.Wait()
		if n := w.heard(direct.Budget); n != 2 { // the first one, and then none
			t.Errorf("%d budgets", n)
		}
		w.ledger.fail(nil)
		later(time.Hour)
		w.is(0, 0)
	})
}

// To count differently does not pay: these two do not meet again, and who does it with three meets nobody.
func TestWhoCountsDifferently(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service := &Service{}
		for n, provider := range []string{"p1", "p2", "p3"} {
			if !service.trust.has("liar", "p9") || !service.trust.has("liar", provider) {
				t.Fatalf("out after %d", n)
			}
			w := newTwo(t, service, newLedger(), "liar", provider)
			for call := range uint64(oddCalls) {
				w.both(call+1, 1, 9)
			}
			w.is(oddCalls, oddCalls)
			if service.trust.has("liar", provider) {
				t.Fatal("they meet again")
			}
		}
		if service.trust.has("liar", "p9") {
			t.Error("the liar goes on")
		}
		if !service.trust.has("honest", "p1") {
			t.Error("a home is out because of one customer")
		}
		later(oddFor + time.Second)
		if !service.trust.has("liar", "p1") || len(service.trust.with) != 2 {
			t.Error("it is never forgotten")
		}
	})
}

// pipes is what the homes of a test hear, by run.
type pipes struct {
	mu    sync.Mutex
	said  map[string][]string
	ready int // how often a home says it; 0 is once
}

func (p *pipes) open(_ context.Context, run Run, up io.Reader) (io.ReadCloser, error) {
	from, to := io.Pipe()
	go func() {
		for range max(1, p.ready) {
			_, _ = to.Write(direct.AppendRecord(nil, direct.RecordText, direct.Message{Kind: direct.Ready, Cert: []byte("cert")}.Write()))
		}
		for buf := make([]byte, direct.MaxBinary); ; {
			_, record, err := direct.ReadRecord(up, buf)
			if err != nil {
				_ = to.Close()
				return
			}
			m, _ := direct.Read(record)
			p.mu.Lock()
			p.said[run.ID] = append(p.said[run.ID], m.Kind)
			p.mu.Unlock()
		}
	}()
	return from, nil
}

func (p *pipes) last(run string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if all := p.said[run]; len(all) > 0 {
		return all[len(all)-1]
	}
	return ""
}

// Who may not come here any more is told to every home, for a direct connection does not need us. So is a copy that
// is not the customer's any more, and a home with which the count was different. A link that breaks tells nobody.
func TestADirectWayCanBeTakenBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &pipes{said: map[string][]string{}}
		service := &Service{Open: p.open, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		var mu sync.Mutex
		runs, refused := []Run{{ID: "one", ProviderID: "p1"}, {ID: "two", ProviderID: "p2"}, {ID: "three", ProviderID: "p3"}}, error(nil)
		c := &customer{
			service: service, homes: map[string]*home{}, words: make(chan []byte, 999), packets: direct.NewWaiting(),
			to: To{Who: "a", Counter: newLedger(), Runs: func(context.Context) ([]Run, error) {
				mu.Lock()
				defer mu.Unlock()
				return runs, refused
			}},
		}
		ctx, stop := context.WithCancel(t.Context())
		over := make(chan error, 1)
		go func() { over <- c.look(ctx) }()
		later(time.Second)
		is := func(run, want string) {
			t.Helper()
			if got := p.last(run); got != want {
				t.Errorf("the last word to %s: %q, not %q", run, got, want)
			}
		}
		is("one", direct.Budget)
		mu.Lock()
		runs = runs[1:]
		mu.Unlock()
		for range oddCalls {
			service.trust.odd("a", "p2")
		}
		later(lookEvery + time.Second)
		is("one", direct.Finish)
		is("two", direct.Finish)
		is("three", direct.Budget)
		mu.Lock()
		refused = ErrRefused
		mu.Unlock()
		later(lookEvery + endWithin + time.Second)
		is("three", direct.Finish)
		if err := <-over; !errors.Is(err, ErrRefused) {
			t.Error(err)
		}
		stop()

		mu.Lock()
		refused = nil
		mu.Unlock()
		c.homes = map[string]*home{}
		ctx, stop = context.WithCancel(t.Context())
		go func() { over <- c.look(ctx) }()
		later(time.Second)
		stop()
		<-over
		is("three", direct.Budget)
	})
}

// holds counts what is asked to be held.
type holds struct {
	mu   sync.Mutex
	open int
	all  int
	no   error
}

func (h *holds) Budget(ctx context.Context, _ Run) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.all++; h.no != nil {
		return 0, h.no
	}
	h.open++
	context.AfterFunc(ctx, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.open--
	})
	return budget, nil
}

func (h *holds) Charge(context.Context, Run, string, uint64) error { return nil }

func (h *holds) now() (open, all int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.open, h.all
}

// A home that says again and again that it is ready has no more held for it, and one for which nobody pays is not
// asked all the time.
func TestAHomeIsReadyOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		look := func(p *pipes, h *holds) func() {
			c := &customer{
				service: &Service{Open: p.open, Log: slog.New(slog.DiscardHandler)}, homes: map[string]*home{},
				words: make(chan []byte, 999), packets: direct.NewWaiting(),
				to: To{Who: "a", Counter: h, Runs: func(context.Context) ([]Run, error) { return []Run{{ID: "one", ProviderID: "p"}}, nil }},
			}
			ctx, stop := context.WithCancel(t.Context())
			over := make(chan struct{})
			go func() { _ = c.look(ctx); close(over) }()
			return func() { stop(); <-over; synctest.Wait() }
		}
		many := &holds{}
		stop := look(&pipes{said: map[string][]string{}, ready: 100}, many)
		later(time.Second)
		if open, all := many.now(); open > 1 || all != 1 {
			t.Errorf("%d are open and %d were asked for", open, all)
		}
		stop()
		unpaid := &holds{no: ErrNoCredit}
		stop = look(&pipes{said: map[string][]string{}}, unpaid)
		later(5*time.Minute + time.Second)
		if _, all := unpaid.now(); all != 11 {
			t.Errorf("without credit it was asked for %d times in five minutes", all)
		}
		stop()
	})
}

func newKey(t *testing.T) *direct.Key {
	key, err := direct.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// Who can only use a direct way leaves a home alone that stays hidden, and everybody else is told that it does.
func TestAHomeThatStaysHidden(t *testing.T) {
	for _, onlyDirect := range []bool{false, true} {
		w := newTwo(t, &Service{}, newLedger(), "who", "provider")
		w.h.customer.to.Direct, w.h.slot = onlyDirect, 1
		for len(w.h.customer.words) > 0 {
			<-w.h.customer.words
		}
		err := w.h.fromHome(t.Context(), direct.Message{Kind: direct.Ready, Cert: w.home.Cert(), Hidden: true})
		if onlyDirect {
			if !errors.Is(err, ErrNotThere) || len(w.h.customer.words) != 0 {
				t.Errorf("%v, %d words", err, len(w.h.customer.words))
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if m, err := direct.Read(<-w.h.customer.words); err != nil || m.Kind != direct.Home || !m.Hidden {
			t.Errorf("%+v, %v", m, err)
		}
	}
}

// When nobody can say any more whether a customer may come, every home ends the connection as after a refusal, but the
// customer may come again. An answer that hangs is given up and asked for anew, so it does not hold up that decision.
func TestNobodyCanSayWhetherACustomerMayCome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &pipes{said: map[string][]string{}}
		service := &Service{Open: p.open, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		var asked, hangs atomic.Int32
		c := &customer{
			service: service, homes: map[string]*home{}, words: make(chan []byte, 999), packets: direct.NewWaiting(),
			to: To{Who: "a", Counter: newLedger(), Runs: func(ctx context.Context) ([]Run, error) {
				asked.Add(1)
				switch hangs.Load() {
				case 1:
					<-ctx.Done()
					return nil, ctx.Err()
				case 2:
					return nil, errors.Join(ErrUnsure, errors.New("no answer"))
				}
				return []Run{{ID: "one", ProviderID: "p1"}, {ID: "two", ProviderID: "p2"}}, nil
			}},
		}
		over := make(chan error, 1)
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go func() { over <- c.look(ctx) }()
		later(time.Second)
		asked.Store(0)
		hangs.Store(1)
		later(3 * (lookEvery + askWithin))
		if n := asked.Load(); n < 3 {
			t.Fatalf("asked %d times: one that hangs holds up the others", n)
		}
		for _, run := range []string{"one", "two"} {
			if got := p.last(run); got != direct.Budget {
				t.Errorf("%s has heard %q before anybody has decided", run, got)
			}
		}
		hangs.Store(2)
		later(lookEvery + askWithin + endWithin + time.Second)
		for _, run := range []string{"one", "two"} {
			if got := p.last(run); got != direct.Finish {
				t.Errorf("the last word to %s: %q", run, got)
			}
		}
		select {
		case err := <-over:
			if !errors.Is(err, ErrUnsure) || whyNot(err) == direct.ByeRefused {
				t.Errorf("%v: %s", err, whyNot(err))
			}
		default:
			t.Fatal("it goes on")
		}
	})
}

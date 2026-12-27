package directly

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iogrid/iogrid/coordinator/direct/meet"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

// ledger does what that of billing-svc does with a call (docs/contracts/programs-v1.md, section 7).
type ledger struct {
	mu     sync.Mutex
	credit int // units that can be spent
	begun  map[string]ai.Charge
	used   map[string]int
	free   bool
	refuse error
	deaf   int // so many ends are not heard
}

func newLedger(units int) *ledger {
	return &ledger{credit: units, begun: map[string]ai.Charge{}, used: map[string]int{}}
}

func (l *ledger) Begin(_ context.Context, c ai.Charge) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.free || l.refuse != nil {
		return l.free, l.refuse
	}
	if had, ok := l.begun[c.Call]; ok {
		if had != c {
			return false, &credit.Refusal{Code: credit.OtherContent}
		}
		return false, nil
	}
	if l.credit < c.Units {
		if l.credit+l.heldLocked() < c.Units {
			return false, &credit.Refusal{Code: credit.Insufficient, Needed: credit.Amount(c.Units) * ai.UnitPrice, Available: credit.Amount(l.credit) * ai.UnitPrice}
		}
		return false, &credit.Refusal{Code: credit.TryLater, Reason: "credit"}
	}
	l.credit -= c.Units
	l.begun[c.Call] = c
	return false, nil
}

func (l *ledger) End(_ context.Context, call, workspace string, units int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.deaf > 0 {
		l.deaf--
		return errors.New("no answer")
	}
	c, ok := l.begun[call]
	if !ok || c.Workspace != workspace {
		return &credit.Refusal{Code: "unknown_call"}
	}
	if _, ended := l.used[call]; !ended {
		l.used[call] = min(units, c.Units)
		l.credit += c.Units - l.used[call]
	}
	return nil
}

func (l *ledger) change(f func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f()
}

func (l *ledger) call(id string) (all int, c ai.Charge) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.begun), l.begun[id]
}

func (l *ledger) heldLocked() (n int) {
	for id, c := range l.begun {
		if _, ended := l.used[id]; !ended {
			n += c.Units
		}
	}
	return n
}

func (l *ledger) is(t *testing.T, when string, held, charged int) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	sum := 0
	for _, units := range l.used {
		sum += units
	}
	if got := l.heldLocked(); got != held || sum != charged {
		t.Errorf("%s: %d units are held and %d charged, want %d and %d", when, got, sum, held, charged)
	}
}

var (
	aRun     = meet.Run{ID: strings.Repeat("1", 32), ProviderID: "a-computer"}
	customer = auth.Identity{WorkspaceID: "a-workspace", UserID: "u", KeyName: "ci"}
)

func newCounter(l *ledger) *counter {
	c := &counter{ledger: l, who: customer, log: slog.New(slog.DiscardHandler)}
	c.owners.Store(aRun.ID, "the-owner")
	return c
}

func callNumber(n int) string { return strings.Repeat("0", 31) + string(rune('0'+n)) }

// What may be open on a connection is held as long as there is one, and nothing of it is charged.
func TestWhatIsOpenIsHeld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLedger(1000)
		c := newCounter(l)
		ctx, end := context.WithCancel(t.Context())
		if units, err := c.Budget(ctx, aRun); units != openUnits || err != nil {
			t.Fatal(units, err)
		}
		l.is(t, "a connection is there", openUnits, 0)
		first, _ := l.call("")
		time.Sleep(3*holdFor + time.Second)
		synctest.Wait()
		l.is(t, "an hour later", openUnits, 0)
		if all, _ := l.call(""); all != first+3 {
			t.Errorf("it was held %d times: the ledger gives it back after half an hour", all)
		}
		if err := c.Charge(ctx, aRun, callNumber(1), 7); err != nil {
			t.Fatal(err)
		}
		l.is(t, "after a call", openUnits, 7)
		if _, had := l.call(callNumber(1)); had.Owner != "the-owner" || had.Key != "ci" || had.OrderedBy != "u" || had.Provider != aRun.ProviderID {
			t.Errorf("%+v", had)
		}
		l.change(func() { l.deaf = 3 })
		end()
		time.Sleep(4 * inTurn)
		synctest.Wait()
		l.is(t, "the connection is over", 0, 7)
	})
}

// The same call is charged once, whoever says it, with the units of the first time.
func TestTheSameCallOnce(t *testing.T) {
	l := newLedger(1000)
	for _, units := range []uint64{7, 7, 9} {
		if err := newCounter(l).Charge(t.Context(), aRun, callNumber(1), units); err != nil {
			t.Fatal(err)
		}
	}
	l.is(t, "one call", 0, 7)
}

// Who has little credit gets a connection for that much, and a call is paid from what is held for it.
func TestLittleCredit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLedger(30)
		c := newCounter(l)
		ctx, end := context.WithCancel(t.Context())
		if units, err := c.Budget(ctx, aRun); units != 30 || err != nil {
			t.Fatal(units, err)
		}
		l.is(t, "all is held", 30, 0)
		if err := c.Charge(ctx, aRun, callNumber(1), 20); err != nil {
			t.Fatal(err)
		}
		l.is(t, "the rest is held", 10, 20)
		if err := c.Charge(ctx, aRun, callNumber(2), 20); !errors.Is(err, meet.ErrNoCredit) {
			t.Fatalf("a call that nobody can pay: %v", err)
		}
		l.is(t, "nothing more is charged", 10, 20)
		end()
		synctest.Wait()
		l.is(t, "it is over", 0, 20)
		l.change(func() { l.credit = 0 })
		if _, err := c.Budget(t.Context(), aRun); !errors.Is(err, meet.ErrNoCredit) {
			t.Errorf("without credit: %v", err)
		}
	})
}

// Two connections of one customer hold what there is. The one that charges first takes from its own hold.
func TestTwoConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLedger(120)
		c := newCounter(l)
		ctx, end := context.WithCancel(t.Context())
		if units, err := c.Budget(ctx, aRun); units != openUnits || err != nil {
			t.Fatal(units, err)
		}
		other := meet.Run{ID: strings.Repeat("2", 32), ProviderID: "another"}
		if units, err := c.Budget(ctx, other); units != 12 || err != nil {
			t.Fatal(units, err)
		}
		l.is(t, "both hold", 112, 0)
		third := meet.Run{ID: strings.Repeat("3", 32), ProviderID: "a-third"}
		l.change(func() { l.credit = 0 })
		if _, err := c.Budget(ctx, third); err == nil || errors.Is(err, meet.ErrNoCredit) {
			t.Errorf("credit that is only held was taken for none: %v", err)
		}
		l.change(func() { l.credit = 8 })
		if err := c.Charge(ctx, aRun, callNumber(1), 90); err != nil {
			t.Fatal(err)
		}
		end()
		synctest.Wait()
		l.is(t, "it is over", 0, 90)
	})
}

func TestOnTheOwnComputerItIsFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLedger(0)
		l.free = true
		c := newCounter(l)
		ctx, end := context.WithCancel(t.Context())
		if units, err := c.Budget(ctx, aRun); units != openUnits || err != nil {
			t.Fatal(units, err)
		}
		if err := c.Charge(ctx, aRun, callNumber(1), 7); err != nil {
			t.Fatal(err)
		}
		time.Sleep(holdFor + time.Second)
		end()
		synctest.Wait()
		if all, _ := l.call(""); all != 0 {
			t.Error("something was written down")
		}
	})
}

// What is final ends the connection, and what is not is asked again by meet.
func TestWhatIsFinal(t *testing.T) {
	for code, isFinal := range map[string]bool{credit.Insufficient: true, credit.Frozen: true, credit.KeyRevoked: true, credit.TryLater: false} {
		l := newLedger(0)
		l.refuse = &credit.Refusal{Code: code}
		_, budget := newCounter(l).Budget(t.Context(), aRun)
		charge := newCounter(l).Charge(t.Context(), aRun, callNumber(1), 1)
		if errors.Is(budget, meet.ErrNoCredit) != isFinal || errors.Is(charge, meet.ErrNoCredit) != isFinal || budget == nil || charge == nil {
			t.Errorf("%s: %v, %v", code, budget, charge)
		}
	}
	l := newLedger(0)
	l.refuse = errors.New("no answer")
	if err := newCounter(l).Charge(t.Context(), aRun, callNumber(1), 1); err == nil || errors.Is(err, meet.ErrNoCredit) {
		t.Errorf("a ledger without an answer: %v", err)
	}
}

//go:build integration

package ledger

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A phone runs on tokens that were bought, and Ping gives their money back meanwhile. The
// phone gets no further slice, and what it holds already stays held.
func TestTheTokensOfAPhoneGoBack(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1)
	top := l.ordered(t, ws, 10)
	m := receipt(top)
	l.took(t, copyAt(top, 1, m))
	l.has(t, ws, 1+10*unitMinutes, 0)

	b := l.phone(t, ws)
	l.extend(t, b, ws, 1, 20, 20)
	back(10)(&m)
	l.took(t, copyAt(top, 2, m))
	l.has(t, ws, 1-20, 20)
	_, err := l.Extend(t.Context(), b, ws, 2, 30, nil)
	refused(t, err, InsufficientCredit, "")
	l.has(t, ws, 1-20, 20)

	if _, err := l.Close(t.Context(), b, ws, ran(15*time.Minute, uuid.New())); err != nil {
		t.Fatal(err)
	}
	l.has(t, ws, 1-15, 0)
	balance, err := l.Balance(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, one := range balance.Lines {
		sum += one.Amount
	}
	if one := balance.Lines[0]; sum != balance.Available || one.Kind != "close" || one.Amount != -15*minutePrice || one.Minutes != 15 || !one.Phone {
		t.Errorf("the lines are %+v", balance.Lines)
	}

	// Its minutes given back are those of a phone as well.
	if _, err := l.Refund(t.Context(), b, who, "a test"); err != nil {
		t.Fatal(err)
	}
	if balance, err = l.Balance(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
	if one := balance.Lines[0]; one.Kind != "refund" || one.Amount != 15*minutePrice || one.Minutes != 0 || !one.Phone {
		t.Errorf("the line of the refund is %+v", one)
	}
}

func TestTheBalanceOfACustomer(t *testing.T) {
	l := fresh(t, wide)
	read := func(ws uuid.UUID) Balance {
		t.Helper()
		b, err := l.Balance(t.Context(), ws)
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for _, one := range b.Lines {
			sum += one.Amount
		}
		if sum != b.Available+b.Reserved {
			t.Errorf("the lines make %d, and there is %d and %d", sum, b.Available, b.Reserved)
		}
		return b
	}
	is := func(b Balance, available, reserved int64, low bool, lines ...string) {
		t.Helper()
		if b.Available != available*minutePrice || b.Reserved != reserved*minutePrice || b.Price != minutePrice || b.Low != low {
			t.Errorf("%+v, want %d and %d, low: %t", b, available, reserved, low)
		}
		var got []string
		for _, one := range b.Lines {
			text := one.Kind + " " + strconv.FormatInt(one.Amount/minutePrice, 10) + " " + strconv.Itoa(one.Minutes)
			if one.Test {
				text += " test"
			}
			if one.Phone {
				text += " phone"
			}
			got = append(got, text)
		}
		if !slices.Equal(got, lines) {
			t.Errorf("the lines are %q, want %q", got, lines)
		}
	}

	is(read(uuid.New()), 0, 0, true)

	// Other workspaces stand beside it all the time.
	l.reserved(t, l.funded(t, 500), 70)
	ws := l.funded(t, 100)
	is(read(ws), 100, 0, false, "grant 100 0")

	// What runs is held, and no line yet. Then the line says what it used.
	first := l.reserved(t, ws, 60)
	is(read(ws), 40, 60, true, "grant 100 0")
	if _, err := l.Close(t.Context(), first, ws, ran(8*time.Minute, uuid.New())); err != nil {
		t.Fatal(err)
	}
	is(read(ws), 92, 0, false, "close -8 8", "grant 100 0")

	// One that used nothing leaves no line.
	idle := l.reserved(t, ws, 60)
	if _, err := l.Close(t.Context(), idle, ws, nil); err != nil {
		t.Fatal(err)
	}
	is(read(ws), 92, 0, false, "close -8 8", "grant 100 0")

	// Bought tokens, once for real and once as a test.
	top := l.ordered(t, ws, 12)
	l.took(t, copyAt(top, 1, receipt(top)))
	trial := l.ordered(t, ws, 10)
	l.took(t, copyAt(trial, 1, receipt(trial, func(m *Money) { m.Simulated = true })))
	is(read(ws), 92+22*unitMinutes, 0, false, "topup "+strconv.Itoa(10*unitMinutes)+" 0 test",
		"topup "+strconv.Itoa(12*unitMinutes)+" 0", "close -8 8", "grant 100 0")

	if err := l.Freeze(t.Context(), ws, true, who, "a test"); err != nil {
		t.Fatal(err)
	}
	if b := read(ws); !b.Frozen || len(b.Lines) != 4 {
		t.Errorf("a frozen one: %+v", b)
	}

	// Without a price nothing says how far it goes, and it is no fault.
	if _, err := l.pool.Exec(t.Context(), `DELETE FROM price WHERE item = 'ios_build_minute'`); err != nil {
		t.Fatal(err)
	}
	if b := read(ws); b.Low || b.Price != 0 || b.Available == 0 {
		t.Errorf("without a price: %+v", b)
	}
}

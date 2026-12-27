//go:build integration

package ledger

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/programprice"
)

const milli = Grid / 1000 // a thousandth of a GRID

func (l *Ledger) program(ws uuid.UUID, minutes int, size programprice.Size) Order {
	o := order(ws, minutes)
	o.Program, o.Renewable = &size, size.Stays
	return o
}

// thousandths checks the balance in thousandths of a GRID.
func (l *Ledger) thousandths(t *testing.T, ws uuid.UUID, available, reserved int64) {
	t.Helper()
	a, err := l.Account(t.Context(), ws)
	if err != nil {
		t.Fatal(err)
	}
	if a.Available != available*milli || a.Reserved != reserved*milli {
		t.Errorf("there is %d and %d, want %d and %d", a.Available, a.Reserved, available*milli, reserved*milli)
	}
}

func (l *Ledger) earnedBy(t *testing.T, owner uuid.UUID) int64 {
	t.Helper()
	e, err := l.EarningsOf(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	return e.Earned.Amount
}

// A program that ends holds the whole of its time, and gets back what it did not use.
func TestAProgramThatEnds(t *testing.T) {
	l := fresh(t, wide)
	ws, mac, owner, customer := l.funded(t, 4), uuid.New(), uuid.New(), uuid.New() // 2 GRID
	o := l.program(ws, 30, programprice.Size{CPUs: 2, MemoryMiB: 4096})
	h, err := l.Reserve(t.Context(), o)
	if err != nil || h.Kind != Program || h.Price != 40*milli || h.Renewable() {
		t.Fatalf("%+v, %v", h, err)
	}
	l.thousandths(t, ws, 800, 1200)
	if _, err := l.Reserve(t.Context(), o); err != nil {
		t.Errorf("the same order again: %v", err)
	}
	asBuild := o
	asBuild.Program = nil
	_, err = l.Reserve(t.Context(), asBuild)
	refused(t, err, OtherContent, "")

	run := ranFor(6*time.Minute+time.Second, mac, owner, customer)
	for range 2 {
		if h, err := l.Close(t.Context(), o.BuildID, ws, run); err != nil || h.ChargedMinutes != 7 || h.Charged() != 280*milli {
			t.Errorf("closed: %+v, %v", h, err)
		}
	}
	l.thousandths(t, ws, 2000-280, 0)
	if got := l.earnedBy(t, owner); got != 280*milli*85/100 {
		t.Errorf("the owner has earned %d", got)
	}
	l.adds(t, o.BuildID, 7, 1)

	// It says what it was, to its customer and to the owner of the computer.
	b, err := l.Balance(t.Context(), ws)
	if err != nil || !b.Lines[0].Program || b.Lines[0].Phone || b.Lines[0].Minutes != 7 || b.Lines[0].Amount != -280*milli {
		t.Errorf("the lines are %+v, %v", b.Lines, err)
	}
	e, err := l.EarningBuilds(t.Context(), owner, Which{Limit: 10})
	if err != nil || len(e) != 1 || !e[0].Program || e[0].Phone || e[0].Running {
		t.Errorf("the earnings are %+v, %v", e, err)
	}

	// On his own computer, and when it never was ready, it costs nothing.
	free := l.program(ws, 30, programprice.Size{CPUs: 2, MemoryMiB: 4096})
	if _, err := l.Reserve(t.Context(), free); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Close(t.Context(), free.BuildID, ws, nil); err != nil {
		t.Fatal(err)
	}
	l.thousandths(t, ws, 2000-280, 0)

	if _, err := l.Refund(t.Context(), o.BuildID, who, "a test"); err != nil {
		t.Fatal(err)
	}
	l.thousandths(t, ws, 2000, 0)
	if got := l.earnedBy(t, owner); got != 0 {
		t.Errorf("after the refund the owner still has %d", got)
	}
}

// One that stays pays slice by slice, to the last digit, until there is nothing left.
func TestAProgramThatStays(t *testing.T) {
	l := fresh(t, wide)
	ws, mac, owner, customer := l.funded(t, 1), uuid.New(), uuid.New(), uuid.New() // half a GRID
	o := l.program(ws, 10, programprice.Size{CPUs: 1, MemoryMiB: 2048, CardMemoryMiB: 4096, Stays: true})
	if h, err := l.Reserve(t.Context(), o); err != nil || h.Price != 30*milli || !h.Renewable() {
		t.Fatalf("%+v, %v", h, err)
	}
	l.thousandths(t, ws, 200, 300)
	used := func(minutes int) *Use {
		return &Use{Minutes: minutes, ProviderID: mac, OwnerID: owner, OrderedBy: customer}
	}
	// 200 of the 300 that the next ten minutes cost: it gets six.
	h, err := l.Extend(t.Context(), o.BuildID, ws, 1, 20, used(5))
	if err != nil || h.ReservedMinutes != 16 || h.EarnedMinutes != 5 {
		t.Fatalf("the first slice: %+v, %v", h, err)
	}
	l.thousandths(t, ws, 20, 480)
	if got := l.earnedBy(t, owner); got != 150*milli*85/100 {
		t.Errorf("while it runs the owner has earned %d", got)
	}
	usedNow := func(want int64) {
		t.Helper()
		if a, err := l.Account(t.Context(), ws); err != nil || a.ProgramsUsed != want {
			t.Errorf("the account says %d are used, %v, want %d", a.ProgramsUsed, err, want)
		}
	}
	usedNow(150 * milli)
	_, err = l.Extend(t.Context(), o.BuildID, ws, 2, 26, used(15))
	refused(t, err, InsufficientCredit, "")
	if h, err := l.Close(t.Context(), o.BuildID, ws, ranFor(16*time.Minute+5*time.Second, mac, owner, customer)); err != nil || h.ChargedMinutes != 16 {
		t.Errorf("closed: %+v, %v", h, err)
	}
	l.thousandths(t, ws, 20, 0)
	usedNow(0) // it is off the account now
	if got := l.earnedBy(t, owner); got != 480*milli*85/100 {
		t.Errorf("at the end the owner has earned %d", got)
	}
	l.adds(t, o.BuildID, 16, 2)
}

// Open programs do not stand in the way of a build or a phone, nor the other way round.
func TestAProgramIsNoOpenBuild(t *testing.T) {
	limits := wide
	limits.MinutesPerDay, limits.OpenBuilds, limits.WorkspaceOpenBuilds, limits.BuildsPerHour = 60, 1, 1, 2
	limits.OpenPrograms, limits.ProgramsPerHour = 2, 4
	l := fresh(t, limits)
	ws := l.funded(t, 1000)
	small := programprice.Size{CPUs: 1, MemoryMiB: 2048, Stays: true}
	ends := programprice.Size{CPUs: 1, MemoryMiB: 2048}
	take := func(o Order, code, reason string) string {
		t.Helper()
		_, err := l.Reserve(t.Context(), o)
		refused(t, err, code, reason)
		return o.BuildID
	}
	first := take(l.program(ws, 10, small), "", "")
	take(l.program(ws, 360, ends), "", "") // longer than the minutes of a day for builds
	take(order(ws, 60), "", "")            // the one build, and all minutes of its day
	other := l.program(ws, 10, small)
	other.APIKey = "another key"
	take(other, TryAgainLater, "open_programs")
	take(order(ws, 10), TryAgainLater, "open_builds")
	if _, err := l.Close(t.Context(), first, ws, nil); err != nil {
		t.Fatal(err)
	}
	next := take(l.program(ws, 10, small), "", "")
	if _, err := l.Close(t.Context(), next, ws, nil); err != nil {
		t.Fatal(err)
	}
	// Three in this hour, and what was refused is none of them.
	next = take(l.program(ws, 10, small), "", "")
	if _, err := l.Close(t.Context(), next, ws, nil); err != nil {
		t.Fatal(err)
	}
	take(l.program(ws, 10, small), TryAgainLater, "programs_per_hour")
	if err := l.Freeze(t.Context(), ws, true, who, "a test"); err != nil {
		t.Fatal(err)
	}
	take(l.program(ws, 10, small), AccountFrozen, "")
}

// What was open before 0024 is a build, and its end is as before.
func TestAHoldFromBeforeThePrograms(t *testing.T) {
	l := migrated(t, wide, upTo(t, "0024"))
	ws, b := uuid.New(), build()
	l.around(t, `INSERT INTO credit_account (workspace_id, available, reserved) VALUES ($1, 0, $2)`, ws, 10*minutePrice)
	l.around(t, `INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, why, created_at)
		VALUES ($1, 'grant', gen_random_uuid(), $3, 0, 'a test', 'a test', now()), ($1, 'reserve', $2, -$3::bigint, $3, 'a test', '', now())`, ws, b, 10*minutePrice)
	l.around(t, `INSERT INTO credit_hold (build_id, workspace_id, api_key, price, reserved_minutes, first_minutes) VALUES ($1, $2, 'ci', $3, 10, 10)`,
		b, ws, minutePrice)
	migrate(t, store.Migrations)
	l.pool.Reset()
	h, err := l.Close(t.Context(), b, ws, ranFor(4*time.Minute, uuid.New(), uuid.New(), uuid.New()))
	if err != nil || h.Kind != Build || h.ChargedMinutes != 4 {
		t.Errorf("%+v, %v", h, err)
	}
	l.has(t, ws, 6, 0)
	if b, err := l.Balance(t.Context(), ws); err != nil || !b.Lines[0].Phone || b.Lines[0].Program {
		t.Errorf("the lines are %+v, %v", b.Lines, err)
	}
}

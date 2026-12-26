//go:build integration

package ledger

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
)

// phone reserves the first ten minutes of a build without a time limit.
func (l *Ledger) phone(t *testing.T, ws uuid.UUID) string {
	t.Helper()
	o := order(ws, 10)
	o.Renewable = true
	if _, err := l.Reserve(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	return o.BuildID
}

// extend asks for a slice and wants a hold of so many minutes.
func (l *Ledger) extend(t *testing.T, b string, ws uuid.UUID, slice, minutes, want int) {
	t.Helper()
	h, err := l.Extend(t.Context(), b, ws, slice, minutes, nil)
	if err != nil || h.ReservedMinutes != want {
		t.Errorf("slice %d: a hold of %d minutes, %v, want %d", slice, h.ReservedMinutes, err, want)
	}
}

func TestAPhoneTakesOneSliceAfterTheOther(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	b := l.phone(t, ws)
	l.has(t, ws, 90, 10)
	l.extend(t, b, ws, 1, 20, 20)
	l.extend(t, b, ws, 1, 20, 20) // the answer was lost
	l.extend(t, b, ws, 1, 90, 20) // a late call with other minutes
	l.has(t, ws, 80, 20)
	l.extend(t, b, ws, 2, 30, 30)
	l.extend(t, b, ws, 1, 20, 30) // learns how far the hold has come
	l.extend(t, b, ws, 3, 25, 30) // less than it covers already: nothing is given back
	l.has(t, ws, 70, 30)

	// The order again, as after a restart: it gets the hold as it stands.
	o := Order{BuildID: b, WorkspaceID: ws, APIKey: "ci", Minutes: 10, Renewable: true}
	if h, err := l.Reserve(t.Context(), o); err != nil || h.ReservedMinutes != 30 || h.Slice != 3 {
		t.Errorf("ordered again: %+v, %v", h, err)
	}
	o.Renewable, o.Minutes = false, 30
	_, err := l.Reserve(t.Context(), o)
	refused(t, err, OtherContent, "")

	if h, err := l.Close(t.Context(), b, ws, ran(24*time.Minute+time.Second, uuid.New())); err != nil || h.ChargedMinutes != 25 {
		t.Errorf("closed: %+v, %v", h, err)
	}
	l.has(t, ws, 75, 0)
	if n := l.count(t, `credit_entry WHERE reference = $1`, b); n != 2 {
		t.Errorf("%d entries for one phone, want 2", n)
	}
	if _, err := l.Refund(t.Context(), b, who, "our fault"); err != nil {
		t.Error(err)
	}
	l.has(t, ws, 100, 0)

	// Ended before it began, and ended by an operator while it is open.
	b = l.phone(t, ws)
	l.extend(t, b, ws, 1, 50, 50)
	if _, err := l.Close(t.Context(), b, ws, nil); err != nil {
		t.Error(err)
	}
	b = l.phone(t, ws)
	l.extend(t, b, ws, 1, 50, 50)
	if _, err := l.Refund(t.Context(), b, who, "x"); err != nil {
		t.Error(err)
	}
	l.has(t, ws, 100, 0)
}

func TestAPhoneUsesTheCreditToTheLastMinute(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 13)
	b := l.phone(t, ws)
	l.extend(t, b, ws, 1, 20, 13)
	l.has(t, ws, 0, 13)
	_, err := l.Extend(t.Context(), b, ws, 2, 23, nil)
	if no := refused(t, err, InsufficientCredit, ""); no.Needed != 10*minutePrice || no.Available != 0 {
		t.Errorf("needed %d, available %d", no.Needed, no.Available)
	}
	if err := l.Grant(t.Context(), uuid.New(), ws, 50*minutePrice, who, "x"); err != nil {
		t.Fatal(err)
	}
	l.extend(t, b, ws, 2, 23, 23) // the same number, once there is credit
	l.has(t, ws, 40, 23)

	// The first slice too is what the credit pays for, but not less than a minute.
	ws = l.funded(t, 3)
	l.phone(t, ws)
	l.has(t, ws, 0, 3)
	o := order(ws, 10)
	o.Renewable = true
	_, err = l.Reserve(t.Context(), o)
	refused(t, err, TryAgainLater, "credit")
	o = order(uuid.New(), 10)
	o.Renewable = true
	_, err = l.Reserve(t.Context(), o)
	if no := refused(t, err, InsufficientCredit, ""); no.Needed != minutePrice {
		t.Errorf("a phone needs %d to begin, want one minute", no.Needed)
	}
}

// Credit that is no whole number of minutes, as after a refund in GRID: what is left over stays the
// customer's, and never rounds up to a minute.
func TestAPhoneLeavesWhatPaysNoWholeMinute(t *testing.T) {
	l := fresh(t, wide)
	funded := func(amount int64) uuid.UUID {
		t.Helper()
		ws := uuid.New()
		if err := l.Grant(t.Context(), uuid.New(), ws, amount, who, "x"); err != nil {
			t.Fatal(err)
		}
		return ws
	}
	has := func(ws uuid.UUID, available, reserved int64) {
		t.Helper()
		if n := l.count(t, `credit_account WHERE workspace_id = $1 AND available = $2 AND reserved = $3`, ws, available, reserved); n != 1 {
			t.Errorf("the workspace has not %d and %d", available, reserved)
		}
	}
	const rest = minutePrice - 1
	ws := funded(13*minutePrice + rest)
	b := l.phone(t, ws)
	has(ws, 3*minutePrice+rest, 10*minutePrice)
	l.extend(t, b, ws, 1, 20, 13)
	has(ws, rest, 13*minutePrice)
	_, err := l.Extend(t.Context(), b, ws, 2, 23, nil)
	if no := refused(t, err, InsufficientCredit, ""); no.Available != rest {
		t.Errorf("available %d, want %d", no.Available, int64(rest))
	}
	l.closed(t, b, ws, ran(12*time.Minute, uuid.New()))
	has(ws, minutePrice+rest, 0)

	ws = funded(3*minutePrice + 1)
	l.phone(t, ws)
	has(ws, 1, 3*minutePrice)
}

func TestWhoGetsNoFurtherSlice(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1000)
	no := func(what, b string, ws uuid.UUID, slice int, code string) {
		t.Helper()
		t.Log(what)
		_, err := l.Extend(t.Context(), b, ws, slice, 20, nil)
		refused(t, err, code, "")
	}
	b := l.phone(t, ws)
	no("nobody knows it", build(), ws, 1, UnknownBuild)
	no("another workspace", b, l.funded(t, 100), 1, OtherContent)
	no("a slice was left out", b, ws, 2, OtherContent)
	no("a build with a fixed time", l.reserved(t, ws, 10), ws, 1, OtherContent)

	if err := l.Freeze(t.Context(), ws, true, who, "abuse"); err != nil {
		t.Fatal(err)
	}
	no("frozen", b, ws, 1, AccountFrozen)
	if err := l.Freeze(t.Context(), ws, false, who, "a mistake"); err != nil {
		t.Fatal(err)
	}
	l.extend(t, b, ws, 1, 20, 20)
	if _, err := l.Close(t.Context(), b, ws, ran(time.Minute, uuid.New())); err != nil {
		t.Fatal(err)
	}
	no("ended", b, ws, 2, HoldClosed)

	k := uuid.New()
	if err := store.New(l.pool).InsertApiKey(t.Context(), store.ApiKey{ID: k, WorkspaceID: ws, KeyHash: "a hash"}); err != nil {
		t.Fatal(err)
	}
	o := order(ws, 10)
	o.APIKey, o.Renewable = k.String(), true
	if _, err := l.Reserve(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	if _, err := l.pool.Exec(t.Context(), `UPDATE api_key SET revoked_at = now() WHERE id = $1`, k); err != nil {
		t.Fatal(err)
	}
	no("the key was revoked", o.BuildID, ws, 1, KeyRevoked)
}

func TestTheSameSliceFromManyCallers(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	b := l.phone(t, ws)
	for _, err := range l.atOnce(t, 30, func(int) error {
		_, err := l.Extend(context.Background(), b, ws, 1, 20, nil)
		return err
	}) {
		if err != nil {
			t.Error(err)
		}
	}
	l.has(t, ws, 80, 20)
}

// A phone may use up the minutes of a day many times over; the builds of the same key do
// not feel it, and only the number of open builds counts for both.
func TestAPhoneHasNoLimitOfMinutes(t *testing.T) {
	limits := wide
	limits.MinutesPerDay, limits.OpenBuilds = 60, 3
	l := fresh(t, limits)
	ws := l.funded(t, 100_000)
	b := l.phone(t, ws)
	for i := 1; i <= 100; i++ {
		l.extend(t, b, ws, i, 10+i*100, 10+i*100)
	}
	if n := l.count(t, `credit_entry WHERE reference = $1`, b); n != 1 {
		t.Errorf("%d entries for a phone that runs, want 1", n)
	}
	job := l.reserved(t, ws, 60)
	_, err := l.Reserve(t.Context(), order(ws, 1))
	refused(t, err, TryAgainLater, "minutes")
	l.phone(t, ws)
	_, err = l.Reserve(t.Context(), Order{BuildID: build(), WorkspaceID: ws, APIKey: "ci", Minutes: 10, Renewable: true})
	refused(t, err, TryAgainLater, "open_builds")
	for id, d := range map[string]time.Duration{b: 10_000 * time.Minute, job: time.Hour} {
		if _, err := l.Close(t.Context(), id, ws, ran(d, uuid.New())); err != nil {
			t.Fatal(err)
		}
	}
	_, err = l.Reserve(t.Context(), order(ws, 1)) // the build of an hour alone has used the day
	refused(t, err, DailyLimitReached, "")
	l.phone(t, ws)
}

func TestAPhoneThatIsRenewedIsNoOldHold(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	runs, forgotten, silent := l.phone(t, ws), l.phone(t, ws), l.phone(t, ws)
	if _, err := l.pool.Exec(t.Context(), `UPDATE credit_hold SET created_at = now() - interval '90 days'`); err != nil {
		t.Fatal(err)
	}
	l.extend(t, runs, ws, 1, 20, 20)
	l.extend(t, silent, ws, 1, 20, 20)
	if _, err := l.pool.Exec(t.Context(), `UPDATE credit_hold SET renewed_at = now() - interval '73 hours' WHERE build_id = $1`, silent); err != nil {
		t.Fatal(err)
	}
	if err := l.lookAtHolds(t.Context()); err != nil {
		t.Fatal(err)
	}
	of := map[string]bool{}
	for _, a := range l.open(t) {
		of[a.Reference] = true
	}
	if of[runs] || !of[forgotten] || !of[silent] || len(of) != 2 {
		t.Errorf("alarms of %v; runs %s, forgotten %s, silent %s", of, runs, forgotten, silent)
	}
}

func TestExtendKilledAroundTheCommitThenRepeated(t *testing.T) {
	l := fresh(t, wide)
	var where atomic.Int32
	dying := New(connect(t, func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		return &cut{Conn: c, where: &where}, err
	}), wide)
	for name, at := range map[string]int32{"before": before, "after": after} {
		t.Run(name, func(t *testing.T) {
			ws := l.funded(t, 100)
			b := l.phone(t, ws)
			where.Store(at)
			var no *Refusal
			if _, err := dying.Extend(t.Context(), b, ws, 1, 20, nil); err == nil || errors.As(err, &no) {
				t.Fatalf("the connection was cut and the answer is %v", err)
			}
			if at == before {
				l.has(t, ws, 90, 10)
			} else {
				l.has(t, ws, 80, 20)
			}
			h, err := dying.Extend(t.Context(), b, ws, 1, 20, nil)
			if err != nil || h.ReservedMinutes != 20 || h.Slice != 1 {
				t.Errorf("repeated: %+v, %v", h, err)
			}
			l.has(t, ws, 80, 20)
		})
	}
}

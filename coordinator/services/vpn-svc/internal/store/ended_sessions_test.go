package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Which sessions CreateMobileSession ends, run against BOTH stores: here for
// Memory, in ended_sessions_postgres_integration_test.go for Postgres.
func TestMemory_EndedSessionsContract(t *testing.T) {
	runEndedSessionsContract(t, func(*testing.T) Store { return NewMemory() })
}

type endedFixture struct {
	bindFixture
	a, b uuid.UUID // providers
}

// add stores a session with address .y of `provider`, as it was left behind
// before CreateMobileSession existed. It expires in ttl, or did if negative.
func (f endedFixture) add(provider, customer uuid.UUID, key string, y int, ttl time.Duration) uuid.UUID {
	f.t.Helper()
	s := mobileSession(provider, customer, key)
	*s.ExpiresAt = time.Now().UTC().Add(ttl)
	s.InnerIP = fmt.Sprintf("%s%d", innerIPPrefix(provider), y)
	f.must(f.st.CreateSession(f.ctx, s))
	return s.ID
}

// fill has other devices hold the addresses from .y on.
func (f endedFixture) fill(provider uuid.UUID, y int) {
	f.t.Helper()
	for ; y <= innerIPLastY; y++ {
		f.add(provider, uuid.New(), uuid.NewString(), y, time.Hour)
	}
}

// ended asserts whether a session was ended, and why ("" = still live).
func (f endedFixture) ended(what string, id uuid.UUID, wantReason string) {
	f.t.Helper()
	s, err := f.st.GetSession(f.ctx, id)
	f.must(err)
	if (s.TerminatedAt != nil) != (wantReason != "") || s.ExitReason != wantReason {
		f.t.Errorf("%s: ended at %v with reason %q, want %q", what, s.TerminatedAt, s.ExitReason, wantReason)
	}
}

func runEndedSessionsContract(t *testing.T, newStore func(*testing.T) Store) {
	run := func(name string, fn func(f endedFixture)) {
		t.Run(name, func(t *testing.T) {
			fn(endedFixture{bindFixture{t: t, ctx: context.Background(), st: newStore(t)},
				uuid.UUID{42, 1}, uuid.UUID{99, 1}})
		})
	}
	const overdue, notYet = -InnerIPReclaimAfter - time.Hour, -InnerIPReclaimAfter + time.Hour

	run("a new session of a device ends its earlier ones and nobody else's", func(f endedFixture) {
		customer := uuid.New()
		earlier := []uuid.UUID{
			f.add(f.a, customer, custKey1, 2, time.Hour),
			f.add(f.a, customer, custKey1, 3, overdue),
			f.add(f.b, customer, custKey1, 2, time.Hour),
		}
		otherDevice := f.add(f.a, customer, custKey2, 4, time.Hour)
		otherCustomer := f.add(f.a, uuid.New(), custKey1, 5, time.Hour) // public keys are not secret
		cli := mobileSession(f.a, customer, "")
		f.must(f.st.CreateSession(f.ctx, cli))

		s := mobileSession(f.a, customer, custKey1)
		got, err := f.st.CreateMobileSession(f.ctx, s)
		f.must(err)
		if got != (EndedSessions{Replaced: 3}) {
			f.t.Errorf("ended %+v, want 3 replaced", got)
		}
		for _, id := range earlier {
			f.ended("earlier session", id, ExitReasonReplaced)
		}
		f.ended("the new session", s.ID, "")
		f.ended("another device of the customer", otherDevice, "")
		f.ended("another customer with the same key", otherCustomer, "")
		f.ended("a session that has no key yet", cli.ID, "")
		f.polls("the new session", f.a, s.ID, true, true)
		f.polls("an ended session", f.a, earlier[0], false, false)
	})

	run("a session without a key is refused", func(f endedFixture) {
		if _, err := f.st.CreateMobileSession(f.ctx, mobileSession(f.a, uuid.New(), "")); err == nil {
			f.t.Error("accepted: it would replace every session that has no key yet")
		}
	})

	run("a device can reconnect when its own sessions fill the provider", func(f endedFixture) {
		customer := uuid.New()
		for y := innerIPFirstY; y <= innerIPLastY; y++ {
			f.add(f.a, customer, custKey1, y, time.Hour)
		}
		s := mobileSession(f.a, customer, custKey1)
		got, err := f.st.CreateMobileSession(f.ctx, s)
		f.must(err)
		if got != (EndedSessions{Replaced: innerIPPoolSize}) {
			f.t.Errorf("ended %+v, want %d replaced", got, innerIPPoolSize)
		}
		if s.InnerIP != "10.66.42.253" {
			f.t.Errorf("got %s, want the 10.66.42.253 of the newest one", s.InnerIP)
		}
	})

	run("a refused session ends nothing", func(f endedFixture) {
		f.fill(f.a, innerIPFirstY)
		customer := uuid.New()
		elsewhere := f.add(f.b, customer, custKey1, 2, time.Hour)
		if _, err := f.st.CreateMobileSession(f.ctx, mobileSession(f.a, customer, custKey1)); err == nil {
			f.t.Fatal("got an address from a full provider")
		}
		f.ended("the device's session on another provider", elsewhere, "")
	})

	run("a full provider takes back the longest expired address, after 7 days", func(f endedFixture) {
		recent := f.add(f.a, uuid.New(), custKey1, 2, notYet)
		second := f.add(f.a, uuid.New(), custKey1, 3, overdue)
		first := f.add(f.a, uuid.New(), custKey1, 4, 2*overdue)
		f.fill(f.a, 5)

		s := mobileSession(f.a, uuid.New(), custKey1)
		got, err := f.st.CreateMobileSession(f.ctx, s)
		f.must(err)
		if got != (EndedSessions{Reclaimed: 1}) || s.InnerIP != "10.66.42.4" {
			f.t.Errorf("ended %+v for %s, want 1 reclaimed for 10.66.42.4", got, s.InnerIP)
		}
		f.ended("longest expired", first, ExitReasonInnerIPReclaimed)
		f.ended("only one address was needed", second, "")

		_, ip, err := connect(f.ctx, f.st, f.a)
		f.must(err)
		if ip != "10.66.42.3" {
			f.t.Errorf("second address = %s, want 10.66.42.3", ip)
		}
		if _, ip, err := connect(f.ctx, f.st, f.a); err == nil {
			f.t.Errorf("got %s, but nothing is expired for more than 7 days", ip)
		}
		f.ended("expired for less than 7 days", recent, "")
		f.ended("the new session", s.ID, "")
	})

	run("an expired session keeps its address while another is free", func(f endedFixture) {
		expired := f.add(f.a, uuid.New(), custKey1, 2, 10*overdue)
		f.fill(f.a, 4) // .3 is free
		_, ip, err := connect(f.ctx, f.st, f.a)
		f.must(err)
		if ip != "10.66.42.3" {
			f.t.Errorf("got %s, want the free 10.66.42.3", ip)
		}
		f.ended("expired session", expired, "")
	})

	run("an address held twice is passed over", func(f endedFixture) {
		moved := mobileSession(f.a, uuid.New(), custKey1)
		moved.CurrentProvider = f.b // failed over, and may come back
		moved.InnerIP = "10.66.42.2"
		*moved.ExpiresAt = time.Now().UTC().Add(2 * overdue)
		f.must(f.st.CreateSession(f.ctx, moved))
		other := f.add(f.a, uuid.New(), custKey1, 2, 2*overdue)
		f.add(f.a, uuid.New(), custKey1, 3, overdue)
		f.fill(f.a, 4)
		_, ip, err := connect(f.ctx, f.st, f.a)
		f.must(err)
		if ip != "10.66.42.3" {
			f.t.Errorf("got %s, want 10.66.42.3, the only one with a single holder", ip)
		}
		f.ended("moved session", moved.ID, "")
		f.ended("other session", other, "")
	})

	run("an ended session is billed once, with its own bytes", func(f endedFixture) {
		customer := uuid.New()
		reconnect := func(wantUnbilled ...uuid.UUID) uuid.UUID {
			f.t.Helper()
			s := mobileSession(f.a, customer, custKey1)
			_, err := f.st.CreateMobileSession(f.ctx, s)
			f.must(err)
			f.must(f.st.UpdateSessionMetrics(f.ctx, s.ID, 100, 200, 0, 0))
			unbilled, err := f.st.ListUnbilledTerminatedSessions(f.ctx, 0)
			f.must(err)
			if len(unbilled) != len(wantUnbilled) {
				f.t.Fatalf("%d sessions to bill, want %d", len(unbilled), len(wantUnbilled))
			}
			for i, u := range unbilled {
				if u.ID != wantUnbilled[i] || u.BytesIn != 100 || u.BytesOut != 200 {
					f.t.Errorf("to bill: %s with %d/%d bytes, want %s with 100/200", u.ID, u.BytesIn, u.BytesOut, wantUnbilled[i])
				}
				f.must(f.st.MarkSessionBilled(f.ctx, u.ID))
			}
			return s.ID
		}
		first := reconnect()
		second := reconnect(first)
		reconnect(second)
		used, err := f.st.SumCustomerBytesThisMonth(f.ctx, customer)
		f.must(err)
		if used != 900 {
			f.t.Errorf("counted %d bytes against the free tier, want 900", used)
		}
	})
}

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

type onMonth struct {
	Code      string         `json:"code"`
	PaidUntil *time.Time     `json:"paid_until"`
	Used      uint64         `json:"used_bytes"`
	Months    int            `json:"months"`
	Complete  bool           `json:"complete"`
	Devices   []listedDevice `json:"devices"`
}

// mine is what the others call the one that has asked.
func (o onMonth) mine() string {
	for _, one := range o.Devices {
		if one.This {
			return one.Device
		}
	}
	return ""
}

func (m months) ask(t *testing.T, path string, body map[string]any, want int) (out onMonth) {
	t.Helper()
	resp, answer := postJSON(t, m.url+path, body)
	if resp.StatusCode != want {
		t.Fatalf("%s %v: %d %s, want %d", path, body, resp.StatusCode, answer, want)
	}
	if want != http.StatusNoContent {
		if err := json.Unmarshal(answer, &out); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func (m months) join(t *testing.T, key string, want int) onMonth {
	t.Helper()
	return m.ask(t, pathMonths, map[string]any{"api_key": key, "secret": aSecret, "kind": "mac"}, want)
}

func (m months) pay(secret string) {
	paidMu.Lock()
	defer paidMu.Unlock()
	m.paid[paidWith(secret)] = ""
}

func TestMonthDevices_FiveUseItAndTheSixthIsToldWhatToDo(t *testing.T) {
	m := bootMonths(t)
	m.join(t, aDevice(0), http.StatusNotFound)
	m.pay(aSecret)
	until := m.join(t, aDevice(0), http.StatusOK).PaidUntil
	for n := 1; n < 5; n++ {
		for range 2 { // twice the same device is one
			got := m.join(t, aDevice(n), http.StatusOK)
			if got.PaidUntil == nil || !got.PaidUntil.Equal(*until) || len(got.Devices) != n+1 || got.Months != 1 {
				t.Fatalf("device %d: %+v; the first one has until %v", n, got, until)
			}
		}
	}
	full := m.join(t, aDevice(5), http.StatusConflict)
	if full.Code != codeMonthFull || len(full.Devices) != 5 {
		t.Fatalf("the sixth reads %+v", full)
	}
	// It has the secret, so it may take one off itself.
	m.ask(t, pathTakeOff, map[string]any{"api_key": aDevice(5), "secret": aSecret, "device": full.Devices[1].Device}, http.StatusNoContent)
	got := m.join(t, aDevice(5), http.StatusOK)
	mine := 0
	for _, one := range got.Devices {
		if one.This {
			mine++
		}
		if one.Kind != "mac" || one.Device == full.Devices[1].Device {
			t.Errorf("on the month: %+v", one)
		}
	}
	if len(got.Devices) != 5 || mine != 1 {
		t.Errorf("after the change: %+v", got.Devices)
	}
	// The one that was taken off is not there again by itself, only when somebody wants it.
	if off := m.join(t, aDevice(1), http.StatusConflict); off.Code != codeTakenOff {
		t.Errorf("whoever was taken off reads %+v", off)
	}
	back := map[string]any{"api_key": aDevice(1), "secret": aSecret, "back": true}
	if full := m.ask(t, pathMonths, back, http.StatusConflict); full.Code != codeMonthFull {
		t.Errorf("back on a full month: %+v", full)
	}
	m.ask(t, pathTakeOff, map[string]any{"api_key": aDevice(5), "secret": aSecret}, http.StatusNoContent) // itself
	m.ask(t, pathMonths, back, http.StatusOK)
	m.join(t, aDevice(1), http.StatusOK)
}

func TestMonthDevices_HowManyInAll(t *testing.T) {
	m := bootMonths(t)
	m.pay(aSecret)
	for n := range store.MonthPlaces {
		m.join(t, aDevice(n), http.StatusOK)
		m.ask(t, pathTakeOff, map[string]any{"api_key": aDevice(n), "secret": aSecret}, http.StatusNoContent)
	}
	if no := m.join(t, aDevice(store.MonthPlaces), http.StatusConflict); no.Code != codeMonthWornOut {
		t.Errorf("one more device reads %+v", no)
	}
	m.ask(t, pathMonths, map[string]any{"api_key": aDevice(3), "secret": aSecret, "back": true}, http.StatusOK)
}

// Two apps of before January 2027 open the same month at the same moment: the claim of the first one is made, and the month is
// written down a moment later. The second one gets its place, and does not hear that somebody else has used it.
func TestMonthDevices_AnotherOneIsAMomentFaster(t *testing.T) {
	m := bootMonths(t)
	m.pay(aSecret)
	other := uuid.New()
	if err := m.paid.Claim(t.Context(), fingerprint("open", aSecret), fingerprint("whose", other.String(), aSecret)); err != nil {
		t.Fatal(err)
	}
	old := map[string]any{"api_key": aDevice(1), "secret": aSecret}
	// One that is never written down stays that of somebody else.
	if resp, body := postJSON(t, m.url+pathMonths, old); resp.StatusCode != http.StatusConflict {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
	time.AfterFunc(200*time.Millisecond, func() { _ = m.st.AddMonth(context.Background(), other, opened(aSecret), "", "") })
	if resp, body := postJSON(t, m.url+pathMonths, old); resp.StatusCode != http.StatusOK {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}

func TestMonthDevices_TwentyAtOnce(t *testing.T) {
	m := bootMonths(t)
	m.pay(aSecret)
	var in, full atomic.Int32
	var wg sync.WaitGroup
	for n := range 40 {
		wg.Go(func() {
			resp, body := postJSON(t, m.url+pathMonths, map[string]any{"api_key": aDevice(n % 20), "secret": aSecret})
			switch resp.StatusCode {
			case http.StatusOK:
				in.Add(1)
			case http.StatusConflict:
				full.Add(1)
			default:
				t.Errorf("%d %s", resp.StatusCode, body)
			}
		})
	}
	wg.Wait()
	if in.Load() != 10 || full.Load() != 30 {
		t.Errorf("twenty devices, each twice at the same moment: %d times in and %d times full; want 10 and 30", in.Load(), full.Load())
	}
}

func TestMonthDevices_AMonthThatOneBuysIsThereForAll(t *testing.T) {
	m := bootMonths(t)
	m.pay(aSecret)
	first := m.join(t, aDevice(0), http.StatusOK)
	m.join(t, aDevice(1), http.StatusOK)
	third := m.join(t, aDevice(2), http.StatusOK).mine()

	m.pay(fingerprint("next", aSecret))
	// The third one has the secret still, but nobody there wants it to go on.
	m.ask(t, pathTakeOff, map[string]any{"api_key": aDevice(0), "secret": aSecret, "device": third}, http.StatusNoContent)
	for _, n := range []int{1, 0} {
		got := m.join(t, aDevice(n), http.StatusOK)
		if got.Months != 2 || !got.PaidUntil.Equal(first.PaidUntil.AddDate(0, 0, store.MonthDays)) {
			t.Errorf("device %d after the second month: %+v; the first one ended on %v", n, got, first.PaidUntil)
		}
	}
	if off := m.join(t, aDevice(2), http.StatusConflict); off.Code != codeTakenOff {
		t.Errorf("whoever was taken off and the next month: %+v", off)
	}
	// Somebody who has only the second secret has that month, and not the days before it.
	late := m.ask(t, pathMonths, map[string]any{"api_key": aDevice(3), "secret": fingerprint("next", aSecret)}, http.StatusOK)
	if late.PaidUntil != nil {
		t.Errorf("a month that begins later gives the days before it: until %v", late.PaidUntil)
	}
	// Whoever is taken off the one that runs is off the next one, where he has another name.
	second := m.join(t, aDevice(1), http.StatusOK).mine()
	m.ask(t, pathTakeOff, map[string]any{"api_key": aDevice(0), "secret": aSecret, "device": second}, http.StatusNoContent)
	if off := m.ask(t, pathMonths, map[string]any{"api_key": aDevice(1), "secret": fingerprint("next", aSecret)}, http.StatusConflict); off.Code != codeTakenOff {
		t.Errorf("taken off this month, and on the next one: %+v", off)
	}
}

// Whoever reads the list has the secret as well. So two customers on the same place of the same month have the same name.
func TestMonthDevices_ANameSaysNothingOfWhoseItIs(t *testing.T) {
	var names [2]string
	for i := range names {
		m := bootMonths(t)
		m.pay(aSecret)
		names[i] = m.join(t, aDevice(i), http.StatusOK).mine()
	}
	if names[0] == "" || names[0] != names[1] {
		t.Errorf("the name of a device follows from its customer: %q", names)
	}
}

// Whoever began under the old claim and had no answer finishes, and nobody else does it for him.
func TestMonthDevices_AClaimFromBefore(t *testing.T) {
	m := bootMonths(t)
	m.paid[paidWith(aSecret)] = fingerprint("whose", m.one.String(), aSecret)
	m.join(t, aDevice(0), http.StatusConflict)
	m.join(t, keyOne, http.StatusOK)
	m.join(t, aDevice(0), http.StatusOK)
}

// notWrittenDown loses the first month between the claim and its own books.
type notWrittenDown struct {
	store.Store
	lost bool
}

func (s *notWrittenDown) AddMonth(ctx context.Context, customer uuid.UUID, used, after, kind string) error {
	if !s.lost {
		s.lost = true
		return errors.New("the database is away")
	}
	return s.Store.AddMonth(ctx, customer, used, after, kind)
}

// App 2.4 sends no kind and throws its month away at a 409. In a roll-out its next try may reach the version before this
// one, which knows the claim of the customer alone.
func TestMonthDevices_TheVersionBeforeCanFinish(t *testing.T) {
	m := bootMonthsOn(t, func(st store.Store) store.Store { return &notWrittenDown{Store: st} })
	m.pay(aSecret)
	m.use(t, keyOne, aSecret, http.StatusInternalServerError)
	if err := m.paid.Claim(t.Context(), fingerprint("open", aSecret), fingerprint("whose", m.one.String(), aSecret)); err != nil {
		t.Errorf("the version before this one reads: %v", err)
	}
	m.use(t, keyOne, aSecret, http.StatusOK)
}

// Whoever shows the secret with a kind has it from a code, so any other device of that code can finish it.
func TestMonthDevices_AnotherDeviceCanFinish(t *testing.T) {
	m := bootMonthsOn(t, func(st store.Store) store.Store { return &notWrittenDown{Store: st} })
	m.pay(aSecret)
	m.join(t, aDevice(0), http.StatusInternalServerError)
	m.join(t, aDevice(1), http.StatusOK)
}

// A device that goes over to another code drops this one only when nothing that is paid can be left in it.
func TestMonthDevices_WhetherOneMoreIsPaid(t *testing.T) {
	m := bootMonths(t)
	m.pay(aSecret)
	next := fingerprint("next", aSecret)
	m.pay(next)
	paidMu.Lock()
	m.paid["away"] = paidWith(next)
	paidMu.Unlock()
	if got := m.join(t, aDevice(0), http.StatusOK); got.Months != 1 || got.Complete {
		t.Errorf("nobody knows of the second month: %+v", got)
	}
	paidMu.Lock()
	delete(m.paid, "away")
	paidMu.Unlock()
	if got := m.join(t, aDevice(0), http.StatusOK); got.Months != 2 || !got.Complete {
		t.Errorf("both are open and no third one is paid: %+v", got)
	}
}

func TestMonthDevices_TakenOffFallsBackAtOnce(t *testing.T) {
	m := bootMonths(t)
	m.pay(aSecret)
	m.join(t, keyOne, http.StatusOK)
	m.connects(t, http.StatusCreated)
	m.ask(t, pathTakeOff, map[string]any{"api_key": keyOne, "secret": aSecret}, http.StatusNoContent)
	all, err := m.st.ListSessionsByCustomer(t.Context(), m.one)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.TerminatedAt == nil || s.ExitReason != store.ExitReasonTakenOff {
			t.Errorf("connected after it was taken off: %+v", s)
		}
	}
	// What went through on the paid days does not count, so the free amount begins now.
	if got := m.ask(t, pathMonths, map[string]any{"api_key": keyOne, "secret": aSecret}, http.StatusConflict); got.Code != codeTakenOff {
		t.Errorf("it reads %+v", got)
	}
	if used, err := m.st.SumCustomerBytesThisMonth(t.Context(), m.one); err != nil || used != 0 {
		t.Errorf("%d bytes of the free amount are used, %v", used, err)
	}
	m.connects(t, http.StatusCreated)
}

// takenOffAfter takes the device off between the moment when its month lets it in and the one when its session is there.
type takenOffAfter struct {
	store.Store
	do func()
}

func (s takenOffAfter) CreateSession(ctx context.Context, one *store.Session) error {
	s.do()
	return errors.Join(s.Store.CreateSession(ctx, one), s.Store.UpdateSessionMetrics(ctx, one.ID, FreeTierQuotaBytes, 0, 0, 0))
}

func TestMonthDevices_TakenOffWhileItConnects(t *testing.T) {
	var m months
	off := func() {
		m.ask(t, pathTakeOff, map[string]any{"api_key": keyOne, "secret": aSecret}, http.StatusNoContent)
	}
	m = bootMonthsOn(t, func(st store.Store) store.Store { return takenOffAfter{st, off} })
	m.pay(aSecret)
	m.join(t, keyOne, http.StatusOK)
	m.connects(t, http.StatusTooManyRequests)
	all, err := m.st.ListSessionsByCustomer(t.Context(), m.one)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if s.TerminatedAt == nil {
			t.Errorf("connected without a limit after it was taken off: %+v", s)
		}
	}
}

func TestMonthDevices_WhatIsRefused(t *testing.T) {
	m := bootMonths(t)
	m.pay(aSecret)
	m.join(t, keyOne, http.StatusOK)
	m.ask(t, pathMonths, map[string]any{"api_key": keyOne, "secret": aSecret, "kind": "Ann's phone"}, http.StatusBadRequest)
	m.ask(t, pathTakeOff, map[string]any{"api_key": keyTwo, "secret": aSecret}, http.StatusNotFound)
	m.ask(t, pathTakeOff, map[string]any{"api_key": keyTwo, "secret": fingerprint("other", aSecret), "device": nameOf(opened(aSecret))}, http.StatusNotFound)
	m.ask(t, pathTakeOff, map[string]any{"api_key": "made-up", "secret": aSecret}, http.StatusUnauthorized)
	m.ask(t, pathTakeOff, map[string]any{"secret": aSecret}, http.StatusBadRequest)
	m.join(t, keyOne, http.StatusOK)
}

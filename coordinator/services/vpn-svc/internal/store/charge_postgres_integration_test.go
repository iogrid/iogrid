//go:build integration

package store

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func ofADevice() uuid.NullUUID { return uuid.NullUUID{UUID: uuid.New(), Valid: true} }

// connected writes down a connection of a device, or of a number without a name when key is the zero value.
func connected(t *testing.T, p *Postgres, customer, machine uuid.UUID, key uuid.NullUUID) uuid.UUID {
	t.Helper()
	now := time.Now()
	s := &Session{ID: uuid.New(), CustomerID: customer, KeyID: key, Region: "de-frankfurt", PrimaryProvider: machine, CurrentProvider: machine, CreatedAt: now, LastActivityAt: now}
	if err := p.CreateSession(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	return s.ID
}

func TestPostgresCharge_WhatIsToBeCharged(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ctx, person, phone, laptop := t.Context(), uuid.New(), ofADevice(), ofADevice()
	measured, said, quiet := connected(t, p, person, machine, phone), connected(t, p, person, machine, laptop), connected(t, p, person, machine, phone)
	number := connect(person)
	// A device's own word counts only where no computer has measured.
	for _, id := range []uuid.UUID{measured, said, number} {
		if err := p.UpdateSessionMetrics(ctx, id, 40, 2, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: measured, BytesIn: 100, BytesOut: 1000})
	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: measured, BytesIn: 1, BytesOut: 10}) // after a restart of it

	check := func(when string, want ...Use) {
		t.Helper()
		got, err := p.ToCharge(ctx)
		byBytes := func(a, b Use) int { return cmp.Compare(b.Bytes, a.Bytes) }
		slices.SortFunc(got, byBytes)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %+v, %v\nwant %+v", when, got, err, want)
		}
	}
	a := Use{Session: measured, Customer: person, Key: phone.UUID, Bytes: 1111}
	b := Use{Session: said, Customer: person, Key: laptop.UUID, Bytes: 42}
	c := Use{Session: quiet, Customer: person, Key: phone.UUID}
	check("at first", a, b, c)

	if ended, err := p.Charged(ctx, measured, 1111, ""); err != nil || ended {
		t.Fatalf("%v, %v", ended, err)
	}
	if _, err := p.Charged(ctx, measured, 900, ""); err != nil { // late
		t.Fatal(err)
	}
	a.Charged = 1111
	check("the next minute, all that run", a, b, c)

	for i, want := range []bool{true, false} {
		if ended, err := p.Charged(ctx, measured, 1111, ExitReasonBalanceEmpty); err != nil || ended != want {
			t.Errorf("end %d: %v, %v", i, ended, err)
		}
	}
	if s, err := p.GetSession(ctx, measured); err != nil || s.ExitReason != ExitReasonBalanceEmpty || s.TerminatedAt == nil || s.KeyID != phone || s.ChargedBytes != 1111 {
		t.Errorf("it is %+v, %v", s, err)
	}
	check("one is over and paid", b, c)

	add(t, tr, machine, uuid.New(), 1, Measured{SessionID: measured, BytesIn: 9})
	a.Bytes += 9
	check("its computer counted some more", a, b, c)

	if used, err := p.SumCustomerBytesThisMonth(ctx, person); err != nil || used != 42 {
		t.Errorf("of the free share %d are used, %v; want those of the number alone", used, err)
	}
}

func TestPostgresCharge_NobodyKnowsWhichDeviceAfterAMonth(t *testing.T) {
	_, p, machine, _ := traffic(t)
	ctx := t.Context()
	person := uuid.New()
	id := connected(t, p, person, machine, ofADevice())
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET created_at = now() - interval '40 days', last_activity_at = now() - interval '40 days',
		terminated_at = now() - interval '40 days', bytes_out = 7, charged_bytes = 5 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(ctx, p.pool); err != nil {
		t.Fatal(err)
	}
	s, err := p.GetSession(ctx, id)
	if err != nil || s.CustomerID == person || s.KeyID.Valid || s.ChargedBytes != 0 {
		t.Errorf("it is %+v, %v", s, err)
	}
	if got, err := p.ToCharge(ctx); err != nil || len(got) != 0 {
		t.Errorf("to be charged %+v, %v", got, err)
	}
}

// Somebody who is signed in may have any number of devices on at once.
func TestPostgresCharge_EachDeviceHasItsOwnConnections(t *testing.T) {
	_, p, machine, _ := traffic(t)
	ctx, person := t.Context(), uuid.New()
	if err := p.AddMonth(ctx, person, strings.Repeat("a", 64), "", ""); err != nil {
		t.Fatal(err)
	}
	open := func(id uuid.UUID) bool {
		t.Helper()
		s, err := p.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s.TerminatedAt == nil
	}
	phone := ofADevice()
	first := connected(t, p, person, machine, phone)
	var others []uuid.UUID
	for range MonthConnections + 2 {
		others = append(others, connected(t, p, person, machine, ofADevice()))
	}
	if !open(first) || slices.ContainsFunc(others, func(id uuid.UUID) bool { return !open(id) }) {
		t.Error("one device has ended the connection of another")
	}
	for range MonthConnections {
		connected(t, p, person, machine, phone)
	}
	if open(first) || !open(others[0]) {
		t.Error("one device has more than its connections, or another has lost its own")
	}
}

func TestPostgresCharge_EachDeviceHasItsOwnPlacesAtHomes(t *testing.T) {
	_, p, home, _ := traffic(t)
	person, phone := uuid.New(), ofADevice()
	comes := func(key uuid.NullUUID, public byte) (string, []string) {
		t.Helper()
		now := time.Now()
		ends := now.Add(time.Hour)
		s := &Session{ID: uuid.New(), CustomerID: person, KeyID: key, Region: "de", PrimaryProvider: home, CurrentProvider: home, CreatedAt: now, LastActivityAt: now, ExpiresAt: &ends}
		ended, err := AddGuest(t.Context(), p.pool, s, "the home's", bytes.Repeat([]byte{public}, 32), []byte{public})
		if err != nil {
			t.Fatal(err)
		}
		return s.ID.String(), ended
	}
	first, _ := comes(phone, 1)
	for n := range byte(mostGuestsOfOne + 2) {
		if _, ended := comes(ofADevice(), 10+n); len(ended) > 0 {
			t.Errorf("another device has ended %v", ended)
		}
	}
	if _, ended := comes(uuid.NullUUID{}, 30); len(ended) > 0 {
		t.Errorf("a number without a name has ended %v", ended)
	}
	for n := range byte(mostGuestsOfOne) {
		_, ended := comes(phone, 2+n)
		if want := n == mostGuestsOfOne-1; (len(ended) > 0) != want || want && !slices.Equal(ended, []string{first}) {
			t.Errorf("connection %d of one device has ended %v", n+2, ended)
		}
	}
}

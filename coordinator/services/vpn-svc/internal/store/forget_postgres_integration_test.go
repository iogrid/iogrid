//go:build integration

package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestForget_AfterAMonthNobodyKnowsWhoseAConnectionWas(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ctx, ann, bob := t.Context(), uuid.New(), uuid.New()
	const day = 24 * time.Hour
	// Noon, so that two connections are on the same day whenever the test runs.
	noon := time.Now().UTC().Truncate(day).Add(-12 * time.Hour)
	at := func(customer uuid.UUID, began, ended time.Time) uuid.UUID {
		id := connect(customer)
		if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET created_at = $2, last_activity_at = $3, terminated_at = $3, expires_at = $3, bytes_out = 7,
			customer_wg_public_key = $4::text, client_public_key = $4::text, inner_ip = $5, provider_wg_public_key = $6, payment_authorization = $7,
			mlkem768_key = $4::text, mlkem768_answer = $4::text WHERE id = $1`,
			id, began, ended, "her key", "10.66.0.2", "its key", `{"a":1}`); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := at(ann, noon.Add(-40*day), noon.Add(-40*day)), at(ann, noon.Add(-40*day+time.Hour), noon.Add(-39*day))
	otherDay, other := at(ann, noon.Add(-41*day), noon.Add(-41*day)), at(bob, noon.Add(-40*day), noon.Add(-40*day))
	known := []uuid.UUID{
		at(ann, time.Now().Add(-KnownFor+time.Hour), time.Now().Add(-KnownFor+time.Hour)),
		at(ann, noon.Add(-40*day), time.Now().Add(-KnownFor+time.Hour)), // it was open for long
		connect(ann),
	}

	if n, err := Forget(ctx, p.pool); err != nil || n != 4 {
		t.Fatalf("forgotten: %d, %v; want 4", n, err)
	}
	if n, err := Forget(ctx, p.pool); err != nil || n != 0 {
		t.Errorf("forgotten once more: %d, %v", n, err)
	}
	number := func(id uuid.UUID) (customer uuid.UUID) {
		var kept bool
		if err := p.pool.QueryRow(ctx, `SELECT customer_id, current_provider_id = $2 AND bytes_out = 7 AND terminated_at IS NOT NULL AND provider_wg_public_key = $3
			AND customer_wg_public_key IS NULL AND client_public_key IS NULL AND inner_ip IS NULL AND payment_authorization IS NULL
			AND mlkem768_key IS NULL AND mlkem768_answer IS NULL
			FROM vpn_sessions WHERE id = $1`, id, machine, "its key").Scan(&customer, &kept); err != nil {
			t.Fatal(err)
		}
		if !kept {
			t.Errorf("%s: too much is gone, or too little", id)
		}
		return customer
	}
	a, b, c, d := number(first), number(second), number(otherDay), number(other)
	if a != b || a == c || a == d || c == d || a == ann || c == ann || d == bob {
		t.Errorf("the numbers are %s %s %s of one customer %s, and %s of another %s", a, b, c, ann, d, bob)
	}
	// Who asks for her connections gets those that are still known, and the others have no name.
	all, err := tr.Connections(context.Background(), Which{Limit: 20})
	if err != nil || len(all) != 7 {
		t.Fatal(len(all), err)
	}
	names := map[uuid.UUID]bool{}
	for _, one := range all {
		names[one.ID] = one.Customer != nil
	}
	for _, id := range known {
		if !names[id] {
			t.Errorf("%s is forgotten too soon", id)
		}
		delete(names, id)
	}
	for id, named := range names {
		if named {
			t.Errorf("%s still has a name", id)
		}
	}
	if hers, err := tr.Connections(context.Background(), Which{Customer: &ann, Limit: 20}); err != nil || len(hers) != len(known) {
		t.Errorf("she has %d connections, %v; want %d", len(hers), err, len(known))
	}
}

// Of a paid month that ended long ago only stays that its secret is used up.
func TestForget_WhoHadAPaidMonth(t *testing.T) {
	_, p, _, _ := traffic(t)
	ctx, ann, bob := t.Context(), uuid.New(), uuid.New()
	today := time.Now().UTC().Truncate(24 * time.Hour)
	for used, m := range map[string]struct {
		customer uuid.UUID
		ended    int
	}{"a": {ann, 32}, "b": {bob, 31}, "c": {bob, -5}} {
		if _, err := p.pool.Exec(ctx, `INSERT INTO vpn_months (used, customer_id, ends_on) VALUES (repeat($1, 64), $2, $3)`, used, m.customer, today.AddDate(0, 0, -m.ended)); err != nil {
			t.Fatal(err)
		}
	}
	if err := MixMonths(ctx, p.pool); err != nil {
		t.Fatal(err)
	}
	var hers, his, all int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE customer_id = $1), count(*) FILTER (WHERE customer_id = $2), count(*) FROM vpn_months`, ann, bob).Scan(&hers, &his, &all); err != nil {
		t.Fatal(err)
	}
	if hers != 0 || his != 2 || all != 3 {
		t.Errorf("months: %d of her, %d of him, %d in all; want 0, 2, 3", hers, his, all)
	}
	if until, err := p.AddMonth(ctx, ann, strings.Repeat("a", 64)); err != nil || !until.IsZero() {
		t.Errorf("the used secret brings a month until %s, %v", until, err)
	}
}

// The month of the free share is never forgotten before it has ended.
func TestForget_TheFreeShareOfAMonthStaysCounted(t *testing.T) {
	_, p, _, connect := traffic(t)
	ctx, ann := t.Context(), uuid.New()
	id := connect(ann)
	if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET created_at = date_trunc($2, now(), $3), last_activity_at = date_trunc($2, now(), $3), bytes_in = 5 WHERE id = $1`, id, "month", "UTC"); err != nil {
		t.Fatal(err)
	}
	if n, err := Forget(ctx, p.pool); err != nil || n != 0 {
		t.Errorf("forgotten: %d, %v", n, err)
	}
	if n, err := p.SumCustomerBytesThisMonth(ctx, ann); err != nil || n != 5 {
		t.Errorf("counted: %d, %v; want 5", n, err)
	}
}

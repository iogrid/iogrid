//go:build integration

package store

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestForget_AfterAMonthNobodyKnowsWhoseAConnectionWas(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ctx, ann, bob := t.Context(), uuid.New(), uuid.New()
	const day = 24 * time.Hour
	today := time.Now().UTC().Truncate(day)
	ago := func(days int) *time.Time { at := today.Add(-time.Duration(days)*day + 12*time.Hour); return &at }
	made := 1
	// What is nil has not been: nobody said that it ended, it has no end, its computer has measured nothing.
	at := func(customer uuid.UUID, began, ended, expires, heard *time.Time) uuid.UUID {
		t.Helper()
		made++
		*began = began.Add(time.Duration(made) * time.Millisecond) // the list has no two at the same moment
		id := connect(customer)
		if _, err := p.pool.Exec(ctx, `UPDATE vpn_sessions SET created_at = $2, last_activity_at = $2, terminated_at = $3, expires_at = $4, bytes_out = 7,
			customer_wg_public_key = $5::text, client_public_key = $5::text, inner_ip = $6, provider_wg_public_key = $7, payment_authorization = $8,
			mlkem768_key = $5::text, mlkem768_answer = $5::text, exit_reason = $9 WHERE id = $1`,
			id, began, ended, expires, "her key", fmt.Sprintf("10.66.0.%d", made), "its key", `{"a":1}`, ExitReasonTakenOff); err != nil {
			t.Fatal(err)
		}
		if heard != nil {
			if _, err := p.pool.Exec(ctx, `INSERT INTO vpn_traffic (session_id, provider_id, run, handshake_at, first_at, last_at, bytes_in, bytes_out) VALUES ($1, $2, $3, $4, $5, now(), 5, 0)`,
				id, machine, uuid.New(), heard, began); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	// The last day on which a connection may have ended to be forgotten today.
	const last = 32
	old := map[string]uuid.UUID{
		"ended, never due":                   at(ann, ago(40), ago(40), nil, nil),
		"due, and nobody said the end":       at(ann, ago(40), nil, ago(39), nil),
		"due long before the phone was back": at(ann, ago(60), ago(3), ago(59), ago(60)),
		"without any end":                    at(ann, ago(41), nil, nil, nil),
		"ended on the last day":              at(ann, ago(last), ago(last), ago(last-1), ago(last)),
		"of another customer":                at(bob, ago(40), ago(40), ago(39), ago(40)),
	}
	early := today.Add(-(last - 1) * day)
	known := map[string]uuid.UUID{
		"ended early a day later":        at(ann, ago(40), &early, nil, nil), // more than 31 times 24 hours ago, on most of the day
		"due a day later":                at(ann, ago(40), nil, ago(last-1), nil),
		"open, and heard of now":         at(ann, ago(40), nil, ago(39), ago(0)),
		"heard of after its end was due": at(ann, ago(40), ago(3), ago(39), ago(3)),
		"new":                            connect(ann),
	}

	if n, err := Forget(ctx, p.pool); err != nil || int(n) != len(old) {
		t.Errorf("forgotten: %d, %v; want %d", n, err, len(old))
	}
	if n, err := Forget(ctx, p.pool); err != nil || n != 0 {
		t.Errorf("forgotten once more: %d, %v", n, err)
	}

	type row struct {
		customer uuid.UUID
		began    time.Time
	}
	look := func(id uuid.UUID) (r row) {
		t.Helper()
		var kept bool
		if err := p.pool.QueryRow(ctx, `SELECT customer_id, created_at, current_provider_id = $2 AND bytes_out = 7 AND provider_wg_public_key = $3 AND billed_at IS NOT NULL
			AND terminated_at = created_at AND last_activity_at = created_at AND expires_at IS NULL
			AND customer_wg_public_key IS NULL AND client_public_key IS NULL AND inner_ip IS NULL AND payment_authorization IS NULL
			AND mlkem768_key IS NULL AND mlkem768_answer IS NULL AND exit_reason IS NULL
			AND NOT EXISTS (SELECT FROM vpn_traffic v WHERE v.session_id = $1 AND (v.handshake_at IS NOT NULL OR v.bytes_in <> 5
				OR v.first_at <> date_trunc($4, s.created_at, $5) OR v.last_at <> v.first_at))
			FROM vpn_sessions s WHERE id = $1`, id, machine, "its key", "day", "UTC").Scan(&r.customer, &r.began, &kept); err != nil {
			t.Fatal(err)
		}
		if !kept {
			t.Errorf("%s: too much is gone, or too little", id)
		}
		return r
	}
	days := map[string]int{"ended, never due": 40, "due, and nobody said the end": 40, "due long before the phone was back": 60, "without any end": 41, "ended on the last day": last, "of another customer": 40}
	numbers := map[uuid.UUID]int{}
	for name, id := range old {
		r := look(id)
		numbers[r.customer]++
		if first := today.Add(-time.Duration(days[name]) * day); r.began.Before(first) || r.began.Sub(first) > time.Second {
			t.Errorf("%s: began %s; only the day may be left, %s", name, r.began, first)
		}
		if r.customer == ann || r.customer == bob {
			t.Errorf("%s: still has its customer", name)
		}
	}
	if a, b := look(old["ended, never due"]), look(old["due, and nobody said the end"]); a.customer != b.customer || len(numbers) != len(old)-1 {
		t.Errorf("two of one customer and one day have the numbers %s and %s, and all have %d; want the same and %d", a.customer, b.customer, len(numbers), len(old)-1)
	}

	// Who asks for her connections gets those that are still known, and the others have no name. Read page after page, none is left out.
	names := map[uuid.UUID]bool{}
	for w := (Which{Limit: 2}); ; {
		page, err := tr.Connections(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		for _, one := range page {
			names[one.ID] = one.Customer != nil
		}
		if len(page) < w.Limit {
			break
		}
		w.Before = &page[len(page)-1].Began
	}
	if len(names) != len(old)+len(known) {
		t.Errorf("the list has %d connections; want %d", len(names), len(old)+len(known))
	}
	for name, id := range known {
		if !names[id] {
			t.Errorf("%s: is forgotten too soon", name)
		}
	}
	for name, id := range old {
		if names[id] {
			t.Errorf("%s: still has a name", name)
		}
	}
	if hers, err := tr.Connections(ctx, Which{Customer: &ann, Limit: 20}); err != nil || len(hers) != len(known) {
		t.Errorf("she has %d connections, %v; want %d", len(hers), err, len(known))
	}
	// The computer still lets in who is connected.
	bound, err := p.ListBoundSessions(ctx, machine)
	if err != nil {
		t.Fatal(err)
	}
	var still bool
	for _, one := range bound {
		still = still || one.ID == known["open, and heard of now"]
	}
	if !still {
		t.Error("an open connection was cut")
	}
}

// It runs by itself as long as the service does.
func TestForget_RunsByItself(t *testing.T) {
	_, p, _, connect := traffic(t)
	id := connect(uuid.New())
	if _, err := p.pool.Exec(t.Context(), `UPDATE vpn_sessions SET created_at = now() - $2::interval WHERE id = $1`, id, KnownFor+48*time.Hour); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go ForgetEveryHour(ctx, p.pool, slog.New(slog.DiscardHandler))
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var gone bool
		if err := p.pool.QueryRow(t.Context(), `SELECT forgotten_at IS NOT NULL FROM vpn_sessions WHERE id = $1`, id).Scan(&gone); err != nil {
			t.Fatal(err)
		}
		if gone {
			return
		}
		if time.Now().After(end) {
			t.Fatal("not forgotten")
		}
	}
}

// A stop that was lifted after its number had been deleted: nobody asks for that one again. An account reads its own.
func TestForget_AStopThatHasEnded(t *testing.T) {
	_, p, _, _ := traffic(t)
	ctx, stops, admin := t.Context(), NewStops(p.pool), uuid.New()
	number := func(of string) uuid.UUID { return uuid.NewSHA1(uuid.NameSpaceOID, []byte(of)) }
	holds, old, fresh, account := number("holds"), number("old"), number("fresh"), uuid.New()
	for customer, ago := range map[uuid.UUID]time.Duration{holds: 0, old: KnownFor + time.Hour, fresh: KnownFor - time.Hour, account: 9 * KnownFor} {
		if _, err := stops.Stop(ctx, customer, admin, "spam"); err != nil {
			t.Fatal(err)
		}
		if customer == holds {
			continue
		}
		if found, _, err := NewEraser(p.pool).Erase(ctx, customer); err != nil || found {
			t.Fatalf("a stop that holds was erased: %v, %v", found, err)
		}
		if _, err := stops.Lift(ctx, customer, admin); err != nil {
			t.Fatal(err)
		}
		if _, err := p.pool.Exec(ctx, `UPDATE vpn_stops SET ended_at = now() - $2::interval WHERE customer_id = $1`, customer, ago); err != nil {
			t.Fatal(err)
		}
	}
	count := func(customer uuid.UUID) int {
		t.Helper()
		all, err := stops.All(ctx, customer)
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	running, stop := context.WithCancel(ctx)
	defer stop()
	go ForgetEveryHour(running, p.pool, slog.New(slog.DiscardHandler))
	for end := time.Now().Add(10 * time.Second); count(old) != 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the stop still says whose it was")
		}
	}
	if count(holds) != 1 || count(fresh) != 1 || count(account) != 1 {
		t.Errorf("%d stops that hold, %d from this month, %d of an account; want 1 of each", count(holds), count(fresh), count(account))
	}
	var all int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_stops WHERE reason = 'spam'`).Scan(&all); err != nil || all != 4 {
		t.Errorf("%d stops, %v; want 4: only the number goes", all, err)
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
		if _, err := p.pool.Exec(ctx, `INSERT INTO vpn_months (used, customer_id, ends_on, off_at, kind) VALUES (repeat($1, 64), $2, $3, now(), 'mac')`, used, m.customer, today.AddDate(0, 0, -m.ended)); err != nil {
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
	var said int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_months WHERE off_at IS NOT NULL AND kind = 'mac'`).Scan(&said); err != nil || said != 2 {
		t.Errorf("%d months say which device and since when it is off, %v; want the 2 of him", said, err)
	}
	if err := p.AddMonth(ctx, ann, strings.Repeat("a", 64), "", ""); err != nil {
		t.Fatal(err)
	}
	if until, err := p.PaidUntil(ctx, ann); err != nil || !until.IsZero() {
		t.Errorf("the used secret brings a month until %s, %v", until, err)
	}
}

// The month of the free share is never forgotten before it has ended, and the longest has 31 days.
func TestForget_TheFreeShareOfAMonthStaysCounted(t *testing.T) {
	if KnownFor < 31*24*time.Hour {
		t.Errorf("a connection is known for %s", KnownFor)
	}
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

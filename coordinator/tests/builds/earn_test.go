//go:build integration

package builds

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// A phone in the browser has no limit of time, so its Mac earns while it runs (docs/adr/0009,
// section 10): each slice of credit that the phone takes charges what was used until then, and the
// end charges the rest. Whatever is lost on the way, that is what one charge at the end would be.

// phone is a running one that the customer pays for.
type phone struct {
	*visit
	w      *world
	owner  user    // of its Mac
	order  string  // its build
	paid   balance // what the customer had before it
	earned int64   // and the owner
}

// phone starts one with the reference of a link of the customer.
func (w *world) phone(t *testing.T, reference string, m *mac) *phone {
	t.Helper()
	p := &phone{w: w, owner: m.owner, paid: w.balance(t, w.apiKey), earned: w.earned(t, m.owner)}
	p.visit = w.visit(t, reference)
	p.until("the app", func(_ bool, m map[string]any) bool { return m["t"] == "hello" })
	if err := w.billing.db.QueryRow(p.ctx, `SELECT build_id FROM credit_hold WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT 1`,
		workspace).Scan(&p.order); err != nil {
		t.Fatal(err)
	}
	return p
}

// earned is what the owner of a Mac reads of all his earnings.
func (w *world) earned(t *testing.T, owner user) int64 {
	t.Helper()
	var got struct {
		Earned struct {
			Amount int64 `json:"amount,string"`
		} `json:"earned"`
	}
	code, body := call(t, http.DefaultClient, "GET", w.billing.url()+"/v1/earnings/"+owner.id, w.serviceToken, "")
	if err := json.Unmarshal([]byte(body), &got); code != 200 || err != nil {
		t.Fatalf("earnings: %d %s", code, body)
	}
	return got.Earned.Amount
}

// share is what an owner earns with so many minutes.
func share(minutes int) int64 { return int64(minutes) * minute * 85 / 100 }

// change writes into the build of the phone, as build-gateway stores it.
func (p *phone) change(sql string, value any) {
	p.t.Helper()
	if _, err := p.w.gateway.db.Exec(p.ctx, `UPDATE build_gateway_builds SET `+sql+` WHERE id = $1`, p.order, value); err != nil {
		p.t.Fatal(err)
	}
}

// runs makes the phone be in its n-th minute, for forty seconds yet. Its machine began two minutes before that, which nobody pays.
// It is twenty seconds in it, because a slice counts until its Mac was last heard of, and that is up to ten seconds ago.
func (p *phone) runs(n int) {
	p.t.Helper()
	p.began(time.Duration(n+1)*time.Minute+20*time.Second, time.Duration(n-1)*time.Minute+20*time.Second)
}

// began says how long ago its machine began, and how long ago the phone showed its first picture.
func (p *phone) began(machine, picture time.Duration) {
	p.t.Helper()
	p.change(`record = jsonb_set(record, '{started_at}', to_jsonb(now() - $2::interval))`, machine)
	if _, err := p.w.gateway.db.Exec(p.ctx, `UPDATE build_gateway_demos SET picture_at = now() - $2::interval WHERE order_id = $1`, p.order, picture); err != nil {
		p.t.Fatal(err)
	}
}

// slice is the last one that build-gateway knows an answer to.
func (p *phone) slice() (n int) {
	p.t.Helper()
	if err := p.w.gateway.db.QueryRow(p.ctx, `SELECT coalesce((credit->>'slice')::int, 0) FROM build_gateway_builds WHERE id = $1`,
		p.order).Scan(&n); err != nil {
		p.t.Fatal(err)
	}
	return n
}

// takes waits for slice n, and reads on meanwhile as a page does. Then the customer has paid
// so many minutes, and the owner has earned with so many of them: the full ones.
func (p *phone) takes(n, used, earned int) {
	p.t.Helper()
	var next time.Time
	p.until(fmt.Sprintf("slice %d", n), func(bool, map[string]any) bool {
		if time.Now().Before(next) {
			return false
		}
		next = time.Now().Add(200 * time.Millisecond)
		return p.slice() == n
	})
	p.has(used, earned)
}

func (p *phone) has(used, earned int) {
	p.t.Helper()
	now := p.w.balance(p.t, p.w.apiKey)
	if paid := p.paid.Balance - now.Balance; paid != int64(used)*minute {
		p.t.Errorf("after %d minutes the customer has paid %d, want %d", used, paid, int64(used)*minute)
	}
	if got := p.w.earned(p.t, p.owner) - p.earned; got != share(earned) {
		p.t.Errorf("after %d minutes the owner has earned %d, want %d for %d", used, got, share(earned), earned)
	}
	p.ownerReads(p.t, used)
	var minutes, inParts int
	if err := p.w.billing.db.QueryRow(p.ctx, `SELECT h.earned_minutes, coalesce(sum(e.minutes), 0)
		FROM credit_hold h LEFT JOIN earning e USING (build_id) WHERE h.build_id = $1 AND h.closed_at IS NULL GROUP BY h.build_id`,
		p.order).Scan(&minutes, &inParts); err != nil || minutes != earned || inParts != earned {
		p.t.Errorf("after %d minutes the ledger has %d charged and %d in the earnings (%v), want %d", used, minutes, inParts, err, earned)
	}
}

// stops ends the phone as its visitor does, in its n-th minute.
func (p *phone) stops(n int) {
	p.t.Helper()
	p.runs(n)
	p.say(map[string]any{"t": "end"})
	if reason := p.ends(); reason != "ended_by_visitor" {
		p.t.Errorf("the end: reason %q", reason)
	}
}

// parts is how the ledger has charged the phone: minutes by the number of the slice, 0 for the end.
func (p *phone) parts() map[int]int {
	p.t.Helper()
	rows, err := p.w.billing.db.Query(context.Background(), `SELECT part, minutes FROM earning WHERE build_id = $1`, p.order)
	if err != nil {
		p.t.Fatal(err)
	}
	defer rows.Close()
	out := map[int]int{}
	for rows.Next() {
		var part, minutes int
		if err := rows.Scan(&part, &minutes); err != nil {
			p.t.Fatal(err)
		}
		out[part] = minutes
	}
	if err := rows.Err(); err != nil {
		p.t.Fatal(err)
	}
	return out
}

// charged checks the whole charge: as much as one at the end, whatever its parts are.
func (p *phone) charged(m *mac, minutes int, parts map[int]int) {
	p.t.Helper()
	if c := p.w.paidBy(p.t, p.w.customer, p.order, m); c.minutes != minutes || c.earned != share(minutes) {
		p.t.Errorf("charge of the phone = %+v, want %d minutes", c, minutes)
	}
	if got := p.parts(); fmt.Sprint(got) != fmt.Sprint(parts) {
		p.t.Errorf("minutes by slice = %v, want %v", got, parts)
	}
	if got := p.w.earned(p.t, p.owner) - p.earned; got != share(minutes) {
		p.t.Errorf("the owner has earned %d, want %d", got, share(minutes))
	}
	now := p.w.balance(p.t, p.w.apiKey)
	if now.Balance != p.paid.Balance-int64(minutes)*minute || now.Used != 0 {
		p.t.Errorf("the customer has %+v after %d minutes, and before %+v", now, minutes, p.paid)
	}
}

// Two phones of 25 minutes. Nobody knows the owner of the Mac while the first one runs, so
// it is charged at its end only. With the second one everything goes wrong once, and it earns the same.
func phoneEarns(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	id, reference := w.app(t, w.apiKey)
	w.paid(t, id, m)

	atOnce := w.phone(t, reference, m)
	w.providers.kill()
	for i, minute := range []int{6, 12, 18, 24} {
		atOnce.runs(minute)
		atOnce.takes(i+1, minute, 0)
	}
	w.providers.start(t, w.bin)
	atOnce.stops(25)
	atOnce.charged(m, 25, map[int]int{0: 25})

	// The owner is not known at first. The next slice makes up for it.
	p := w.phone(t, reference, m)
	w.providers.kill()
	p.runs(6)
	p.takes(1, 6, 0)
	w.providers.start(t, w.bin)
	p.runs(12)
	p.takes(2, 12, 11)

	// The question is lost.
	w.billing.kill()
	p.runs(18)
	asked := time.Now()
	p.until("a while without an answer", func(bool, map[string]any) bool { return time.Since(asked) > 5*time.Second })
	if n := p.slice(); n != 2 {
		t.Errorf("without billing-svc it has slice %d", n)
	}
	w.billing.start(t, w.bin)
	p.takes(3, 18, 17)

	// The answer is lost, so build-gateway asks again.
	p.change(`credit = credit || $2::jsonb`, `{"slice":2,"reserved_minutes":22,"earned_minutes":11}`)
	p.takes(3, 18, 17)
	// And the same question comes late, with a figure of its own.
	if code, body := call(t, http.DefaultClient, "POST", w.billing.url()+"/v1/credit/holds/"+p.order+"/extend", w.serviceToken,
		fmt.Sprintf(`{"workspace_id":%q,"slice":3,"minutes":30,"used_minutes":20,"provider_id":%q,"owner_user_id":%q,"ordered_by":%q}`,
			workspace, m.id, m.owner.id, w.customer.id)); code != 200 {
		t.Errorf("a slice for the second time: %d %s", code, body)
	}
	p.has(18, 17)

	p.runs(24)
	p.takes(4, 24, 23)
	p.stops(25)
	p.charged(m, 25, map[int]int{2: 11, 3: 6, 4: 6, 0: 2})

	// What a customer counted himself: 99 seconds from "Open" to "Pause", and he had the phone for 38 of them. That is one minute,
	// for him and for the owner of the Mac.
	short := w.phone(t, reference, m)
	short.began(99*time.Second, 38*time.Second)
	short.has(1, 0)
	short.say(map[string]any{"t": "end"})
	if reason := short.ends(); reason != "ended_by_visitor" {
		t.Errorf("the end: reason %q", reason)
	}
	short.charged(m, 1, map[int]int{0: 1})
}

// On his own Mac a phone costs nothing, and nobody earns: his credit is back while it runs, and
// its end changes nothing.
func phoneOnOwnMac(t *testing.T, w *world) {
	m := w.macOf(t, w.customer, 1)
	m.trust(t)
	m.start(t)
	id, reference := w.app(t, w.apiKey)
	w.free(t, id)

	p := w.phone(t, reference, m)
	p.runs(6)
	p.until("the hold closed", func(bool, map[string]any) bool {
		var closed bool
		if err := w.billing.db.QueryRow(p.ctx, `SELECT closed_at IS NOT NULL FROM credit_hold WHERE build_id = $1`, p.order).Scan(&closed); err != nil {
			t.Fatal(err)
		}
		return closed
	})
	p.runs(12)
	if now := w.balance(t, w.apiKey); now.Balance != p.paid.Balance || now.Available != p.paid.Balance || now.Used != 0 {
		t.Errorf("he has %+v while it runs, and before %+v", now, p.paid)
	}
	p.stops(13)
	w.free(t, p.order)
	if got := p.parts(); len(got) != 0 {
		t.Errorf("his own Mac earned: %v", got)
	}
	if now := w.balance(t, w.apiKey); now.Balance != p.paid.Balance || now.Used != 0 {
		t.Errorf("he has %+v after it, and before %+v", now, p.paid)
	}
}

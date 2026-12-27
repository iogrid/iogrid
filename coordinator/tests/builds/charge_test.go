//go:build integration

package builds

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// The credit of a workspace in billing-svc, from the grant to the charge (docs/adr/0004). Every
// other test here pays with it too: paid and free look into the ledger itself.

const (
	workspace        = "44444444-4444-4444-8444-444444444444" // the customer's
	foreignWorkspace = "55555555-5555-4555-8555-555555555555"
	ownWorkspace     = "66666666-6666-4666-8666-666666666666" // of ioGrid

	grid   = 1_000_000_000 // one GRID, in the unit of the ledger
	minute = grid / 2      // what one minute costs, on a Mac for either platform
)

// grant gives a workspace credit, as an operator does.
func (w *world) grant(t *testing.T, workspace string, amount int64) {
	t.Helper()
	r := random()
	id := r[:8] + "-" + r[8:12] + "-4" + r[13:16] + "-8" + r[17:20] + "-" + r[20:]
	if code, body := call(t, http.DefaultClient, "POST", w.billing.url()+"/v1/credit/grants", w.serviceToken,
		fmt.Sprintf(`{"id":%q,"workspace_id":%q,"amount":"%d","by":"a test","reason":"to build with"}`, id, workspace, amount)); code/100 != 2 {
		t.Fatalf("grant: %d %s", code, body)
	}
}

// balance is what a customer reads of his credit.
type balance struct {
	Balance   int64 `json:"balance,string"`
	Available int64 `json:"available,string"`
	Reserved  int64 `json:"reserved,string"`
	Used      int64 `json:"used,string"`
	Frozen    bool  `json:"frozen"`
}

func (w *world) balance(t *testing.T, key string) (b balance) {
	t.Helper()
	code, body := w.ask(t, key, "GET", "/credit", "")
	if err := json.Unmarshal([]byte(body), &b); code != 200 || err != nil {
		t.Fatalf("credit: %d %s", code, body)
	}
	return b
}

// charge is what the ledger holds about one build. The earning of a phone has parts.
type charge struct {
	closed              bool
	minutes, closes     int
	amount, earned      int64
	mac, owner, orderer string
}

func (w *world) charge(t *testing.T, build string) (c charge) {
	t.Helper()
	if err := w.billing.db.QueryRow(context.Background(), `
		SELECT h.closed_at IS NOT NULL, h.charged_minutes, h.price * h.charged_minutes, coalesce(h.provider_id::text, ''),
			(SELECT count(*) FROM credit_entry WHERE kind = 'close' AND reference = h.build_id),
			coalesce(string_agg(DISTINCT e.owner_user_id::text, ' '), ''), coalesce(string_agg(DISTINCT e.ordered_by::text, ' '), ''),
			coalesce(sum(e.amount), 0)::bigint
		FROM credit_hold h LEFT JOIN earning e USING (build_id) WHERE h.build_id = $1 GROUP BY h.build_id`, build).
		Scan(&c.closed, &c.minutes, &c.amount, &c.mac, &c.closes, &c.owner, &c.orderer, &c.earned); err != nil {
		t.Fatalf("the hold of %s: %v", build, err)
	}
	return c
}

// paid checks that the customer paid for the build, and that the owner of this Mac earned with it.
func (w *world) paid(t *testing.T, build string, m *mac) {
	t.Helper()
	w.paidBy(t, w.customer, build, m)
}

func (w *world) paidBy(t *testing.T, who user, build string, m *mac) charge {
	t.Helper()
	var c charge
	eventually(t, "the charge", func() bool { c = w.charge(t, build); return c.closed })
	if c.minutes < 1 || c.amount != int64(c.minutes)*minute || c.closes != 1 || c.mac != m.id ||
		c.owner != m.owner.id || c.orderer != who.id || c.earned <= 0 || c.earned >= c.amount {
		t.Errorf("charge of %s = %+v, want one from %s to the owner %s of %s", build, c, who.id, m.owner.id, m.id)
	}
	return c
}

// free checks that the build cost nothing and that nobody earned with it.
func (w *world) free(t *testing.T, build string) {
	t.Helper()
	var c charge
	eventually(t, "the end of the hold", func() bool { c = w.charge(t, build); return c.closed })
	if c != (charge{closed: true, closes: 1}) {
		t.Errorf("charge of %s = %+v, want none", build, c)
	}
}

// Without credit no build is taken, and the answer says what is missing. With it the most that
// the build can cost is reserved, and all of it comes back for one that never ran.
func noCredit(t *testing.T, w *world) {
	const order = `{"git_url":"https://example.com/app.git","git_ref":"main","build_command":"make","timeout_secs":120}`
	if had := w.balance(t, w.foreignKey); had != (balance{}) {
		t.Fatalf("a workspace that nobody gave credit has %+v", had)
	}
	code, body := w.ask(t, w.foreignKey, "POST", "", order)
	var no struct{ Error, Message, Needed, Available string }
	if err := json.Unmarshal([]byte(body), &no); code != 402 || err != nil || no.Error != "insufficient_credit" ||
		no.Needed != fmt.Sprint(2*minute) || no.Available != "0" || no.Message == "" {
		t.Fatalf("without credit: %d %s", code, body)
	}

	w.grant(t, foreignWorkspace, 2*minute)
	code, body = w.ask(t, w.foreignKey, "POST", "", order)
	var placed struct {
		BuildID string `json:"build_id"`
	}
	if err := json.Unmarshal([]byte(body), &placed); code != 202 || err != nil {
		t.Fatalf("with credit: %d %s", code, body)
	}
	if got := w.balance(t, w.foreignKey); got != (balance{Balance: 2 * minute, Reserved: 2 * minute}) {
		t.Errorf("while it waits: %+v", got)
	}
	// There is enough credit for one: the second is told to wait for it, not to pay.
	if code, body := w.ask(t, w.foreignKey, "POST", "", order); code != 429 || !strings.Contains(body, `"try_again_later"`) {
		t.Errorf("a second one with the same credit: %d %s", code, body)
	}
	if code, body := w.ask(t, w.foreignKey, "DELETE", "/"+placed.BuildID, ""); code != 202 {
		t.Fatalf("cancel: %d %s", code, body)
	}
	w.free(t, placed.BuildID)
	if got := w.balance(t, w.foreignKey); got != (balance{Balance: 2 * minute, Available: 2 * minute}) {
		t.Errorf("after the end: %+v", got)
	}
}

// billing-svc is away: nothing new is taken, what runs goes on to its end, and it is charged
// once when billing-svc is back, also when build-gateway was gone in the meantime.
func billingAway(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	r := w.tool(t, dir, nil, "--command", waits, "--no-results")
	vm, _ := m.vm(t, "a", code)
	id := r.id(t)

	w.billing.kill()
	key := random()
	if code, _, answer := w.order(t, key, "make"); code != 503 || !strings.Contains(answer, `"billing_unavailable"`) {
		t.Errorf("an order without billing-svc: %d %s", code, answer)
	}
	if code, body := w.ask(t, w.apiKey, "GET", "/credit", ""); code != 503 || !strings.Contains(body, `"billing_unavailable"`) {
		t.Errorf("the credit without billing-svc: %d %s", code, body)
	}
	write(t, vm, "go", "")
	r.exits(t, 0)
	m.switchOff()
	w.gateway.kill()
	w.gateway.start(t, w.bin)
	if c := w.charge(t, id); c.closed {
		t.Errorf("charged by nobody: %+v", c)
	}

	w.billing.start(t, w.bin)
	w.paid(t, id, m)
	status, placed, answer := w.order(t, key, "make")
	if status != 202 || placed == "" {
		t.Fatalf("the same order after it: %d %s", status, answer)
	}
	if status, again, answer := w.order(t, key, "make"); status != 202 || again != placed {
		t.Errorf("and again: %d %s", status, answer)
	}
	if status, body := w.ask(t, w.apiKey, "DELETE", "/"+placed, ""); status != 202 {
		t.Fatalf("cancel: %d %s", status, body)
	}
	w.free(t, placed)
}

// billing-svc is away when a Mac takes a build whose credit is reserved: no command runs before the
// credit is known to be good, the build is not lost by it, and it is charged once.
func handedOut(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	first := w.tool(t, dir, nil, "--command", waits, "--no-results")
	vm, _ := m.vm(t, "a", code)
	second := w.tool(t, dir, nil, "--command", "echo the second", "--no-results")
	second.says(t, "waiting: it waits for a free Mac")

	w.billing.kill()
	write(t, vm, "go", "")
	first.exits(t, 0)
	time.Sleep(20 * time.Second) // more than the Mac waits before it asks again
	if v := w.build(t, second.id(t)); v.Status != "queued" && v.Status != "dispatched" || strings.Contains(second.log.String(), "the second\n") {
		t.Errorf("started without an answer about its credit: %+v", v)
	}
	w.billing.start(t, w.bin)
	second.exits(t, 0)
	for _, r := range []*tool{first, second} {
		w.paid(t, r.id(t), m)
	}
}

// Who builds on his own Mac pays nobody.
func ownMac(t *testing.T, w *world) {
	m := w.macOf(t, w.customer, 1)
	m.trust(t)
	m.start(t)
	before := w.balance(t, w.apiKey)
	dir := t.TempDir()
	write(t, dir, "a", "his own code")
	r := w.tool(t, dir, nil, "--command", "echo done", "--no-results")
	r.exits(t, 0)
	w.free(t, r.id(t))
	if n := m.begun(t); n != 1 {
		t.Errorf("%d builds ran on his Mac, want 1", n)
	}
	if after := w.balance(t, w.apiKey); after.Balance != before.Balance {
		t.Errorf("balance = %+v, and before %+v", after, before)
	}
}

// A phone in the browser has no limit of time. It runs as long as its maker's credit pays for
// it: his balance goes down with each minute, the page is told when it runs low, and the phone
// ends in order when nothing is left.
func phoneUsesUp(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	reference := w.lastTwoMinutes(t, m)
	page := w.visit(t, reference)
	page.until("the app", func(_ bool, m map[string]any) bool { return m["t"] == "hello" })
	began := time.Now()
	eventually(t, "its first minute", func() bool { // it counts as soon as the relay has told that there is a picture
		got := w.balance(t, w.foreignKey)
		return got.Balance == minute && got.Used == minute
	})
	page.until("the warning", func(_ bool, m map[string]any) bool {
		if m["t"] != "warning" {
			return false
		}
		if left, _ := m["seconds"].(float64); m["reason"] != "no_credit" || left < 60 || left > 120 {
			t.Errorf("warning = %v", m)
		}
		return true
	})
	page.until("the second minute", func(bool, map[string]any) bool { return time.Since(began) > 70*time.Second })
	if got := w.balance(t, w.foreignKey); got.Balance != 0 {
		t.Errorf("in its second minute: %+v", got)
	}
	if reason := page.ends(); reason != "no_credit" {
		t.Errorf("the end: reason %q", reason)
	}
	// It ends in the round after its last minute, never before.
	if ran := time.Since(began); ran < 80*time.Second || ran > 2*time.Minute+30*time.Second {
		t.Errorf("two minutes were paid, and it ran %s", ran.Round(time.Second))
	}

	w.twoMinutesPaid(t, m)

	// The next one does not start, and its page says why.
	if reason := w.visit(t, reference).ends(); reason != "no_credit" {
		t.Errorf("a phone without credit ends with %q", reason)
	}
}

// billing-svc has said that nothing is left, then it is away, and build-gateway starts again: the
// answer still holds, so the phone ends with its paid minutes instead of running on without an
// answer (docs/adr/0004). It is charged once, when billing-svc is back.
func phoneWhileBillingIsAway(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	page := w.visit(t, w.lastTwoMinutes(t, m))
	page.until("the app", func(_ bool, m map[string]any) bool { return m["t"] == "hello" })
	began := time.Now()
	// Without this answer the phone would run on for a while, and rightly (TestQuota_AwayForAWhile).
	page.until("the answer that nothing is left", func(_ bool, m map[string]any) bool {
		return m["t"] == "warning" && m["reason"] == "no_credit"
	})
	w.billing.kill()
	// The books of the cases after this one need the ledger, also when this
	// one fails.
	back := sync.OnceFunc(func() { w.billing.start(t, w.bin) })
	defer back()
	w.gateway.kill()
	w.gateway.start(t, w.bin)
	if reason := page.ends(); reason != "no_credit" {
		t.Errorf("the end: reason %q", reason)
	}
	if after := time.Since(began); after < 90*time.Second || after > 150*time.Second {
		t.Errorf("two minutes were paid, and it ran %s", after.Round(time.Second))
	}
	back()
	w.twoMinutesPaid(t, m)
}

// lastTwoMinutes builds an app and gives its link: what is left on the account of who made it pays
// a phone for two minutes.
func (w *world) lastTwoMinutes(t *testing.T, m *mac) (reference string) {
	t.Helper()
	w.grant(t, foreignWorkspace, 3*minute-w.balance(t, w.foreignKey).Balance)
	app, reference := w.app(t, w.foreignKey)
	if c := w.paidBy(t, w.foreigner, app, m); c.minutes != 1 {
		t.Fatalf("a build of at most one minute was charged %+v", c)
	}
	if got := w.balance(t, w.foreignKey); got != (balance{Balance: 2 * minute, Available: 2 * minute}) {
		t.Fatalf("before the phone: %+v", got)
	}
	return reference
}

// app builds one with the key of a customer in at most a minute, and gives its link.
func (w *world) app(t *testing.T, key string) (id, reference string) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "Shop/main.swift", "the app")
	r := w.tool(t, dir, []string{"IOGRID_API_KEY=" + key}, "--timeout", "1m", "--result", "build/*.app", "--command",
		"mkdir -p build/Shop.app; echo '<plist>iPhoneSimulator</plist>' > build/Shop.app/Info.plist; echo app > build/Shop.app/Shop")
	r.exits(t, 0)
	id = r.id(t)
	var link struct{ URL string }
	code, body := w.ask(t, key, "POST", "/"+id+"/demo-links", "")
	if err := json.Unmarshal([]byte(body), &link); code != 201 || err != nil {
		t.Fatalf("link: %d %s", code, body)
	}
	_, reference, _ = strings.Cut(link.URL, "#")
	return id, reference
}

// twoMinutesPaid checks that the last order was charged those two minutes and nothing is left.
func (w *world) twoMinutesPaid(t *testing.T, m *mac) {
	t.Helper()
	var order string
	if err := w.billing.db.QueryRow(context.Background(), `SELECT build_id FROM credit_hold WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT 1`,
		foreignWorkspace).Scan(&order); err != nil {
		t.Fatal(err)
	}
	if c := w.paidBy(t, w.foreigner, order, m); c.minutes != 2 {
		t.Errorf("charge of the phone = %+v, want two minutes", c)
	}
	if got := w.balance(t, w.foreignKey); got != (balance{}) {
		t.Errorf("after the phone: %+v", got)
	}
}

// books checks what the other tests of a part left behind: nothing is held any more, what was granted and
// not charged is available, a day of what is kept for a phone is charged once, every customer reads the
// charge of his build as it stands in the ledger, and there is nothing that a person must look at.
func books(t *testing.T, w *world) {
	ctx := context.Background()
	open := ""
	defer func() {
		if open != "" {
			t.Errorf("still held for: %s", open)
		}
	}()
	eventually(t, "the end of every hold", func() bool {
		if err := w.billing.db.QueryRow(ctx, `SELECT coalesce(string_agg(build_id, ' '), '') FROM credit_hold WHERE closed_at IS NULL`).
			Scan(&open); err != nil {
			t.Fatal(err)
		}
		return open == ""
	})
	for _, id := range []string{workspace, foreignWorkspace} {
		var available, reserved, granted, charged, storage, days int64
		if err := w.billing.db.QueryRow(ctx, `SELECT coalesce(sum(available), 0)::bigint, coalesce(sum(reserved), 0)::bigint,
				(SELECT coalesce(sum(available), 0)::bigint FROM credit_entry WHERE kind = 'grant' AND workspace_id = $1),
				(SELECT coalesce(sum(price * (charged_minutes - charged_low) + low_price * charged_low), 0)::bigint
				   FROM credit_hold WHERE workspace_id = $1),
				(SELECT coalesce(-sum(available), 0)::bigint FROM credit_entry WHERE kind = 'storage' AND workspace_id = $1),
				(SELECT count(DISTINCT reference) FROM credit_entry WHERE kind = 'storage' AND workspace_id = $1)
			FROM credit_account WHERE workspace_id = $1`, id).Scan(&available, &reserved, &granted, &charged, &storage, &days); err != nil {
			t.Fatal(err)
		}
		// Not every part has a case that charges the foreign workspace.
		if reserved != 0 || available != granted-charged-storage || charged == 0 && id == workspace {
			t.Errorf("workspace %s: %d available and %d reserved, after %d granted, %d charged for minutes and %d for storage",
				id, available, reserved, granted, charged, storage)
		}
		// The made-up devices save much less than one GB.
		if storage != days*grid/10 {
			t.Errorf("workspace %s: %d charged for storage, on %d days of a phone", id, storage, days)
		}
	}
	rows, err := w.billing.db.Query(ctx, `SELECT build_id, charged_minutes, phone_id <> '' FROM credit_hold WHERE workspace_id = $1 AND kind = 'build'`, workspace)
	if err != nil {
		t.Fatal(err)
	}
	charged, phones := map[string]int{}, map[string]bool{}
	for rows.Next() {
		var id string
		var minutes int
		var phone bool
		if err := rows.Scan(&id, &minutes, &phone); err != nil {
			t.Fatal(err)
		}
		charged[id], phones[id] = minutes, phone
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for id, minutes := range charged {
		// build-gateway writes it down after the ledger.
		see := w.build
		if phones[id] {
			see = w.opening
		}
		eventually(t, "the charge of "+id+" in the customer's view", func() bool {
			c := see(t, id).Credit
			return !c.Open && c.ChargedMinutes == minutes
		})
	}
	var alarms string
	if err := w.billing.db.QueryRow(ctx, `SELECT coalesce(string_agg(kind || ' ' || reference || ': ' || text, E'\n'), '') FROM alarm`).
		Scan(&alarms); err != nil {
		t.Fatal(err)
	}
	if alarms != "" {
		t.Errorf("alarms:\n%s", alarms)
	}
}

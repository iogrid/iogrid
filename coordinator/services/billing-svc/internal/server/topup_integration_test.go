//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/pingtest"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping/wire"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

// testDatabase is a ledger on a real database.
func testDatabase(t *testing.T) (*ledger.Ledger, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	if err := shareddb.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return ledger.New(pool, ledger.Limits{GrantMax: 1000 * ledger.Grid, GrantsPerDay: 1_000_000 * ledger.Grid, BookedPerDay: 1_000_000 * ledger.Grid}), pool
}

// One order is 10 GRID at least, and at most what stands beside the price. ioGrid says so
// itself: Ping is never asked for anything else.
func TestHowMuchOneOrderMayHave(t *testing.T) {
	l, pool := testDatabase(t)
	gateway, shop, _ := shopAndFiles(t, l)
	d := &CreditDeps{ServiceToken: "token", Ledger: l, Ping: shop}
	most := func(units int) {
		t.Helper()
		if _, err := pool.Exec(context.Background(), `UPDATE price SET most = $1 WHERE item = 'grid'`, units); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { most(1000) })
	order := func(id uuid.UUID, units, want int) map[string]any {
		t.Helper()
		w := asService(d, "POST", "/v1/credit/topups", `{"id":"`+id.String()+`","workspace_id":"`+id.String()+`","units":`+strconv.Itoa(units)+`,"by":"somebody"}`)
		got := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != want {
			t.Fatalf("an order of %d: %d %s, want %d", units, w.Code, w.Body, want)
		}
		return got
	}
	refused := func(id uuid.UUID, units int, sentence string) {
		t.Helper()
		calls := len(gateway.Calls())
		if got := order(id, units, 400); got["code"] != "amount_not_sold" || got["message"] != sentence {
			t.Errorf("an order of %d: %v", units, got)
		}
		if asked := gateway.Calls()[calls:]; len(asked) != 0 {
			t.Errorf("an order of %d: Ping was asked: %v", units, asked)
		}
		var rows int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM topup WHERE id = $1`, id).Scan(&rows); err != nil || rows != 0 {
			t.Errorf("an order of %d stands in %d rows, %v", units, rows, err)
		}
	}

	for _, units := range []int{-10, 0, 9, 1001, 1 << 40} {
		refused(uuid.New(), units, "One purchase is a whole number of GRID from 10 to 1000. Nothing was charged. You can buy as often as you like.")
	}
	corrected, large := uuid.New(), uuid.New()
	refused(corrected, 9, "One purchase is a whole number of GRID from 10 to 1000. Nothing was charged. You can buy as often as you like.")
	order(corrected, 10, 200) // the same page, with another number
	first := order(large, 1000, 200)

	// The row alone decides: no program is built again. What somebody ordered before stays.
	most(20)
	list := map[string]any{}
	w := asService(d, "GET", "/v1/credit/accounts/"+large.String()+"/topups", "")
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || list["min_units"] != 10.0 || list["max_units"] != 20.0 {
		t.Errorf("what is sold now: %s, %v", w.Body, err)
	}
	refused(uuid.New(), 21, "One purchase is a whole number of GRID from 10 to 20. Nothing was charged. You can buy as often as you like.")
	order(uuid.New(), 20, 200)
	if again := order(large, 1000, 200); again["pay_at"] != first["pay_at"] || again["pay_at"] == nil {
		t.Errorf("an order from before is %v, and was %v", again, first)
	}
}

// What gateway-bff gets to read about top-ups, call by call, on a real database.
func TestTheAnswersAboutTopUps(t *testing.T) {
	l, pool := testDatabase(t)
	gateway, shop, dir := shopAndFiles(t, l)
	d := &CreditDeps{ServiceToken: "token", Ledger: l, Ping: shop}

	call := func(method, path, body string, want int, wantBody map[string]any) map[string]any {
		t.Helper()
		w := asService(d, method, path, body)
		got := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, want)
		}
		for name, v := range wantBody {
			if got[name] != v {
				t.Errorf("%s %s: %s is %v, want %v (%s)", method, path, name, got[name], v, w.Body)
			}
		}
		return got
	}
	newest := func(list map[string]any, name string) map[string]any {
		t.Helper()
		all, _ := list[name].([]any)
		if len(all) == 0 {
			t.Fatalf("no %s in %v", name, list)
		}
		return all[0].(map[string]any)
	}
	tell := func(e pingtest.Event) {
		t.Helper()
		if w := tellService(d, http.Header{}, nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("no message at all: %d", w.Code)
		}
		header, body := gateway.Message(e)
		if w := tellService(d, header, body); w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Fatalf("a message of Ping: %d %s", w.Code, w.Body)
		}
	}

	ws, id := uuid.NewString(), uuid.NewString()
	account := "/v1/credit/accounts/" + ws
	balance := account + "/balance"
	if w := asService(d, "GET", balance, ""); w.Code != 200 ||
		w.Body.String() != `{"available":"0","reserved":"0","frozen":false,"price_per_minute":"500000000","low":true,"lines":[]}`+"\n" {
		t.Errorf("the balance of a workspace that nobody here has heard of: %d %s", w.Code, w.Body)
	}
	call("GET", "/v1/credit/accounts/me/balance", "", 400, nil)
	list := account + "/topups"
	order := func(id string, units int) string {
		return `{"id":"` + id + `","workspace_id":"` + ws + `","units":` + strconv.Itoa(units) + `,"by":"somebody"}`
	}
	// Nobody has to be let in first: a workspace that nobody here has heard of may buy.
	call("GET", list, "", 200, map[string]any{"sells": true, "broken": false, "unit": "1000000000", "unit_price": 8.0, "currency": "USD",
		"unit_minutes": 2.0, "min_units": 10.0, "max_units": 1000.0})
	top := call("POST", "/v1/credit/topups", order(id, 25), 200, map[string]any{"id": id, "state": "waiting", "amount": "25000000000", "price": 200.0,
		"currency": "USD", "added": "0"})
	if at, _ := top["pay_at"].(string); at != "https://pay.example.com/"+gateway.IDs()[0] || top["receipt"] != nil {
		t.Errorf("to pay at %q, with the receipt %v", at, top["receipt"])
	}
	call("POST", "/v1/credit/topups", order(id, 25), 200, map[string]any{"pay_at": top["pay_at"]})
	call("POST", "/v1/credit/topups", order(id, 30), 409, map[string]any{"code": "other_content"})

	tell(gateway.Pay(gateway.IDs()[0]))
	if one := newest(call("GET", list, "", 200, nil), "topups"); one["state"] != "added" || one["added"] != "25000000000" || one["taken_back"] != "0" || one["pay_at"] != nil ||
		one["receipt"] != top["pay_at"] {
		t.Errorf("after the payment: %v", one)
	}
	line := newest(call("GET", balance, "", 200, map[string]any{"available": "25000000000", "reserved": "0", "price_per_minute": "500000000", "low": true}), "lines")
	if at, err := time.Parse(time.RFC3339, line["at"].(string)); err != nil || time.Since(at) > time.Minute ||
		line["kind"] != "topup" || line["topup"] != id || line["amount"] != "25000000000" || line["test"] != nil || line["minutes"] != nil || line["phone"] != nil {
		t.Errorf("the line of the payment: %v", line)
	}
	tell(gateway.Change(gateway.IDs()[0], func(p *pingtest.Payment) { p.Receipts[0].RefundedQuantity = new(15) }))
	if one := newest(call("GET", list, "", 200, nil), "topups"); one["state"] != "added" || one["added"] != "10000000000" || one["taken_back"] != "15000000000" {
		t.Errorf("after a part of it went back: %v", one)
	}

	// Two that need a person: one that he books, and one that he closes.
	for range 2 {
		call("POST", "/v1/credit/topups", order(uuid.NewString(), 10), 200, nil)
	}
	ids := gateway.IDs()
	tell(gateway.PayWrong(ids[2]))
	wrong := newest(call("GET", "/v1/credit/receipts", "", 200, map[string]any{"all": 1.0, "next": ""}), "receipts")
	for name, want := range map[string]any{
		"state": "operator", "may_book": false, "may_close": true, "receipt": false, "token": "GRID", "decimals": 9.0, "amount": "1500000000",
		"payer_check": "clear", "payment_id": ids[2], "workspace_id": ws, "topup_known": false, "why": "small", "transfers": 1.0, "may_send_back": true,
		"credit": "0", "test": false,
		"day": time.Now().UTC().Format(time.DateOnly), "transaction": gateway.Get(ids[2]).Unmatched[0].ExternalReference,
	} {
		if wrong[name] != want {
			t.Errorf("less than the price: %s is %v, want %v", name, wrong[name], want)
		}
	}
	path := func(receipt map[string]any, what string) string {
		return "/v1/credit/receipts/" + strconv.Itoa(int(receipt["id"].(float64))) + "/" + what
	}
	const said = `"by":"an operator","reason":"looked at it"`
	call("POST", path(wrong, "book"), `{`+said+`,"workspace_id":"`+ws+`"}`, 409, map[string]any{"code": "not_possible"})
	call("POST", path(wrong, "close"), `{`+said+`,"sent_back":true,"transfers":2}`, 409, map[string]any{"code": "not_possible"})
	for range 2 { // the same press, repeated after a lost answer
		call("POST", path(wrong, "close"), `{`+said+`,"sent_back":true,"transfers":1}`, 200, nil)
	}
	call("POST", path(wrong, "close"), `{"by":"another","reason":"x","sent_back":true,"transfers":1}`, 409, map[string]any{"code": "already_handled"})
	call("POST", path(wrong, "close"), `{`+said+`,"sent_back":false,"transfers":1}`, 409, map[string]any{"code": "already_handled"})

	if _, err := pool.Exec(t.Context(), `DELETE FROM topup WHERE payment_id = $1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	tell(gateway.Pay(ids[1]))
	lost := newest(call("GET", "/v1/credit/receipts", "", 200, nil), "receipts")
	if lost["may_book"] != true || lost["topup_known"] != false || lost["workspace_id"] != ws || lost["receipt"] != true || lost["credit"] != "10000000000" {
		t.Errorf("a receipt without a top-up: %v", lost)
	}
	call("POST", path(lost, "book"), `{`+said+`,"workspace_id":"`+uuid.NewString()+`"}`, 404, map[string]any{"code": "unknown_workspace"})
	other := uuid.NewString()
	call("POST", "/v1/credit/grants", `{"id":"`+uuid.NewString()+`","workspace_id":"`+other+`","amount":"1","by":"x","reason":"x"}`, 200, nil)
	for range 2 {
		call("POST", path(lost, "book"), `{`+said+`,"workspace_id":"`+ws+`"}`, 200, nil)
	}
	call("POST", path(lost, "book"), `{`+said+`,"workspace_id":"`+other+`"}`, 409, map[string]any{"code": "already_handled"})
	call("POST", path(lost, "close"), `{`+said+`,"sent_back":true,"transfers":1}`, 409, map[string]any{"code": "already_handled"})
	var has int64
	if err := pool.QueryRow(t.Context(), `SELECT available FROM credit_account WHERE workspace_id = $1`, ws).Scan(&has); err != nil || has != 20*ledger.Grid {
		t.Errorf("the workspace has %d, %v", has, err)
	}
	call("POST", "/v1/credit/receipts/999999/book", `{`+said+`,"workspace_id":"`+ws+`"}`, 404, map[string]any{"code": "unknown_money"})
	if left := call("GET", "/v1/credit/receipts", "", 200, nil)["receipts"].([]any); len(left) != 0 {
		t.Errorf("still waiting: %v", left)
	}

	// More than one page of them.
	call("POST", "/v1/credit/topups", order(uuid.NewString(), 10), 200, nil)
	ids = gateway.IDs()
	tell(gateway.Change(ids[3], func(p *pingtest.Payment) {
		for i := range ledger.FromPingPage + 1 {
			p.Receipts = append(p.Receipts, wire.Receipt{
				Money: wire.Money{ID: fmt.Sprint("rcp_", i), ReceivedAt: new(time.Now()), ExternalReference: fmt.Sprint("tx_", i), Simulated: new(false)},
				Kind:  "expected", Currency: "USD", Quantity: 1, UnitMinor: 8, PaidMinor: 8, RefundedQuantity: new(0),
			})
		}
	}))
	first := call("GET", "/v1/credit/receipts", "", 200, map[string]any{"all": float64(ledger.FromPingPage + 1)})
	next, _ := first["next"].(string)
	second := call("GET", "/v1/credit/receipts?after="+url.QueryEscape(next), "", 200, map[string]any{"all": float64(ledger.FromPingPage + 1), "next": ""})
	if a, b := len(first["receipts"].([]any)), len(second["receipts"].([]any)); next == "" || a != ledger.FromPingPage || b != 1 {
		t.Errorf("%d entries on the first page, %d on the second, which is %q", a, b, next)
	}
	call("GET", "/v1/credit/receipts?after=x", "", 404, map[string]any{"code": "unknown_money"})

	// Ping answers, but not in time. Whoever waits for us has not gone away by then.
	if d.pingTime < time.Second || d.pingTime > 9*time.Second {
		t.Errorf("a message may take %s", d.pingTime)
	}
	usual := d.pingTime
	d.pingTime = 100 * time.Millisecond
	gateway.Instead(func(_ http.ResponseWriter, r *http.Request) bool {
		_, _ = io.Copy(io.Discard, r.Body) // else nobody notices that we went away
		<-r.Context().Done()
		return true
	})
	header, body := gateway.Message(pingtest.Event{Payment: gateway.Get(ids[3])})
	start := time.Now()
	if w := tellService(d, header, body); w.Code != http.StatusServiceUnavailable || time.Since(start) > 2*time.Second {
		t.Errorf("a message that takes too long: %d after %s", w.Code, time.Since(start))
	}
	start = time.Now()
	call("POST", "/v1/credit/topups", order(uuid.NewString(), 10), 503, nil)
	if time.Since(start) > 2*time.Second {
		t.Errorf("an order that takes too long: after %s", time.Since(start))
	}
	d.pingTime = usual
	gateway.Instead(nil)

	// A file of the connection is gone. The page says so, and sends nobody to pay.
	end := func() {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `UPDATE topup SET asked_at = NULL, expires_at = now()`); err != nil {
			t.Fatal(err)
		}
	}
	end()
	waits := call("POST", "/v1/credit/topups", order(uuid.NewString(), 10), 200, map[string]any{"state": "waiting"})
	key, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "token"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if one := newest(call("GET", list, "", 200, map[string]any{"sells": false, "broken": true}), "topups"); one["id"] != waits["id"] || one["pay_at"] != nil || one["state"] != "waiting" {
		t.Errorf("without the key: %v", one)
	}
	call("POST", "/v1/credit/topups", order(uuid.NewString(), 10), 404, map[string]any{"code": "not_connected"})
	if err := os.WriteFile(filepath.Join(dir, "token"), key, 0o600); err != nil {
		t.Fatal(err)
	}

	// Nobody is sent to pay what he pays right now, or what is over and nobody has told us.
	payable := func(what, state string, want bool) {
		t.Helper()
		if one := newest(call("GET", list, "", 200, nil), "topups"); one["id"] != waits["id"] || one["state"] != state || (one["pay_at"] != nil) != want {
			t.Errorf("%s: %v", what, one)
		}
	}
	ids = gateway.IDs()
	payable("it is open", "waiting", true)
	tell(gateway.Change(ids[len(ids)-1], func(p *pingtest.Payment) { p.Status = "processing" }))
	payable("he pays right now", "checking", false)
	tell(gateway.Change(ids[len(ids)-1], func(p *pingtest.Payment) { p.Status = "open" }))
	payable("it is open again", "waiting", true)
	end()
	payable("its time is over", "waiting", false)

	// Ping is away, and then the connection is.
	gateway.Instead(func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(http.StatusBadGateway); return true })
	call("POST", "/v1/credit/topups", order(uuid.NewString(), 10), 503, map[string]any{"code": "billing_unavailable"})
	d.Ping = ping.NewShop(ping.Settings{}, l, nil)
	call("POST", "/v1/credit/topups", order(uuid.NewString(), 10), 404, map[string]any{"code": "not_connected"})
	if last := call("GET", list, "", 200, map[string]any{"sells": false, "broken": false}); len(last["topups"].([]any)) == 0 {
		t.Error("the top-ups of before are gone with the connection")
	}
}

// A payment is made and its message is lost: the page asks about it when its buyer is back.
func TestTheBuyerIsBack(t *testing.T) {
	l, _ := testDatabase(t)
	gateway, shop := shopWith(t, l)
	d := &CreditDeps{ServiceToken: "token", Ledger: l, Ping: shop}
	ws, id := uuid.NewString(), uuid.NewString()
	if w := asService(d, "POST", "/v1/credit/topups", `{"id":"`+id+`","workspace_id":"`+ws+`","units":10,"by":"somebody"}`); w.Code != 200 {
		t.Fatalf("the order: %d %s", w.Code, w.Body)
	}
	gateway.Pay(gateway.IDs()[0], pingtest.NoWallet)
	see := func(workspace, returned string) string {
		t.Helper()
		var got struct {
			TopUps []struct{ State, Added string } `json:"topups"`
		}
		w := asService(d, "GET", "/v1/credit/accounts/"+workspace+"/topups?returned="+returned, "")
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if len(got.TopUps) == 0 {
			return "nothing"
		}
		return got.TopUps[0].State + " " + got.TopUps[0].Added
	}
	if got := see(uuid.NewString(), id); got != "nothing" {
		t.Errorf("another workspace sees %s", got)
	}
	for _, foreign := range []string{"", uuid.NewString()} {
		if got := see(ws, foreign); got != "waiting 0" {
			t.Errorf("with %q in the address: %s", foreign, got)
		}
	}
	for range 3 {
		if got := see(ws, id); got != "added 10000000000" {
			t.Errorf("with his own top-up in the address: %s", got)
		}
	}
	if w := asService(d, "GET", "/v1/credit/accounts/"+ws+"/topups?returned=paid", ""); w.Code != http.StatusBadRequest {
		t.Errorf("no id: %d %s", w.Code, w.Body)
	}
}

// The same buyer is back where nobody is signed in: the two ids of the address name his order.
func TestWhatBecameOfAPaymentWithoutASignIn(t *testing.T) {
	l, _ := testDatabase(t)
	gateway, shop := shopWith(t, l)
	d := &CreditDeps{ServiceToken: "token", Ledger: l, Ping: shop}
	ws, id := uuid.NewString(), uuid.NewString()
	order := func(id string) {
		t.Helper()
		if w := asService(d, "POST", "/v1/credit/topups", `{"id":"`+id+`","workspace_id":"`+ws+`","units":11,"by":"somebody"}`); w.Code != 200 {
			t.Fatalf("the order: %d %s", w.Code, w.Body)
		}
	}
	see := func(workspace, id string, code int, want string) {
		t.Helper()
		w := asService(d, "GET", "/v1/credit/accounts/"+workspace+"/topups/"+id, "")
		if got := strings.TrimSpace(w.Body.String()); w.Code != code || want != "" && got != want {
			t.Errorf("%s of %s: %d %s, want %d %s", id, workspace, w.Code, got, code, want)
		}
	}
	order(id)
	gateway.Pay(gateway.IDs()[0], pingtest.NoWallet)
	see(ws, id, 200, `{"state":"added","amount":"11000000000"}`)
	see(ws, uuid.NewString(), 404, "")
	see(uuid.NewString(), id, 404, "")
	see(ws, "paid", 400, "")
	see("mine", id, 400, "")

	id = uuid.NewString()
	order(id)
	see(ws, id, 200, `{"state":"waiting","amount":"11000000000"}`)
}

// The page says before the press what Ping's page will say: the words are the same, and it
// knows whether money moves.
func TestBothPagesNameTheSameBalance(t *testing.T) {
	l, _ := testDatabase(t)
	gateway, shop := shopWith(t, l)
	d := &CreditDeps{ServiceToken: "token", Ledger: l, Ping: shop}
	ws, id := uuid.NewString(), uuid.NewString()
	see := func() (got struct {
		Label  string
		Test   *bool
		TopUps []struct{ State string } `json:"topups"`
	}) {
		t.Helper()
		if w := asService(d, "GET", "/v1/credit/accounts/"+ws+"/topups", ""); json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return got
	}
	before := see()
	if w := asService(d, "POST", "/v1/credit/topups", `{"id":"`+id+`","workspace_id":"`+ws+`","units":10,"by":"somebody"}`); w.Code != 200 {
		t.Fatalf("the order: %d %s", w.Code, w.Body)
	}
	if told := gateway.Asked(gateway.IDs()[0]).BuyerLabel; told != before.Label || len(told) > 60 || strings.Contains(strings.ToLower(told), "your") {
		t.Errorf("our page says %q, and Ping's page %q", before.Label, told)
	}
	if before.Test == nil || *before.Test != shop.Test() {
		t.Errorf("a test: %v, want %v", before.Test, shop.Test())
	}

	for _, c := range []struct {
		id, body string
		code     int
		answer   string
	}{
		{"x", `{"workspace_id":"` + ws + `"}`, 400, ""},
		{id, `{}`, 400, ""},
		{id, `{"workspace_id":"` + uuid.NewString() + `"}`, 200, `{"canceled":false}`},
		{id, `{"workspace_id":"` + ws + `"}`, 200, `{"canceled":true}`},
	} {
		w := asService(d, "POST", "/v1/credit/topups/"+c.id+"/cancel", c.body)
		if w.Code != c.code || c.answer != "" && strings.TrimSpace(w.Body.String()) != c.answer {
			t.Errorf("cancel %s %s: %d %s", c.id, c.body, w.Code, w.Body)
		}
	}
	if got := see(); len(got.TopUps) != 1 || got.TopUps[0].State != "given_up" {
		t.Errorf("after that: %+v", got)
	}
}

// How each payment can end, as the page gets to read it. The address that the buyer comes back
// to says nothing about it, so this is all that the page knows.
func TestHowAPaymentEnds(t *testing.T) {
	l, pool := testDatabase(t)
	gateway, shop := shopWith(t, l)
	d := &CreditDeps{ServiceToken: "token", Ledger: l, Ping: shop}
	tell := func(e pingtest.Event) {
		t.Helper()
		header, body := gateway.Message(e)
		if w := tellService(d, header, body); w.Code != http.StatusNoContent {
			t.Fatalf("a message of Ping: %d %s", w.Code, w.Body)
		}
	}
	for _, c := range []struct {
		name   string
		do     func(id string)
		state  string
		grid   int64
		marked string // the one mark that it has
	}{
		{"nobody has paid yet", func(string) {}, "waiting", 0, ""},
		{"he pays right now", func(id string) {
			tell(gateway.Change(id, func(p *pingtest.Payment) { p.Status = "processing" }))
		}, "checking", 0, ""},
		{"paid", func(id string) { tell(gateway.Pay(id, pingtest.NoWallet)) }, "added", 10, ""},
		{"paid, and told three times", func(id string) {
			e := gateway.Pay(id, pingtest.NoWallet)
			tell(e)
			tell(e)
			tell(e)
		}, "added", 10, ""},
		{"a test payment", func(id string) { tell(gateway.Pay(id, pingtest.Played)) }, "added", 10, "test"},
		{"its time ran out", func(id string) { tell(gateway.Expire(id)) }, "expired", 0, ""},
		{"given up", func(id string) {
			tell(gateway.Change(id, func(p *pingtest.Payment) { p.Status = "canceled" }))
		}, "given_up", 0, ""},
		{"paid late", func(id string) {
			tell(gateway.Expire(id))
			tell(gateway.Pay(id, pingtest.NoWallet))
		}, "added", 10, "late"},
		{"paid twice", func(id string) {
			tell(gateway.Pay(id, pingtest.NoWallet))
			tell(gateway.Pay(id, pingtest.NoWallet))
		}, "added", 20, "twice"},
		{"another amount", func(id string) {
			tell(gateway.Pay(id, pingtest.NoWallet, func(r *wire.Receipt) { r.Quantity, r.PaidMinor = 9, 72 }))
		}, "help", 0, "wrong"},
		{"too little for anything", func(id string) { tell(gateway.PayWrong(id)) }, "help", 0, "wrong"},
		{"a test payment of another amount", func(id string) {
			tell(gateway.PayWrong(id, func(u *wire.Unmatched) { u.Simulated = new(true) }))
		}, "help", 0, "wrong"},
	} {
		ws, id := uuid.NewString(), uuid.NewString()
		if w := asService(d, "POST", "/v1/credit/topups", `{"id":"`+id+`","workspace_id":"`+ws+`","units":10,"by":"somebody"}`); w.Code != 200 {
			t.Fatalf("%s: the order: %d %s", c.name, w.Code, w.Body)
		}
		all := gateway.IDs()
		c.do(all[len(all)-1])
		var got struct {
			TopUps []map[string]any `json:"topups"`
		}
		if w := asService(d, "GET", "/v1/credit/accounts/"+ws+"/topups", ""); json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.TopUps) != 1 {
			t.Fatalf("%s: %d %s", c.name, w.Code, w.Body)
		}
		one := got.TopUps[0]
		if one["state"] != c.state || one["added"] != strconv.FormatInt(c.grid*ledger.Grid, 10) || (one["pay_at"] != nil) != (c.state == "waiting") {
			t.Errorf("%s: %v", c.name, one)
		}
		for _, mark := range []string{"wrong", "late", "twice", "test"} {
			if on, _ := one[mark].(bool); on != (mark == c.marked) {
				t.Errorf("%s: %q is %v", c.name, mark, one[mark])
			}
		}
		var has int64
		if err := pool.QueryRow(t.Context(), `SELECT coalesce(max(available), 0) FROM credit_account WHERE workspace_id = $1`, ws).Scan(&has); err != nil || has != c.grid*ledger.Grid {
			t.Errorf("%s: the workspace has %d, %v", c.name, has, err)
		}
	}
}

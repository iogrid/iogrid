//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

// What build-gateway and an operator get to read, call by call, on a real database.
func TestTheAnswersOfTheLedger(t *testing.T) {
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
	// What the tests of another package left open is not counted below.
	if _, err := pool.Exec(t.Context(), `UPDATE alarm SET closed_at = now() WHERE closed_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	d := &CreditDeps{ServiceToken: "token", Ledger: ledger.New(pool, ledger.Limits{
		MinutesPerDay: 100, OpenBuilds: 5, BuildsPerHour: 100, WorkspaceOpenBuilds: 5, OpenPrograms: 5, ProgramsPerHour: 5, AIPerDay: 100 * ledger.Grid, GrantMax: 100 * ledger.Grid, GrantsPerDay: 100_000 * ledger.Grid, BookedPerDay: 100_000 * ledger.Grid,
	})}

	// wide returns n different characters of four bytes: nothing takes more room in an index.
	wide := func(n int) string {
		s := make([]rune, n)
		for i := range s {
			s[i] = rune(0x20000 + rand.IntN(40000))
		}
		return string(s)
	}

	const mac = "33333333-3333-4333-8333-333333333333"
	ws, grant := uuid.NewString(), uuid.NewString()
	hold := func(n string) string { return "/v1/credit/holds/" + n + "0123456789abcdef0123456789abcde" }
	want := func(secs string) string {
		return `{"workspace_id":"` + ws + `","api_key":"ci","timeout_secs":` + secs + `}`
	}
	renewable := `{"workspace_id":"` + ws + `","api_key":"ci","timeout_secs":600,"renewable":true}`
	finger := strings.Repeat("ab", 32)
	month := `{"workspace_id":"` + ws + `","paid":"` + finger + `","most":"60000000000","by":"her"}`
	used := `{"open":"` + finger + `","claim":"` + finger + `"}`
	program := func(body, size string) string { return strings.TrimSuffix(body, "}") + `,"program":` + size + `}` }
	more := func(slice, minutes string) string {
		return `{"workspace_id":"` + ws + `","slice":` + slice + `,"minutes":` + minutes + `}`
	}
	charged := func(slice, minutes, used string) string {
		return strings.TrimSuffix(more(slice, minutes), "}") + `,"used_minutes":` + used + `,"provider_id":"` + mac +
			`","owner_user_id":"` + mac + `","ordered_by":"` + ws + `"}`
	}
	run := func(end string) string {
		return `{"workspace_id":"` + ws + `","started_at":"2026-12-24T10:00:00Z","finished_at":"2026-12-24T` + end + `Z","provider_id":"` + mac +
			`","owner_user_id":"` + mac + `","ordered_by":"` + ws + `"}`
	}
	idle := strings.Replace(run("10:12:01"), `","provider_id"`, `","idle_seconds":421,"provider_id"`, 1)
	give := func(amount string) string {
		return `{"id":"` + grant + `","workspace_id":"` + ws + `","amount":"` + amount + `","by":"op","reason":"trial"}`
	}

	// A phone of "My phones": its day begins half an hour before, and its data is a little over a GB.
	phone := strings.TrimSuffix(renewable, "}") + `,"phone_id":"p1"}`
	began := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Millisecond)
	since := func(body string) string {
		return strings.TrimSuffix(body, "}") + `,"started_at":"` + began.Add(-5*time.Second).Format(time.RFC3339Nano) + `","idle_seconds":5}`
	}
	today := time.Now().UTC().Format(time.DateOnly)
	kept := `{"workspace_id":"` + ws + `","phone_id":"p1","day":"` + today + `","bytes":1073741825}`

	came := func(amount string) string {
		return `{"transaction":"` + aSignature + `","sender":"` + aSignature[:44] + `","amount":"` + amount + `","by":"op","reason":"seen on the chain","looked":true}`
	}

	for _, c := range []struct {
		name, method, path, body string
		status                   int
		says                     map[string]any // these fields, among others
	}{
		{"the balance of nobody", "GET", "/v1/credit/accounts/" + ws, "", 200,
			map[string]any{"workspace_id": ws, "available": "0", "reserved": "0", "frozen": false}},
		{"no credit yet", "POST", hold("1"), want("600"), 402,
			map[string]any{"code": "insufficient_credit", "needed": "5000000000", "available": "0"}},
		{"grant", "POST", "/v1/credit/grants", give("20000000000"), 200, nil},
		{"grant, again", "POST", "/v1/credit/grants", give("20000000000"), 200, nil},
		{"the balance", "GET", "/v1/credit/accounts/" + ws, "", 200, map[string]any{"available": "20000000000", "reserved": "0", "frozen": false,
			"prices_per_minute": map[string]any{"ios": "500000000", "android": "500000000"}}},
		{"grant, other content", "POST", "/v1/credit/grants", give("30000000000"), 409, map[string]any{"code": "other_content"}},
		{"grant, too large", "POST", "/v1/credit/grants", `{"id":"` + mac + `","workspace_id":"` + ws + `","amount":"100000000001","by":"op","reason":"x"}`, 403,
			map[string]any{"code": "grant_too_large"}},
		{"late, after the no", "POST", hold("1"), want("600"), 402, map[string]any{"code": "insufficient_credit"}},

		{"reserve", "POST", hold("2"), want("601"), 200, map[string]any{
			"state": "open", "price_per_minute": "500000000", "reserved_minutes": 11.0, "reserved": "5500000000", "charged": "0", "refunded": false}},
		{"reserve, again", "POST", hold("2"), want("601"), 200, map[string]any{"state": "open"}},
		{"reserve, other content", "POST", hold("2"), want("60"), 409, map[string]any{"code": "other_content"}},
		{"later", "POST", hold("3"), want("1800"), 429, map[string]any{"code": "try_again_later", "reason": "credit"}},
		{"too long for a day", "POST", hold("4"), want("6001"), 402, map[string]any{"code": "insufficient_credit"}},
		{"good", "GET", hold("2"), "", 200, map[string]any{"good": true}},
		{"unknown", "GET", hold("9"), "", 200, map[string]any{"good": false, "reason": "unknown_build"}},
		{"freeze", "POST", "/v1/credit/accounts/" + ws + "/freeze", `{"frozen":true,"by":"op","reason":"abuse"}`, 200, nil},
		{"not good while frozen", "GET", hold("2"), "", 200, map[string]any{"good": false, "reason": "account_frozen"}},
		{"frozen", "POST", hold("5"), want("60"), 403, map[string]any{"code": "account_frozen"}},
		{"thaw", "POST", "/v1/credit/accounts/" + ws + "/freeze", `{"frozen":false,"by":"op","reason":"a mistake"}`, 200, nil},

		{"close", "POST", hold("2") + "/close", run("10:05:01"), 200, map[string]any{"state": "closed", "charged_minutes": 6.0, "charged": "3000000000"}},
		{"close, again", "POST", hold("2") + "/close", run("10:05:01"), 200, map[string]any{"charged": "3000000000"}},
		{"close, other numbers", "POST", hold("2") + "/close", run("10:08:01"), 409, map[string]any{"code": "other_content"}},
		{"close with nothing, unknown", "POST", hold("6") + "/close", `{"workspace_id":"` + ws + `"}`, 200, map[string]any{"state": "closed", "reserved": "0"}},
		{"reserve after it", "POST", hold("6"), want("60"), 409, map[string]any{"code": "hold_closed"}},
		{"a charge nobody knows", "POST", hold("7") + "/close", run("10:05:01"), 404, map[string]any{"code": "unknown_build"}},
		{"refund", "POST", hold("2") + "/refund", `{"by":"op","reason":"our fault"}`, 200, map[string]any{"charged": "3000000000", "refunded": true}},
		{"refund, unknown", "POST", hold("8") + "/refund", `{"by":"op","reason":"x"}`, 404, map[string]any{"code": "unknown_build"}},
		{"money, and nobody has looked", "POST", "/v1/credit/money", strings.Replace(came("7000000000"), `,"looked":true`, "", 1), 409, map[string]any{
			"code": "not_checked", "message": "not checked: this installation has no connection to the chain"}},
		{"money, written down", "POST", "/v1/credit/money", came("7000000000"), 200, map[string]any{"id": 1.0}},
		{"money, again", "POST", "/v1/credit/money", came("7000000000"), 200, map[string]any{"id": 1.0}},
		{"money, the last letter lost", "POST", "/v1/credit/money", strings.Replace(came("7000000000"), aSignature, aSignature[:87], 1), 409, map[string]any{"code": "already_handled"}},
		{"money, more than there is", "POST", "/v1/credit/money", strings.Replace(came("1000000000000001"), aSignature, otherSignature, 1), 400, nil},
		{"money, another amount", "POST", "/v1/credit/money", came("8000000000"), 409, map[string]any{"code": "already_handled"}},
		{"book it, unknown workspace", "POST", "/v1/credit/money/1/book", `{"workspace_id":"` + mac + `","by":"op","reason":"x"}`, 404, map[string]any{"code": "unknown_workspace"}},
		{"book it", "POST", "/v1/credit/money/1/book", `{"workspace_id":"` + ws + `","by":"op","reason":"x"}`, 200, nil},
		{"close it after that", "POST", "/v1/credit/money/1/close", `{"sent_back":true,"by":"op","reason":"x"}`, 409, map[string]any{"code": "already_handled"}},
		{"close what is not there", "POST", "/v1/credit/money/9/close", `{"sent_back":true,"by":"op","reason":"x"}`, 404, map[string]any{"code": "unknown_money"}},
		{"take back", "POST", "/v1/credit/takebacks", give("7000000000"), 200, nil},
		{"take back too much", "POST", "/v1/credit/takebacks", `{"id":"` + mac + `","workspace_id":"` + ws + `","amount":"20000000001","by":"op","reason":"x"}`, 409,
			map[string]any{"code": "not_possible"}},

		{"the prices of programs", "GET", "/v1/credit/accounts/" + ws, "", 200, map[string]any{
			"program_prices": map[string]any{"ends": "20000000", "stays": "2000000", "card": "30000000"}, "programs_used": "0"}},
		{"a program", "POST", hold("e"), program(renewable, `{"cpus":3,"memory_mib":2048,"stays":true}`), 200, map[string]any{
			"kind": "program", "state": "open", "price_per_minute": "6000000", "reserved": "60000000"}},
		{"a program without a size", "POST", hold("f"), program(renewable, `{"stays":true}`), 400, nil},
		{"a program that stays for a fixed time", "POST", hold("f"), program(want("60"), `{"cpus":3,"memory_mib":2048,"stays":true}`), 400, nil},
		{"a program for a platform", "POST", hold("f"), program(strings.TrimSuffix(renewable, "}")+`,"platform":"ios"}`, `{"cpus":3,"memory_mib":2048,"stays":true}`), 400, nil},
		{"its end", "POST", hold("e") + "/close", `{"workspace_id":"` + ws + `"}`, 200, map[string]any{"state": "closed", "charged": "0"}},

		{"a phone", "POST", hold("a"), renewable, 200, map[string]any{"state": "open", "kind": "build", "reserved_minutes": 10.0}},
		{"the balance with a phone", "GET", "/v1/credit/accounts/" + ws, "", 200, map[string]any{"reserved": "5000000000"}},
		{"its next slice", "POST", hold("a") + "/extend", more("1", "20"), 200, map[string]any{"reserved_minutes": 20.0, "reserved": "10000000000", "slice": 1.0}},
		{"the same slice", "POST", hold("a") + "/extend", more("1", "20"), 200, map[string]any{"reserved_minutes": 20.0, "slice": 1.0}},
		{"as much as there is", "POST", hold("a") + "/extend", more("2", "50"), 200, map[string]any{"reserved_minutes": 40.0, "slice": 2.0}},
		{"no credit left", "POST", hold("a") + "/extend", more("3", "50"), 402,
			map[string]any{"code": "insufficient_credit", "needed": "5000000000", "available": "0"}},
		{"a phone that ran for days", "POST", hold("a") + "/close", `{"workspace_id":"` + ws + `","started_at":"2026-12-24T10:00:00Z","finished_at":"2027-03-30T10:00:00Z","provider_id":"` + mac + `","owner_user_id":"` + mac + `","ordered_by":"` + ws + `"}`, 200,
			map[string]any{"charged_minutes": 40.0}},
		{"a slice after the end", "POST", hold("a") + "/extend", more("3", "50"), 409, map[string]any{"code": "hold_closed"}},
		{"a slice for nobody", "POST", hold("9") + "/extend", more("1", "20"), 404, map[string]any{"code": "unknown_build"}},
		{"it was our fault", "POST", hold("a") + "/refund", `{"by":"op","reason":"our fault"}`, 200, map[string]any{"refunded": true}},

		{"a phone without a line for a while", "POST", hold("c"), renewable, 200, nil},
		{"its next slice", "POST", hold("c") + "/extend", more("1", "20"), 200, nil},
		{"it is not charged for that", "POST", hold("c") + "/close", idle, 200, map[string]any{"charged_minutes": 5.0, "charged": "2500000000"}},
		{"nor when it is said again", "POST", hold("c") + "/close", idle, 200, map[string]any{"charged_minutes": 5.0}},
		{"it was our fault, too", "POST", hold("c") + "/refund", `{"by":"op","reason":"our fault"}`, 200, map[string]any{"refunded": true}},
		{"a phone that pays while it runs", "POST", hold("b"), renewable, 200, map[string]any{"state": "open"}},
		{"what it used is charged", "POST", hold("b") + "/extend", charged("1", "20", "7"), 200, map[string]any{
			"state": "open", "slice": 1.0, "reserved_minutes": 20.0, "earned_minutes": 7.0}},
		{"charged once", "POST", hold("b") + "/extend", charged("1", "20", "9"), 200, map[string]any{"slice": 1.0, "earned_minutes": 7.0}},
		{"and not without who earns it", "POST", hold("b") + "/extend", strings.TrimSuffix(more("2", "30"), "}") + `,"used_minutes":9}`, 400, nil},
		{"nor without how much", "POST", hold("b") + "/extend", strings.Replace(charged("2", "30", "9"), `"used_minutes":9,`, "", 1), 400, nil},
		{"nor less than nothing", "POST", hold("b") + "/extend", charged("2", "30", "-1"), 400, nil},
		{"nor more than any build runs", "POST", hold("b") + "/extend", charged("2", "30", "99999999"), 400, nil},
		{"nor for nobody", "POST", hold("b") + "/extend", strings.Replace(charged("2", "30", "9"), mac, uuid.Nil.String(), 1), 400, nil},
		{"its end", "POST", hold("b") + "/close", run("10:12:00"), 200, map[string]any{"charged_minutes": 12.0, "charged": "6000000000", "refunded_amount": "0"}},
		{"all of it comes back", "POST", hold("b") + "/refund", `{"by":"op","reason":"our fault"}`, 200, map[string]any{
			"charged": "6000000000", "refunded": true, "refunded_amount": "6000000000"}},

		{"a phone of somebody", "POST", hold("d"), phone, 200, map[string]any{"state": "open", "reserved_minutes": 10.0,
			"phone_id": "p1", "price_per_minute": "500000000", "low_price_per_minute": "10000000", "reserved": "5000000000"}},
		{"again", "POST", hold("d"), phone, 200, map[string]any{"reserved": "5000000000"}},
		{"another phone in its name", "POST", hold("d"), strings.Replace(phone, "p1", "p2", 1), 409, map[string]any{"code": "other_content"}},
		{"it runs past the first minutes", "POST", hold("d") + "/extend", since(charged("1", "30", "22")), 200, map[string]any{
			"reserved_minutes": 30.0, "reserved_low_minutes": 10.0, "earned_minutes": 22.0, "earned_low_minutes": 2.0, "reserved": "10100000000"}},
		{"the same slice", "POST", hold("d") + "/extend", since(charged("1", "30", "25")), 200, map[string]any{"earned_minutes": 22.0, "earned_low_minutes": 2.0}},
		{"what its day costs", "GET", "/v1/credit/accounts/" + ws, "", 200, map[string]any{"phones": map[string]any{
			"low_price_per_minute": "10000000", "gb_day": "100000000", "first_minutes": 20.0, "day_seconds": 86400.0,
			"days": []any{map[string]any{"phone_id": "p1", "begins_at": began.Format(time.RFC3339Nano), "minutes": 20.0}}}}},
		{"its end", "POST", hold("d") + "/close", `{"workspace_id":"` + ws + `","started_at":"` + began.Format(time.RFC3339Nano) + `","finished_at":"` +
			began.Add(24*time.Minute).Format(time.RFC3339Nano) + `","provider_id":"` + mac + `","owner_user_id":"` + mac + `","ordered_by":"` + ws + `"}`, 200,
			map[string]any{"charged_minutes": 24.0, "charged_low_minutes": 4.0, "charged": "10040000000"}},
		{"it was our fault, once more", "POST", hold("d") + "/refund", `{"by":"op","reason":"our fault"}`, 200, map[string]any{
			"refunded": true, "refunded_amount": "10040000000"}},
		{"its data for a day", "POST", "/v1/credit/storage", kept, 200, map[string]any{"charged": "200000000"}},
		{"the same day", "POST", "/v1/credit/storage", kept, 200, map[string]any{"charged": "200000000"}},
		{"another day than today", "POST", "/v1/credit/storage", strings.Replace(kept, today, "2026-01-01", 1), 400, nil},
		{"its data without credit", "POST", "/v1/credit/storage", strings.NewReplacer(ws, mac, `"p1"`, `"p2"`).Replace(kept), 402, map[string]any{"code": "insufficient_credit", "needed": "200000000"}},

		{"a month of the VPN before it is sold", "POST", "/v1/credit/vpn-months", month, 404, map[string]any{"code": "not_offered"}},
		{"a month without its fingerprint", "POST", "/v1/credit/vpn-months", strings.Replace(month, "ab", "xy", 1), 400, nil},
		{"whether nothing is paid", "POST", "/v1/credit/vpn-months/paid", `{"paid":"ab"}`, 400, nil},
		{"a month nobody has paid", "POST", "/v1/credit/vpn-months/claim", used, 404, map[string]any{"code": "unknown_month"}},
		{"a claim without its fingerprint", "POST", "/v1/credit/vpn-months/claim", `{"open":"ab","claim":"cd"}`, 400, nil},

		{"alarm of another service", "POST", "/v1/alarms", `{"kind":"not_closed","reference":"b9","text":"Build b9 is not closed."}`, 200, nil},
		{"alarm with the longest texts", "POST", "/v1/alarms", `{"kind":"` + wide(200) + `","reference":"` + wide(200) + `","text":"` + wide(2000) + `"}`, 200, nil},
		{"no such alarm", "POST", "/v1/alarms/999999999/close", `{"by":"op"}`, 404, map[string]any{"code": "unknown_alarm"}},
	} {
		w := asService(d, c.method, c.path, c.body)
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != c.status {
			t.Errorf("%s: %d %s, want %d", c.name, w.Code, w.Body, c.status)
			continue
		}
		for field, value := range c.says {
			if fmt.Sprintf("%#v", got[field]) != fmt.Sprintf("%#v", value) {
				t.Errorf("%s: %s is %v, want %v", c.name, field, got[field], value)
			}
		}
		if (w.Code == http.StatusTooManyRequests) != (w.Header().Get("Retry-After") != "") {
			t.Errorf("%s: %d with Retry-After %q", c.name, w.Code, w.Header().Get("Retry-After"))
		}
	}

	var overview struct {
		Accounts []struct {
			WorkspaceID string `json:"workspace_id"`
			Available   string `json:"available"`
			Reserved    string `json:"reserved"`
			FrozenAt    string `json:"frozen_at"`
		} `json:"accounts"`
		OpenHolds []any `json:"open_holds"`
	}
	if err := json.Unmarshal(asService(d, "GET", "/v1/credit", "").Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	// All of it, but what the data of the phone cost.
	seen := false
	for _, a := range overview.Accounts {
		seen = seen || a.WorkspaceID == ws && a.Available == "19800000000" && a.Reserved == "0" && a.FrozenAt == ""
	}
	if !seen || overview.OpenHolds == nil {
		t.Errorf("overview: %+v", overview)
	}

	// What waits for a person, as he sees it.
	money := func() (out struct {
		Money []map[string]any `json:"money"`
		All   int              `json:"all"`
	}) {
		if err := json.Unmarshal(asService(d, "GET", "/v1/credit/money", "").Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if m := money(); m.Money == nil || len(m.Money) != 0 || m.All != 0 {
		t.Errorf("nothing waits, and the list is %+v", m)
	}
	if w := asService(d, "POST", "/v1/credit/money", `{"transaction":"`+otherSignature+`","amount":"5","by":"op","reason":"no sender","looked":true}`); w.Code != http.StatusOK {
		t.Errorf("without a sender: %d %s", w.Code, w.Body)
	}
	m := money()
	if len(m.Money) != 1 || m.All != 1 || m.Money[0]["created_at"] == nil {
		t.Fatalf("one waits, and the list is %+v", m)
	}
	delete(m.Money[0], "created_at")
	if want := (map[string]any{"id": m.Money[0]["id"], "transaction": otherSignature, "amount": "5", "note": "no sender", "noted_by": "op", "checked": false}); !maps.Equal(m.Money[0], want) {
		t.Errorf("the list has %+v, want %+v", m.Money[0], want)
	}

	// The close with other numbers, the charge nobody knows, the one of build-gateway and the longest.
	list := func() (alarms []struct {
		ID        json.Number `json:"id"`
		Reference string      `json:"reference"`
	}) {
		var out struct{ Alarms json.RawMessage }
		if err := json.Unmarshal(asService(d, "GET", "/v1/alarms", "").Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(out.Alarms, &alarms); err != nil {
			t.Fatal(err)
		}
		return alarms
	}
	open := list()
	if len(open) != 4 || open[1].Reference != "b9" {
		t.Fatalf("%d alarms: %.300s", len(open), asService(d, "GET", "/v1/alarms", "").Body)
	}
	if w := asService(d, "POST", "/v1/alarms/"+open[1].ID.String()+"/close", `{"by":"op"}`); w.Code != http.StatusOK {
		t.Errorf("close an alarm: %d %s", w.Code, w.Body)
	}
	if left := list(); len(left) != 3 {
		t.Errorf("alarms after one was closed: %+v", left)
	}

	// The database is away: nobody knows, so try again.
	pool.Close()
	if w := asService(d, "POST", hold("2"), want("601")); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Errorf("without a database: %d %s", w.Code, w.Body)
	}
}

//go:build integration

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

// oneOwner stands for identity-svc and providers-svc: one owner with one workspace, good Macs only.
type oneOwner struct{ owner, home uuid.UUID }

func (o oneOwner) FirstWorkspace(_ context.Context, owner uuid.UUID) (uuid.UUID, error) {
	if owner != o.owner {
		return uuid.Nil, nil
	}
	return o.home, nil
}

func (o oneOwner) Mailbox(_ context.Context, person uuid.UUID) (string, error) {
	return person.String(), nil
}

func (oneOwner) GoodMac(context.Context, uuid.UUID) (bool, time.Time, error) {
	return true, time.Time{}, nil
}

// What the page "Wallet" reads once the earnings are in the balance: one total, nothing in it twice.
func TestWhatTheWalletReadsOfTheEarned(t *testing.T) {
	_, pool := testDatabase(t)
	l := ledger.New(pool, ledger.Limits{
		MinutesPerDay: 10_000, OpenBuilds: 100, BuildsPerHour: 1000, WorkspaceOpenBuilds: 100,
		GrantMax: 1000 * ledger.Grid, GrantsPerDay: 1_000_000 * ledger.Grid,
	})
	d := &CreditDeps{ServiceToken: "token", Ledger: l}
	call := func(status int, method, path, body string) map[string]any {
		t.Helper()
		w := asService(d, method, path, body)
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != status {
			t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, status)
		}
		return got
	}
	who := oneOwner{uuid.New(), uuid.New()}
	l.Credits(who)
	mine, home, customer := "/v1/earnings/"+who.owner.String(), who.home.String(), uuid.NewString()

	for _, ws := range []string{home, customer} {
		call(200, "POST", "/v1/credit/grants", `{"id":"`+uuid.NewString()+`","workspace_id":"`+ws+`","amount":"100000000000","by":"op","reason":"x"}`)
	}
	run := func() string {
		id := strings.ReplaceAll(uuid.NewString(), "-", "")
		call(200, "POST", "/v1/credit/holds/"+id, `{"workspace_id":"`+customer+`","api_key":"ci","timeout_secs":3600}`)
		call(200, "POST", "/v1/credit/holds/"+id+"/close", `{"workspace_id":"`+customer+`","started_at":"2026-12-24T10:00:00Z",`+
			`"finished_at":"2026-12-24T10:10:00Z","provider_id":"`+uuid.NewString()+`","owner_user_id":"`+who.owner.String()+`","ordered_by":"`+uuid.NewString()+`"}`)
		return id
	}
	told := func(when, want string) {
		t.Helper()
		got := call(200, "GET", mine, "")
		if have := fmt.Sprintf("%v %v %v %v %v %v", got["earned"], got["payable"], got["credited"], got["paid"], got["in_balance"], got["goes_to"]); have != want {
			t.Errorf("%s:\n%s, want\n%s", when, have, want)
		}
	}
	const none = "map[amount:0 builds:0]"
	told("before the first build", none+" "+none+" "+none+" "+none+" 0 balance")
	first := run() // 5 GRID, of which 4.25 are his
	run()
	told("before the first round", "map[amount:8500000000 builds:2] map[amount:8500000000 builds:2] "+none+" "+none+" 0 balance")

	ctx, stop := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		l.Watch(ctx, nil, slog.New(slog.DiscardHandler))
	}()
	for until := time.Now().Add(20 * time.Second); call(200, "GET", mine, "")["in_balance"] == "0" && time.Now().Before(until); {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	<-ended

	told("after it", "map[amount:8500000000 builds:2] "+none+" map[amount:8500000000 builds:2] "+none+" 8500000000 balance")
	balance := call(200, "GET", "/v1/credit/accounts/"+home+"/balance", "")
	if balance["available"] != "108500000000" {
		t.Errorf("the balance is %v", balance["available"])
	}
	lines, _ := json.Marshal(balance["lines"])
	if !strings.Contains(string(lines), `"kind":"earned"`) || !strings.Contains(string(lines), `"builds":2`) ||
		strings.Contains(string(lines), `"phones"`) {
		t.Errorf("the lines are %s", lines)
	}
	operators := map[any]any{}
	for _, account := range call(200, "GET", "/v1/credit", "")["accounts"].([]any) {
		operators[account.(map[string]any)["workspace_id"]] = account.(map[string]any)["earned"]
	}
	if operators[home] != "8500000000" || operators[customer] != "0" {
		t.Errorf("the operators read %v", operators)
	}
	if list, _ := json.Marshal(call(200, "GET", mine+"/builds", "")); !strings.Contains(string(list), first) ||
		strings.Count(string(list), `"state":"credited"`) != 2 {
		t.Errorf("his builds: %s", list)
	}

	// The choice. Without a wallet there is nothing to choose.
	if got := call(200, "GET", mine+"/choice", ""); fmt.Sprint(got) != "map[goes_to:balance wallet:false]" {
		t.Errorf("the choice is %v", got)
	}
	if got := call(409, "PUT", mine+"/choice", `{"goes_to":"wallet"}`); got["code"] != "no_wallet" || got["message"] == "" {
		t.Errorf("without a wallet: %v", got)
	}
	if got := call(200, "PUT", mine+"/choice", `{"goes_to":"balance"}`); fmt.Sprint(got) != "map[goes_to:balance wallet:false]" {
		t.Errorf("the balance again: %v", got)
	}
	for _, bad := range []string{`{}`, `{"goes_to":""}`, `{"goes_to":"Wallet"}`, `[]`, ``} {
		if w := asService(d, "PUT", mine+"/choice", bad); w.Code != 400 {
			t.Errorf("%q: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := asService(d, "GET", "/v1/earnings/nobody/choice", ""); w.Code != 400 {
		t.Errorf("no user: %d %s", w.Code, w.Body)
	}
}

//go:build integration

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

// An operator writes money down, and the chain is asked first. What it denies is never written
// down. What it does not know is, when he says that he has looked himself.
func TestMoneyIsCheckedAgainstTheChain(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	if err := shareddb.MigrateUpFS(t.Context(), dsn, store.Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	const mint, wallet, key = "So11111111111111111111111111111111111111112", "11111111111111111111111111111111", "an-api-key"
	brought := func(amount string) string {
		return `{"result":{"meta":{"err":null,"preTokenBalances":[],"postTokenBalances":[{"mint":"` + mint + `","owner":"` + wallet +
			`","uiTokenAmount":{"amount":"` + amount + `"}}]}}}`
	}
	var says string
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if says == "" {
			w.WriteHeader(http.StatusBadGateway)
		}
		_, _ = io.WriteString(w, says)
	}))
	defer node.Close()
	c, err := chain.New(node.URL+"/?api-key="+key, mint, wallet)
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	d := &CreditDeps{ServiceToken: "token", Logger: slog.New(slog.NewTextHandler(&log, nil)), Chain: c, Ledger: ledger.New(pool, ledger.Limits{
		GrantMax: ledger.Grid, GrantsPerDay: 100_000 * ledger.Grid, BookedPerDay: 100_000 * ledger.Grid,
	})}

	for i, c := range []struct {
		name, chain   string
		looked        bool // he says that he has looked himself
		status        int
		code, message string
		checked       bool
	}{
		{"confirmed", brought("5000000000"), false, 200, "", "", true},
		{"confirmed, and he says that too", brought("5000000000"), true, 200, "", "", true},
		{"another amount", brought("4500000000"), false, 409, "not_possible", "on the chain this transaction brought 4.5 GRID to our wallet, not 5 GRID", false},
		{"another amount, whatever he says", brought("50000000000"), true, 409, "not_possible", "brought 50 GRID to our wallet, not 5 GRID", false},
		{"it failed, whatever he says", `{"result":{"meta":{"err":"x"}}}`, true, 409, "not_possible", "failed on the chain", false},
		{"no signature, whatever he says", `{"error":{"code":-32602}}`, true, 409, "not_possible", "a letter is missing or wrong", false},
		{"unknown", `{"result":null}`, false, 409, "not_checked", "not checked: the chain does not know this transaction", false},
		{"unknown, and he has looked", `{"result":null}`, true, 200, "", "", false},
		{"no answer", "", false, 409, "not_checked", "not checked: the chain gives no answer", false},
		{"no answer, and he has looked", "", true, 200, "", "", false},
	} {
		says = c.chain
		transaction := strings.Repeat(string(rune('a'+i)), 88)
		w := asService(d, "POST", "/v1/credit/money", fmt.Sprintf(`{"transaction":%q,"amount":"5000000000","looked":%t,"by":"who looks","reason":"x"}`, transaction, c.looked))
		var got struct{ Code, Message string }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != c.status || got.Code != c.code || !strings.Contains(got.Message, c.message) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
		var there, checked bool
		if err := pool.QueryRow(t.Context(), `SELECT count(*) = 1, coalesce(bool_or(checked), false) FROM credit_money WHERE transaction = $1`, transaction).
			Scan(&there, &checked); err != nil || there != (c.status == 200) || checked != c.checked {
			t.Errorf("%s: written down %t, checked %t, %v", c.name, there, checked, err)
		}
		if strings.Contains(w.Body.String(), key) {
			t.Errorf("%s: the key of the node stands in %s", c.name, w.Body)
		}
	}
	// What the chain did not know then it may know when somebody books it.
	const ws = "66666666-6666-4666-8666-666666666666"
	if err := d.Ledger.Grant(t.Context(), uuid.New(), uuid.MustParse(ws), ledger.Grid, "op", "x"); err != nil {
		t.Fatal(err)
	}
	says = brought("4500000000")
	for i, want := range []string{"confirmed", "", "", "", "", "", "", "denied", "", "no answer"} {
		if want == "" {
			continue
		}
		var id int64
		if err := pool.QueryRow(t.Context(), `SELECT number FROM credit_money WHERE transaction = $1`, strings.Repeat(string(rune('a'+i)), 88)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if want == "no answer" {
			says = ""
		}
		w := asService(d, "POST", fmt.Sprintf("/v1/credit/money/%d/book", id), `{"workspace_id":"`+ws+`","by":"op","reason":"x"}`)
		if (w.Code == 200) != (want != "denied") || want == "denied" && !strings.Contains(w.Body.String(), "4.5 GRID to our wallet, not 5 GRID") {
			t.Errorf("booked, %s: %d %s", want, w.Code, w.Body)
		}
	}
	if s := log.String(); strings.Count(s, "the chain said nothing about a transaction") != 3 || strings.Contains(s, key) {
		t.Errorf("the log of the three times without an answer: %s", s)
	}
	if w := asService(d, "GET", "/v1/credit/money", ""); strings.Count(w.Body.String(), `"noted_by":"who looks","checked":true`) != 1 ||
		strings.Count(w.Body.String(), `"noted_by":"who looks","checked":false`) != 1 {
		t.Errorf("the list does not say what was checked: %s", w.Body)
	}
}

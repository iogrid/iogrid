//go:build integration

package ledger

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// The file of a person has the changes of their balance and their payments, and nothing about who of ioGrid looked after
// them: not the id, and not what they noted for themselves. The reason of a change stays, because it is about the person.
func TestTheFileOfAPersonHasNobodyOfUsInIt(t *testing.T) {
	l := fresh(t, wide)
	admin, workspace := uuid.NewString(), uuid.New()
	bob := kept.Person{ID: uuid.New(), Workspaces: []uuid.UUID{workspace}}
	if err := l.Grant(t.Context(), uuid.New(), workspace, 5, admin, "a gift"); err != nil {
		t.Fatal(err)
	}
	number, err := l.WriteDown(t.Context(), Arrived{Transaction: strings.Repeat("t", 88), Sender: "a wallet", Amount: 7, Note: "our own note", NotedBy: admin, Checked: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Book(t.Context(), number, workspace, admin, "it is theirs"); err != nil {
		t.Fatal(err)
	}
	// Two people of the same workspace have a key. The file says who has made it only where it was its person.
	another := uuid.NewString()
	for hash, by := range map[string]string{"key of bob": bob.ID.String(), "key of another": another} {
		if _, err := l.pool.Exec(t.Context(), `INSERT INTO api_key (workspace_id, user_id, label, key_hash, last_four, tier) VALUES ($1, $2, $3, $3, '', '')`, workspace, by, hash); err != nil {
			t.Fatal(err)
		}
	}

	parts, err := kept.Read(t.Context(), l.pool, store.Kept, bob)
	if err != nil {
		t.Fatal(err)
	}
	has := map[string]string{"credit_entry": "it is theirs", "credit_money": "a wallet", "api_key": bob.ID.String()}
	for _, p := range parts {
		rows, err := json.Marshal(p.Rows)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(rows), admin) || strings.Contains(string(rows), "our own note") {
			t.Errorf("%s says who of us did it, or what they noted: %s", p.Name, rows)
		}
		if strings.Contains(string(rows), another) || p.Name == "api_key" && !strings.Contains(string(rows), "key of another") {
			t.Errorf("%s says who else of the workspace did it, or not that somebody did: %s", p.Name, rows)
		}
		if strings.Contains(string(rows), has[p.Name]) {
			delete(has, p.Name)
		}
	}
	if len(has) != 0 {
		t.Errorf("the file is without %v", has)
	}
}

package server

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

type sendJSON struct {
	ID        uuid.UUID `json:"id"`
	Amount    int64     `json:"amount,string"`
	EndsIn    string    `json:"ends_in"` // the last four characters of the wallet
	State     string    `json:"state"`   // on_its_way, arrived or came_back
	At        time.Time `json:"at"`
	Signature *string   `json:"signature,omitempty"` // of the transfer that is final on the chain
	Reason    string    `json:"reason,omitempty"`    // why it came back
}

// sends says what a member, ?by=, can send from the balance of a workspace to his wallet, and
// what became of the last one.
func (d *CreditDeps) sends(w http.ResponseWriter, r *http.Request) {
	workspace, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		badRequest(w, "invalid workspace id")
		return
	}
	by, err := uuid.Parse(r.URL.Query().Get("by"))
	if err != nil || by == uuid.Nil {
		badRequest(w, "invalid user id")
		return
	}
	s, err := d.Ledger.Sending(r.Context(), workspace, by)
	out := struct {
		Offered bool      `json:"offered"`
		Least   int64     `json:"least,string"`
		Most    int64     `json:"most,string"`  // at once, with the two below taken off
		Waits   int64     `json:"waits,string"` // of the balance: bought too lately
		Today   int64     `json:"today,string"` // the room that the limits of today leave
		Last    *sendJSON `json:"last,omitempty"`
	}{s.Offered, ledger.LeastSend, s.Most, s.Waits, s.Today, nil}
	if s.Last != nil {
		one := sendJSON(*s.Last)
		out.Last = &one
	}
	d.answer(w, r, out, err)
}

// send takes an amount off a balance and sends it to the wallet of the member who asks, once for
// an id. wallet is the number of the wallet that his page showed him.
func (d *CreditDeps) send(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID          uuid.UUID `json:"id"`
		WorkspaceID uuid.UUID `json:"workspace_id"`
		By          uuid.UUID `json:"by"`
		Amount      int64     `json:"amount,string"`
		Wallet      int64     `json:"wallet"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.ID == uuid.Nil || in.WorkspaceID == uuid.Nil || in.By == uuid.Nil {
		badRequest(w, "id, workspace_id and by are needed")
		return
	}
	s, err := d.Ledger.Send(r.Context(), in.ID, in.WorkspaceID, in.By, in.Amount, in.Wallet)
	if err != nil {
		d.answer(w, r, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, sendJSON(*s))
}

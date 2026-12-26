package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/chain"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

// mountMoney attaches what an operator does with money that came to our wallet, and how he
// takes credit back.
func (d *CreditDeps) mountMoney(r chi.Router) {
	r.Get("/v1/credit/money", d.money)
	r.Post("/v1/credit/money", d.writeDown)
	r.Post("/v1/credit/money/{id}/book", d.bookMoney)
	r.Post("/v1/credit/money/{id}/close", d.closeMoney)
	r.Post("/v1/credit/takebacks", d.takeBack)
}

type moneyJSON struct {
	ID          int64     `json:"id"`
	Transaction string    `json:"transaction"`
	Sender      string    `json:"sender,omitempty"`
	Amount      int64     `json:"amount,string"`
	Note        string    `json:"note"`
	NotedBy     string    `json:"noted_by"`
	Checked     bool      `json:"checked"`
	CreatedAt   time.Time `json:"created_at"`
}

// money is what waits for an operator, the oldest first, and how much there is in all.
func (d *CreditDeps) money(w http.ResponseWriter, r *http.Request) {
	list, all, err := d.Ledger.Waiting(r.Context())
	out := make([]moneyJSON, 0, len(list))
	for _, a := range list {
		out = append(out, moneyJSON{
			ID: a.Number, Transaction: a.Transaction, Sender: a.Sender, Amount: a.Amount,
			Note: a.Note, NotedBy: a.NotedBy, Checked: a.Checked, CreatedAt: a.CreatedAt,
		})
	}
	d.answer(w, r, map[string]any{"money": out, "all": all}, err)
}

// The forms of a signature and of an address on the chain. Both have one spelling only. A letter
// that was lost or mistyped does not show in the form: the ledger looks for that.
var (
	signatureForm = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{64,88}$`)
	addressForm   = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{32,44}$`)
)

// mostMoney is more than one transaction can bring: all test GRID that was made. Without a
// bound a mistyped amount could be more than a balance can hold.
const mostMoney = 1_000_000 * ledger.Grid

// look holds what an operator has typed against the chain. What the chain denies is refused. When
// it says nothing, he has to say that he has looked himself.
func (d *CreditDeps) look(ctx context.Context, transaction string, amount int64, himself bool) (checked bool, err error) {
	brought, err := d.Chain.Brought(ctx, transaction)
	if err == nil && brought != amount {
		err = chain.No(fmt.Sprintf("on the chain this transaction brought %s to our wallet, not %s", ledger.GridText(brought), ledger.GridText(amount)))
	}
	var no chain.No
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &no):
		return false, &ledger.Refusal{Code: ledger.NotPossible, Message: string(no)}
	case !errors.Is(err, chain.ErrNotConnected) && !errors.Is(err, chain.ErrUnknown):
		d.Logger.Error("the chain said nothing about a transaction", slog.String("error", err.Error()))
		err = errors.New("the chain gives no answer")
	}
	if himself {
		return false, nil
	}
	return false, &ledger.Refusal{Code: ledger.NotChecked, Message: "not checked: " + err.Error()}
}

func (d *CreditDeps) writeDown(w http.ResponseWriter, r *http.Request) {
	var in struct {
		said
		Transaction string `json:"transaction"`
		Sender      string `json:"sender"`
		Amount      int64  `json:"amount,string"`
		Looked      bool   `json:"looked"` // at the transaction, himself
	}
	if !read(w, r, &in) || !in.complete(w) {
		return
	}
	if !signatureForm.MatchString(in.Transaction) || in.Sender != "" && !addressForm.MatchString(in.Sender) || in.Amount <= 0 || in.Amount > mostMoney {
		badRequest(w, "the signature of a transaction and an amount above 0 and up to 1,000,000 GRID are needed, and a sender is the address of a wallet")
		return
	}
	checked, err := d.look(r.Context(), in.Transaction, in.Amount, in.Looked)
	if err != nil {
		d.answer(w, r, nil, err)
		return
	}
	id, err := d.Ledger.WriteDown(r.Context(), ledger.Arrived{
		Transaction: in.Transaction, Sender: in.Sender, Amount: in.Amount, Note: in.Reason, NotedBy: in.By, Checked: checked,
	})
	d.answer(w, r, map[string]int64{"id": id}, err)
}

func moneyID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		badRequest(w, "invalid id of an entry")
	}
	return id, err == nil
}

// bookMoney makes it credit of the workspace that the operator names. What the chain had not
// confirmed when it was written down is held against it once more.
func (d *CreditDeps) bookMoney(w http.ResponseWriter, r *http.Request) {
	id, ok := moneyID(w, r)
	var in struct {
		said
		WorkspaceID uuid.UUID `json:"workspace_id"`
	}
	if !ok || !read(w, r, &in) || !in.complete(w) {
		return
	}
	if in.WorkspaceID == uuid.Nil {
		badRequest(w, "workspace_id is needed")
		return
	}
	a, err := d.Ledger.NotConfirmed(r.Context(), id)
	if err == nil && a != nil {
		_, err = d.look(r.Context(), a.Transaction, a.Amount, true)
	}
	if err == nil {
		err = d.Ledger.Book(r.Context(), id, in.WorkspaceID, in.By, in.Reason)
	}
	d.answer(w, r, struct{}{}, err)
}

// closeMoney ends it without credit. With "sent_back" the operator sends it back by hand, after this answer.
func (d *CreditDeps) closeMoney(w http.ResponseWriter, r *http.Request) {
	id, ok := moneyID(w, r)
	var in struct {
		said
		SentBack *bool `json:"sent_back"`
	}
	if !ok || !read(w, r, &in) || !in.complete(w) {
		return
	}
	if in.SentBack == nil {
		badRequest(w, `"sent_back" is needed: true or false`)
		return
	}
	d.answer(w, r, struct{}{}, d.Ledger.CloseMoney(r.Context(), id, *in.SentBack, in.By, in.Reason))
}

func (d *CreditDeps) takeBack(w http.ResponseWriter, r *http.Request) {
	if in, ok := readAmount(w, r); ok {
		d.answer(w, r, struct{}{}, d.Ledger.TakeBack(r.Context(), in.ID, in.WorkspaceID, in.Amount, in.By, in.Reason))
	}
}

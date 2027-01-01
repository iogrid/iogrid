package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ping"
	"github.com/iogrid/iogrid/coordinator/shared/server"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

// mountTopUps attaches what a workspace buys through Ping. All of it comes from
// gateway-bff: the messages of Ping, and the question of a buyer who is not signed in, which it
// takes at public paths; the owner or admin of a workspace, whom it has checked; and the operators.
func (d *CreditDeps) mountTopUps(r chi.Router) {
	r.Post("/v1/credit/ping/events", d.pingEvent)
	r.Get("/v1/credit/accounts/{workspaceID}/topups", d.topUps)
	r.Get("/v1/credit/accounts/{workspaceID}/topups/{id}", d.payment)
	r.Post("/v1/credit/topups", d.buy)
	r.Post("/v1/credit/topups/{id}/cancel", d.cancelTopUp)
	r.Get("/v1/credit/receipts", d.receipts)
	r.Post("/v1/credit/receipts/{id}/book", d.bookReceipt)
	r.Post("/v1/credit/receipts/{id}/close", d.closeReceipt)
	if d.pingTime == 0 {
		d.pingTime = 8 * time.Second // whoever brings a message waits a little longer
	}
}

// pingEvent takes a message of Ping as it arrived: 204 once everything in it is done. Any other
// answer asks for the message once more.
func (d *CreditDeps) pingEvent(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), d.pingTime)
	defer cancel()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeFailure(w, r, server.BodyStatus(err), err)
		return
	}
	switch err := d.Ping.Event(ctx, r.Header, body); {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ping.ErrNotFromPing):
		svcauth.Error(w, http.StatusUnauthorized, "bad_signature", "the signature or the time of this message is wrong")
	default:
		d.answer(w, r, nil, err)
	}
}

type topUpJSON struct {
	ID        uuid.UUID  `json:"id"`
	Units     int        `json:"units"`
	Amount    int64      `json:"amount,string"`
	Price     int64      `json:"price"` // of all units, in the smallest unit of the currency
	Currency  string     `json:"currency"`
	State     string     `json:"state"` // of TopUp.State
	Added     int64      `json:"added,string"`
	TakenBack int64      `json:"taken_back,string"` // what was added once and went back to the buyer
	Wrong     bool       `json:"wrong,omitempty"`   // another amount than the price arrived
	Late      bool       `json:"late,omitempty"`    // it was paid after its time, and counts
	Twice     bool       `json:"twice,omitempty"`   // it was paid more than once, and each time counts
	Test      bool       `json:"test,omitempty"`    // a test payment: nobody was charged
	PayAt     string     `json:"pay_at,omitempty"`  // only while somebody can pay there
	Receipt   string     `json:"receipt,omitempty"` // the page of Ping where the buyer finds his receipt
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

func (d *CreditDeps) topUpToJSON(t ledger.TopUp) topUpJSON {
	out := topUpJSON{ID: t.ID, Units: t.Units, Amount: t.Amount(), Price: int64(t.Units) * t.UnitPrice, Currency: t.Currency, State: t.State(),
		Added: t.Added, TakenBack: t.TakenBack, Wrong: t.Wrong, Late: t.Late, Twice: t.Twice, Test: t.Test, ExpiresAt: t.ExpiresAt, CreatedAt: t.CreatedAt}
	if out.State == "waiting" && t.ExpiresAt != nil && t.ExpiresAt.After(time.Now()) && d.Ping.Payable(t) {
		out.PayAt = t.PayAt
	}
	if t.Added > 0 || t.TakenBack > 0 {
		out.Receipt = t.PayAt
	}
	return out
}

// topUps is what the page of a workspace shows: whether it can buy, what a unit is and what it
// costs, and what became of the last ones. ?returned=<top-up> is the one whose buyer has just
// come back from Ping: we ask Ping about it first. ?shares=<user> is who looks, when their home is a place of the VPN
// for others: a month may cost them nothing.
func (d *CreditDeps) topUps(w http.ResponseWriter, r *http.Request) {
	workspace, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		badRequest(w, "invalid workspace id")
		return
	}
	if back := r.URL.Query().Get("returned"); back != "" {
		id, err := uuid.Parse(back)
		if err != nil {
			badRequest(w, "invalid top-up id")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), d.pingTime)
		d.Ping.Returned(ctx, workspace, id)
		cancel()
	}
	out := struct {
		Sells       bool        `json:"sells"`
		Broken      bool        `json:"broken"` // it would, but the connection to Ping lacks something
		Unit        int64       `json:"unit,string"`
		UnitPrice   int64       `json:"unit_price"` // in the smallest unit of the currency
		Currency    string      `json:"currency"`
		UnitMinutes int64       `json:"unit_minutes"`
		MinUnits    int         `json:"min_units"`
		MaxUnits    int         `json:"max_units"`
		Label       string      `json:"label"`                      // what Ping's page calls this balance
		Test        bool        `json:"test"`                       // test payments: nobody is charged
		VPNMonth    *int64      `json:"vpn_month,omitempty,string"` // what a month of the VPN costs, when it is sold
		TopUps      []topUpJSON `json:"topups"`
	}{Unit: ledger.UnitAmount, MinUnits: ledger.MinUnits, Label: ping.Label(workspace), Test: d.Ping.Test(), TopUps: []topUpJSON{}}
	list, err := d.Ledger.TopUps(r.Context(), workspace)
	if err == nil {
		out.UnitMinutes, err = d.Ledger.UnitMinutes(r.Context())
	}
	if err == nil {
		var price ledger.TokenPrice
		price, err = d.Ledger.TokenPrice(r.Context())
		out.Currency, out.UnitPrice, out.MaxUnits = price.Currency, price.Unit, price.Most
	}
	if err == nil {
		out.Sells, out.Broken, err = d.Ping.Offer(r.Context(), workspace)
	}
	if err == nil && d.VPNMonths {
		out.VPNMonth, err = d.vpnMonth(r.Context(), r.URL.Query().Get("shares"))
	}
	for _, t := range list {
		out.TopUps = append(out.TopUps, d.topUpToJSON(t))
	}
	d.answer(w, r, out, err)
}

// payment is what became of one order, for the buyer whom Ping has sent back to a device where
// nobody is signed in. Whoever has the two ids of that address hears the state and the number of
// tokens, and nothing else of the order or of the workspace.
func (d *CreditDeps) payment(w http.ResponseWriter, r *http.Request) {
	workspace, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		badRequest(w, "invalid workspace id")
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid top-up id")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), d.pingTime)
	d.Ping.Returned(ctx, workspace, id)
	cancel()
	list, err := d.Ledger.TopUps(r.Context(), workspace)
	if err != nil {
		d.answer(w, r, nil, err)
		return
	}
	at := slices.IndexFunc(list, func(t ledger.TopUp) bool { return t.ID == id })
	if at < 0 {
		svcauth.Error(w, http.StatusNotFound, "not_found", "there is no such payment")
		return
	}
	t := list[at]
	amount := t.Amount()
	if t.Added > 0 {
		amount = t.Added
	}
	d.answer(w, r, struct {
		State  string `json:"state"`
		Amount int64  `json:"amount,string"`
	}{t.State(), amount}, nil)
}

func (d *CreditDeps) buy(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID          uuid.UUID `json:"id"`
		WorkspaceID uuid.UUID `json:"workspace_id"`
		Units       int       `json:"units"`
		By          string    `json:"by"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.ID == uuid.Nil || in.WorkspaceID == uuid.Nil || !plain(longestName, in.By) {
		badRequest(w, "id, workspace_id, units and by are needed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), d.pingTime)
	defer cancel()
	if in.Units < ledger.MinUnits { // the most is looked at where the order is written down
		price, err := d.Ledger.TokenPrice(ctx)
		if err == nil {
			err = price.NotSold()
		}
		d.answer(w, r, nil, err)
		return
	}
	t, err := d.Ping.Buy(ctx, in.ID, in.WorkspaceID, in.Units, in.By)
	d.answer(w, r, d.topUpToJSON(t), err)
}

// cancelTopUp gives up an order that nobody has paid. "canceled" is false when there is no such
// order any more: the page then reads what became of it.
func (d *CreditDeps) cancelTopUp(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
	}
	if !read(w, r, &in) {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil || in.WorkspaceID == uuid.Nil {
		badRequest(w, "the id of an order and workspace_id are needed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), d.pingTime)
	defer cancel()
	canceled, err := d.Ping.Cancel(ctx, in.WorkspaceID, id)
	d.answer(w, r, map[string]bool{"canceled": canceled}, err)
}

type receiptJSON struct {
	ID          int64      `json:"id"` // ours
	State       string     `json:"state"`
	Why         string     `json:"why"`
	Text        string     `json:"text"`
	MayBook     bool       `json:"may_book"`
	MayClose    bool       `json:"may_close"`
	MaySendBack bool       `json:"may_send_back"`
	Transfers   int64      `json:"transfers"`     // more than one: a line of what one buyer sent in one day
	Day         string     `json:"day,omitempty"` // of a line
	Receipt     bool       `json:"receipt"`       // false: money that pays for nothing
	Credit      int64      `json:"credit,string"` // what booking it adds
	Test        bool       `json:"test"`          // nobody paid it
	Token       string     `json:"token"`
	Decimals    int        `json:"decimals"`
	Amount      string     `json:"amount"`
	PayerCheck  string     `json:"payer_check"`
	Payer       string     `json:"payer,omitempty"`
	Transaction string     `json:"transaction,omitempty"`
	ReceivedAt  time.Time  `json:"received_at"`
	PingID      string     `json:"ping_id"`
	PaymentID   string     `json:"payment_id"`
	Reference   string     `json:"reference"`
	WorkspaceID *uuid.UUID `json:"workspace_id,omitempty"` // which the reference names
	TopUpID     *uuid.UUID `json:"topup_id,omitempty"`
	TopUpKnown  bool       `json:"topup_known"`
}

// receipts is a page of what waits for an operator, or for the check of a payer. "after" is
// the "next" of the page before.
func (d *CreditDeps) receipts(w http.ResponseWriter, r *http.Request) {
	list, all, next, err := d.Ledger.WaitingFromPing(r.Context(), r.URL.Query().Get("after"))
	out := make([]receiptJSON, 0, len(list))
	for _, a := range list {
		j := receiptJSON{
			ID: a.Number, State: a.State, Why: a.Why, Text: a.Text(), MayBook: a.MayBook(), MayClose: a.MayClose(), MaySendBack: a.MaySendBack(), Transfers: a.Transfers,
			Receipt: a.Receipt, Credit: a.Credit(), Test: a.Simulated, Token: a.Token, Decimals: a.Decimals, Amount: a.Amount, PayerCheck: a.Check, Payer: a.Payer,
			Transaction: a.Outside, ReceivedAt: a.ReceivedAt, PingID: a.ID, PaymentID: a.PaymentID, Reference: a.Reference, TopUpKnown: a.TopUpID != nil,
		}
		if workspace, topup, ok := ledger.ParseReference(a.Reference); ok {
			j.WorkspaceID, j.TopUpID = &workspace, &topup
		}
		if a.Day != nil {
			j.Day = a.Day.Format(time.DateOnly)
		}
		out = append(out, j)
	}
	d.answer(w, r, map[string]any{"receipts": out, "all": all, "next": next}, err)
}

func receiptID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		badRequest(w, "invalid receipt id")
	}
	return id, err == nil
}

// bookReceipt adds a receipt that is no credit by itself to the workspace that the operator names.
func (d *CreditDeps) bookReceipt(w http.ResponseWriter, r *http.Request) {
	id, ok := receiptID(w, r)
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
	d.answer(w, r, struct{}{}, d.Ledger.BookFromPing(r.Context(), id, in.WorkspaceID, in.By, in.Reason))
}

// closeReceipt ends one without credit. With "sent_back" the operator sends it back by hand, after this answer.
func (d *CreditDeps) closeReceipt(w http.ResponseWriter, r *http.Request) {
	id, ok := receiptID(w, r)
	var in struct {
		said
		SentBack  *bool `json:"sent_back"`
		Transfers int64 `json:"transfers"` // how many the operator has seen in it
	}
	if !ok || !read(w, r, &in) || !in.complete(w) {
		return
	}
	if in.SentBack == nil || in.Transfers < 1 {
		badRequest(w, `"sent_back" (true or false) and "transfers" are needed`)
		return
	}
	d.answer(w, r, struct{}{}, d.Ledger.CloseFromPing(r.Context(), id, *in.SentBack, in.Transfers, in.By, in.Reason))
}

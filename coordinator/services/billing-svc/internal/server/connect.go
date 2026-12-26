package server

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

type connectingJSON struct {
	ID         uuid.UUID  `json:"id"`
	State      string     `json:"state"`                 // waiting, proven, connected or too_old
	Link       string     `json:"link,omitempty"`        // opens Ping; only while it waits
	StartsWith string     `json:"starts_with,omitempty"` // the first four characters of the wallet that has answered
	EndsIn     string     `json:"ends_in,omitempty"`     // and the last four
	Until      *time.Time `json:"good_until,omitempty"`
}

func (d *CreditDeps) answerConnecting(w http.ResponseWriter, r *http.Request, c ledger.Connecting, err error) {
	out := connectingJSON{ID: c.ID, State: c.State, Link: c.Link, StartsWith: c.StartsWith, EndsIn: c.EndsIn}
	if !c.Until.IsZero() {
		out.Until = &c.Until
	}
	d.answer(w, r, out, err)
}

// pingAsk begins to connect a Ping wallet.
func (d *CreditDeps) pingAsk(w http.ResponseWriter, r *http.Request) {
	if owner, ok := ownerID(w, r); ok {
		c, err := d.Ledger.AskPing(r.Context(), owner)
		d.answerConnecting(w, r, c, err)
	}
}

// connectID reads whose ask it is, and which.
func connectID(w http.ResponseWriter, r *http.Request) (owner, id uuid.UUID, ok bool) {
	if owner, ok = ownerID(w, r); !ok {
		return owner, id, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		badRequest(w, "invalid id")
	}
	return owner, id, err == nil
}

// pingState says how far it is.
func (d *CreditDeps) pingState(w http.ResponseWriter, r *http.Request) {
	if owner, id, ok := connectID(w, r); ok {
		c, err := d.Ledger.Connecting(r.Context(), owner, id)
		d.answerConnecting(w, r, c, err)
	}
}

// pingYes makes the wallet that has answered his.
func (d *CreditDeps) pingYes(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MailTo string `json:"mail_to"`
	}
	owner, id, ok := connectID(w, r)
	if !ok || !read(w, r, &in) || !address(w, in.MailTo) {
		return
	}
	d.answerWallet(w, r, owner, d.Ledger.ConnectPing(r.Context(), owner, id, in.MailTo))
}

// pingNo forgets the wallet that has answered.
func (d *CreditDeps) pingNo(w http.ResponseWriter, r *http.Request) {
	if owner, id, ok := connectID(w, r); ok {
		d.answerWallet(w, r, owner, d.Ledger.DropPing(r.Context(), owner, id))
	}
}

// walletEnd disconnects his wallet.
func (d *CreditDeps) walletEnd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID     int64  `json:"id"`
		MailTo string `json:"mail_to"`
	}
	owner, ok := ownerID(w, r)
	if !ok || !read(w, r, &in) || !address(w, in.MailTo) {
		return
	}
	d.answerWallet(w, r, owner, d.Ledger.EndWallet(r.Context(), owner, in.ID, in.MailTo))
}

// walletProof takes what a Ping wallet has signed. The caller hears whether it was good and
// nothing about the person who asked.
func (d *CreditDeps) walletProof(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ask       string `json:"ask"`
		Network   string `json:"network"`
		Address   string `json:"address"`
		Message   string `json:"message"`
		Signature string `json:"signature"`
	}
	if !read(w, r, &in) {
		return
	}
	d.answer(w, r, struct{}{}, d.Ledger.TakeProof(r.Context(), ledger.Proof(in)))
}

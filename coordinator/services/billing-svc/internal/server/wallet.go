package server

import (
	"net/http"
	"net/mail"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

type walletJSON struct {
	Network string         `json:"network"`
	Wallet  *walletNowJSON `json:"wallet"`                  // null: he has none
	Connect bool           `json:"connects_ping,omitempty"` // he can connect a Ping wallet
}

type walletNowJSON struct {
	ID       int64     `json:"id"`
	Address  string    `json:"address"`
	SetAt    time.Time `json:"set_at"`
	UsableAt time.Time `json:"usable_at"`
	Usable   bool      `json:"usable"`
	Before   string    `json:"before,omitempty"` // the wallet that an undo brings back
	Ping     bool      `json:"ping,omitempty"`   // it was connected with Ping
}

type askJSON struct {
	Number string    `json:"number"`
	Text   string    `json:"text"`
	Until  time.Time `json:"good_until"`
}

// wallet tells an owner to which wallet he is paid.
func (d *CreditDeps) wallet(w http.ResponseWriter, r *http.Request) {
	if owner, ok := ownerID(w, r); ok {
		d.answerWallet(w, r, owner, nil)
	}
}

// walletAsk gives him the text that his wallet has to sign.
func (d *CreditDeps) walletAsk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Wallet string `json:"wallet"`
	}
	owner, ok := ownerID(w, r)
	if !ok || !read(w, r, &in) {
		return
	}
	a, err := d.Ledger.AskWallet(r.Context(), owner, in.Wallet)
	d.answer(w, r, askJSON{Number: a.Number, Text: a.Text, Until: a.Until}, err)
}

// walletSet makes the wallet that has signed that text his.
func (d *CreditDeps) walletSet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Wallet    string `json:"wallet"`
		Number    string `json:"number"`
		Signature string `json:"signature"`
		MailTo    string `json:"mail_to"`
	}
	owner, ok := ownerID(w, r)
	if !ok || !read(w, r, &in) || !address(w, in.MailTo) {
		return
	}
	d.answerWallet(w, r, owner, d.Ledger.SetWallet(r.Context(), owner, in.Wallet, in.Number, in.Signature, in.MailTo))
}

// walletUndo takes back a wallet that still waits.
func (d *CreditDeps) walletUndo(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID     int64  `json:"id"`
		MailTo string `json:"mail_to"`
	}
	owner, ok := ownerID(w, r)
	if !ok || !read(w, r, &in) || !address(w, in.MailTo) {
		return
	}
	d.answerWallet(w, r, owner, d.Ledger.UndoWallet(r.Context(), owner, in.ID, in.MailTo))
}

// answerWallet writes the wallet as it is after the change, or what stood against it.
func (d *CreditDeps) answerWallet(w http.ResponseWriter, r *http.Request, owner uuid.UUID, err error) {
	var now ledger.Wallet
	if err == nil {
		now, err = d.Ledger.WalletOf(r.Context(), owner)
	}
	out := walletJSON{Network: ledger.Network, Connect: d.Ledger.ConnectsPing()}
	if now.ID != 0 {
		out.Wallet = &walletNowJSON{ID: now.ID, Address: now.Address, SetAt: now.SetAt, UsableAt: now.UsableAt,
			Usable: now.Usable, Before: now.Before, Ping: now.Ping}
	}
	d.answer(w, r, out, err)
}

// address refuses what is no e-mail address. Nobody has to have one: a wallet can sign in
// without it.
func address(w http.ResponseWriter, to string) bool {
	if a, err := mail.ParseAddress(to); to != "" && (err != nil || a.Address != to || len(to) > longestName) {
		badRequest(w, "mail_to is not one e-mail address")
		return false
	}
	return true
}

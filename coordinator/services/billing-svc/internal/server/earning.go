package server

import (
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

// buildsOnAPage is how many builds one call returns.
const buildsOnAPage = 50

type sumJSON struct {
	Builds int   `json:"builds"`
	Amount int64 `json:"amount,string"`
}

type earningsJSON struct {
	Network     string       `json:"network"`
	Share       int          `json:"share"`
	Earned      sumJSON      `json:"earned"` // the sum of the six below
	Held        sumJSON      `json:"held"`
	Waiting     sumJSON      `json:"waiting"`
	Payable     sumJSON      `json:"payable"`
	InPayout    sumJSON      `json:"in_payout"`
	Paid        sumJSON      `json:"paid"`
	Credited    sumJSON      `json:"credited"`          // went into his balance
	InBalance   int64        `json:"in_balance,string"` // so much of it is still there
	GoesTo      string       `json:"goes_to"`           // "balance" or "wallet"
	NextPayable *time.Time   `json:"next_payable_at,omitempty"`
	Stopped     bool         `json:"stopped"`
	PayingOut   *ruleJSON    `json:"paying_out,omitempty"` // none: nothing is paid out
	Payouts     []payoutJSON `json:"payouts"`
}

type ruleJSON struct {
	From  int64 `json:"from,string"`
	Every int   `json:"every_seconds"`
}

type payoutJSON struct {
	ID           uuid.UUID  `json:"id"`
	Wallet       string     `json:"wallet"`
	Builds       int        `json:"builds"`
	Amount       int64      `json:"amount,string"`
	CreatedAt    time.Time  `json:"created_at"`
	PaidAt       *time.Time `json:"paid_at,omitempty"`
	Signature    *string    `json:"signature,omitempty"`
	ReturnedAt   *time.Time `json:"returned_at,omitempty"`
	ReturnReason string     `json:"return_reason,omitempty"`
}

type earningJSON struct {
	BuildID     string     `json:"build_id"`
	ProviderID  uuid.UUID  `json:"provider_id"`
	From        time.Time  `json:"from"`
	To          time.Time  `json:"to"`
	Minutes     int        `json:"minutes"`
	Charged     int64      `json:"charged,string"`
	Amount      int64      `json:"amount,string"`
	Paid        int64      `json:"paid,string"`
	Credited    int64      `json:"credited,string"`
	InPayout    int64      `json:"in_payout,string"`
	Payable     int64      `json:"payable,string"`
	Waiting     int64      `json:"waiting,string"`
	State       string     `json:"state"`
	Phone       bool       `json:"phone"`
	Program     bool       `json:"program,omitempty"`
	AI          bool       `json:"ai,omitempty"`
	Running     bool       `json:"running"`
	ClosedAt    time.Time  `json:"closed_at"`
	PayableFrom time.Time  `json:"payable_from"`
	WaitsUntil  *time.Time `json:"waits_until,omitempty"`
	PaidAt      *time.Time `json:"paid_at,omitempty"`
	Signature   *string    `json:"signature,omitempty"`
}

func ownerID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "ownerID"))
	if err != nil || id == uuid.Nil {
		badRequest(w, "invalid owner id")
		return uuid.Nil, false
	}
	return id, true
}

// earnings tells an owner what he earned, and each of his payouts.
func (d *CreditDeps) earnings(w http.ResponseWriter, r *http.Request) {
	owner, ok := ownerID(w, r)
	if !ok {
		return
	}
	e, err := d.Ledger.EarningsOf(r.Context(), owner)
	if err != nil {
		d.answer(w, r, nil, err)
		return
	}
	payouts, err := d.Ledger.PayoutsOf(r.Context(), owner)
	out := earningsJSON{
		Network: ledger.Network, Share: ledger.Share, Earned: sumJSON(e.Earned),
		Held: sumJSON(e.States[ledger.Held]), Waiting: sumJSON(e.States[ledger.Waiting]), Payable: sumJSON(e.States[ledger.Payable]),
		InPayout: sumJSON(e.States[ledger.InPayout]), Paid: sumJSON(e.States[ledger.Paid]),
		Credited: sumJSON(e.States[ledger.Credited]), InBalance: e.InBalance, GoesTo: e.GoesTo,
		NextPayable: e.NextPayable, Stopped: e.Stopped, Payouts: []payoutJSON{},
	}
	if open, from, every := d.Ledger.PayingOut(); open {
		out.PayingOut = &ruleJSON{From: from, Every: int(every.Seconds())}
	}
	for _, p := range payouts {
		out.Payouts = append(out.Payouts, payoutJSON(p))
	}
	d.answer(w, r, out, err)
}

// earningBuilds lists the builds of an owner, the newest first: of one state or one
// payout, and after the build "before".
func (d *CreditDeps) earningBuilds(w http.ResponseWriter, r *http.Request) {
	owner, ok := ownerID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	which := ledger.Which{State: q.Get("state"), Before: q.Get("before"), Limit: buildsOnAPage + 1}
	if which.State != "" && !slices.Contains(ledger.States, which.State) || which.Before != "" && !buildIDForm.MatchString(which.Before) {
		badRequest(w, "no such state, or no id of a build")
		return
	}
	if p := q.Get("payout"); p != "" {
		id, err := uuid.Parse(p)
		if err != nil {
			badRequest(w, "invalid payout id")
			return
		}
		which.Payout = &id
	}
	builds, err := d.Ledger.EarningBuilds(r.Context(), owner, which)
	out := struct {
		Builds []earningJSON `json:"builds"`
		More   bool          `json:"more"`
	}{Builds: []earningJSON{}, More: len(builds) > buildsOnAPage}
	for _, b := range builds[:min(len(builds), buildsOnAPage)] {
		out.Builds = append(out.Builds, earningJSON(b))
	}
	d.answer(w, r, out, err)
}

type choiceJSON struct {
	GoesTo string `json:"goes_to"` // "balance" or "wallet"
	Wallet bool   `json:"wallet"`  // he has one
}

// earningChoice tells where the earnings of an owner go.
func (d *CreditDeps) earningChoice(w http.ResponseWriter, r *http.Request) {
	owner, ok := ownerID(w, r)
	if !ok {
		return
	}
	d.tellChoice(w, r, owner)
}

func (d *CreditDeps) tellChoice(w http.ResponseWriter, r *http.Request, owner uuid.UUID) {
	to, wallet, err := d.Ledger.GoesTo(r.Context(), owner)
	d.answer(w, r, choiceJSON{GoesTo: to, Wallet: wallet}, err)
}

// chooseEarnings changes where they go. The gateway asks for the owner himself only.
func (d *CreditDeps) chooseEarnings(w http.ResponseWriter, r *http.Request) {
	owner, ok := ownerID(w, r)
	var in struct {
		GoesTo string `json:"goes_to"`
	}
	if !ok || !read(w, r, &in) {
		return
	}
	if in.GoesTo != ledger.ToBalance && in.GoesTo != ledger.ToWallet {
		badRequest(w, `"goes_to" is "balance" or "wallet"`)
		return
	}
	if err := d.Ledger.Choose(r.Context(), owner, in.GoesTo); err != nil {
		d.answer(w, r, nil, err)
		return
	}
	d.tellChoice(w, r, owner)
}

// stopPayouts keeps an owner from being paid, or ends that.
func (d *CreditDeps) stopPayouts(w http.ResponseWriter, r *http.Request) {
	owner, ok := ownerID(w, r)
	var in struct {
		said
		Stopped *bool `json:"stopped"`
	}
	if !ok || !read(w, r, &in) || !in.complete(w) {
		return
	}
	if in.Stopped == nil {
		badRequest(w, `"stopped" is needed: true or false`)
		return
	}
	d.answer(w, r, struct{}{}, d.Ledger.StopPayouts(r.Context(), owner, *in.Stopped, in.By, in.Reason))
}

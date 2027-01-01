package server

import (
	"context"
	"net/http"
	"regexp"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

var fingerprint = regexp.MustCompile(`^[0-9a-f]{64}$`)

// payVPNMonth takes a month of the VPN from a balance, for an owner or admin whom gateway-bff has checked. The app
// has made the fingerprint, so the same tap is one month however often it arrives. shares: gateway-bff has heard from
// vpn-svc that the buyer's home is a place of the VPN for others.
func (d *CreditDeps) payVPNMonth(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID uuid.UUID `json:"workspace_id"`
		Paid        string    `json:"paid"`
		Most        int64     `json:"most,string"`
		By          string    `json:"by"`
		Shares      bool      `json:"shares"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.WorkspaceID == uuid.Nil || !fingerprint.MatchString(in.Paid) || in.Most < 0 || !plain(longestName, in.By) {
		badRequest(w, "workspace_id, paid (64 hex), most and by are needed")
		return
	}
	if !d.VPNMonths {
		d.answer(w, r, nil, &ledger.Refusal{Code: ledger.NotOffered, Message: "a month of the VPN is not sold here yet"})
		return
	}
	cost, err := d.Ledger.PayVPNMonth(r.Context(), in.WorkspaceID, in.Paid, in.Most, in.By, in.Shares)
	d.answer(w, r, struct {
		Charged int64 `json:"charged,string"`
	}{cost}, err)
}

// vpnMonthPaid says whether a month is paid, for the page that makes it longer: it pays the first one that is not. It
// does not say by whom, and it answers also when none is sold any more.
func (d *CreditDeps) vpnMonthPaid(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paid string `json:"paid"`
	}
	if !read(w, r, &in) {
		return
	}
	if !fingerprint.MatchString(in.Paid) {
		badRequest(w, "paid (64 hex) is needed")
		return
	}
	yes, err := d.Ledger.VPNMonthPaid(r.Context(), in.Paid)
	d.answer(w, r, struct {
		Paid bool `json:"paid"`
	}{yes}, err)
}

// claimVPNMonth uses a paid month, for vpn-svc. It works also when none is sold any more: whoever has paid gets it.
func (d *CreditDeps) claimVPNMonth(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Open  string `json:"open"`
		Claim string `json:"claim"`
	}
	if !read(w, r, &in) {
		return
	}
	if !fingerprint.MatchString(in.Open) || !fingerprint.MatchString(in.Claim) {
		badRequest(w, "open and claim (64 hex each) are needed")
		return
	}
	d.answer(w, r, struct{}{}, d.Ledger.ClaimVPNMonth(r.Context(), in.Open, in.Claim))
}

// deleteVPNNumber deletes the number of a device, for vpn-svc. The same call again is right too: the customer that is
// made from the number is always the same.
func (d *CreditDeps) deleteVPNNumber(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Number string `json:"number"`
	}
	if !read(w, r, &in) {
		return
	}
	if !consumerAccountNumberRe.MatchString(in.Number) {
		badRequest(w, "number (16 digits) is needed")
		return
	}
	customer := deriveConsumerWorkspaceID(in.Number)
	known, err := d.Ledger.DeleteVPNCustomer(r.Context(), customer, hashKey(in.Number))
	d.answer(w, r, struct {
		Customer uuid.UUID `json:"customer"`
		Known    bool      `json:"known"`
	}{customer, known}, err)
}

// vpnMonth is what a month costs now; nil without a price. shares is a person whose home is a place of the VPN.
func (d *CreditDeps) vpnMonth(ctx context.Context, shares string) (*int64, error) {
	price, err := d.Ledger.VPNMonth(ctx)
	if err != nil || price == 0 {
		return nil, err
	}
	if shares != "" {
		free, err := d.Ledger.FreeVPNMonth(ctx, shares)
		if err != nil {
			return nil, err
		}
		if free {
			price = 0
		}
	}
	return &price, nil
}

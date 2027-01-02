package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
)

// The VPN of a signed-in device, paid by the gigabyte (docs/contracts/account-app-v1.md).

type vpnPaidFrom struct {
	Available int64  `json:"available,string"`
	Price     int64  `json:"price_per_gb,string"`
	Empty     bool   `json:"empty,omitempty"`
	Frozen    bool   `json:"frozen,omitempty"`
	KeyEnded  bool   `json:"key_ended,omitempty"`
	Gift      string `json:"gift,omitempty"`
}

func paidFrom(b ledger.VPNBalance) vpnPaidFrom {
	return vpnPaidFrom{Available: b.Available, Price: b.Price, Empty: b.Empty, Frozen: b.Frozen, KeyEnded: b.KeyEnded}
}

// vpnBalance is what vpn-svc asks before it lets a device in.
func (d *CreditDeps) vpnBalance(w http.ResponseWriter, r *http.Request) {
	workspace, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		badRequest(w, "invalid workspace id")
		return
	}
	b, err := d.Ledger.VPNBalance(r.Context(), workspace)
	d.answer(w, r, paidFrom(b), err)
}

// mostOfAConnection is more than a connection can carry while its key is good: a larger number is a mistake of the caller.
const mostOfAConnection = 1 << 50

// chargeVPN hears from vpn-svc how much a connection has used since it began. The same count may come again.
func (d *CreditDeps) chargeVPN(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Connection uuid.UUID `json:"connection"`
		Workspace  uuid.UUID `json:"workspace_id"`
		Key        uuid.UUID `json:"key_id"`
		Bytes      int64     `json:"bytes"`
		Counted    int64     `json:"counted"`
		Free       bool      `json:"free"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.Connection == uuid.Nil || in.Workspace == uuid.Nil || in.Key == uuid.Nil || in.Bytes < 0 || in.Bytes > mostOfAConnection || in.Counted < 0 || in.Counted > mostOfAConnection {
		badRequest(w, "connection, workspace_id, key_id and bytes are needed")
		return
	}
	b, err := d.Ledger.ChargeVPN(r.Context(), ledger.VPNUse{
		Connection: in.Connection, Workspace: in.Workspace, Key: in.Key, Bytes: in.Bytes, Counted: in.Counted, Free: in.Free,
	})
	d.answer(w, r, paidFrom(b), err)
}

// startVPN gives a person the first GRID, once, and says what there is. gateway-bff has checked that the workspace is
// the person's own.
func (d *CreditDeps) startVPN(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Workspace uuid.UUID `json:"workspace_id"`
		Person    uuid.UUID `json:"person"`
	}
	if !read(w, r, &in) {
		return
	}
	if in.Workspace == uuid.Nil || in.Person == uuid.Nil {
		badRequest(w, "workspace_id and person are needed")
		return
	}
	given, err := d.Ledger.StartVPN(r.Context(), in.Person, in.Workspace)
	if err != nil {
		d.answer(w, r, nil, err)
		return
	}
	b, err := d.Ledger.VPNBalance(r.Context(), in.Workspace)
	out := paidFrom(b)
	if out.Gift = "waiting"; given {
		out.Gift = "given"
	}
	d.answer(w, r, out, err)
}

//go:build integration

package builds

import (
	"encoding/json"
	"net/http"
	"testing"
)

// ownerReads checks what the owner of the Mac reads while the phone is in its n-th minute, as
// gateway-bff asks for it: what the customer has paid until then, whatever is booked of it.
func (p *phone) ownerReads(t *testing.T, n int) {
	t.Helper()
	var mac string
	if err := p.w.gateway.db.QueryRow(p.ctx, `SELECT record->>'provider_id' FROM build_gateway_builds WHERE id = $1`, p.order).Scan(&mac); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Running []struct {
			BuildID string `json:"build_id"`
			Minutes int    `json:"minutes"`
			Charged int64  `json:"charged,string"`
			Phone   bool   `json:"phone"`
			Own     bool   `json:"own"`
		} `json:"running"`
	}
	code, body := call(t, http.DefaultClient, "GET", p.w.gateway.url()+"/internal/v1/owners/"+p.owner.id+"/running?provider="+mac, p.w.serviceToken, "")
	if err := json.Unmarshal([]byte(body), &got); code != 200 || err != nil || len(got.Running) != 1 {
		t.Fatalf("what runs on his Mac: %d %s", code, body)
	}
	if r := got.Running[0]; r.BuildID != p.order || !r.Phone || r.Own || r.Minutes != n || r.Charged != int64(n)*minute {
		t.Errorf("in minute %d he reads %+v", n, r)
	}
}

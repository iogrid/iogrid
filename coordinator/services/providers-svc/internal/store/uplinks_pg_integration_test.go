//go:build integration

package store

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

// The address of one of our computers in a cloud stays, and that of a home changes. The address of the third one is
// from before we wrote addresses down: it is measured from the day on which we saw it first.
func TestPG_Uplinks(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx, st := t.Context(), NewPostgres(pool)
	book := st.(AddressBook)
	now := time.Now()
	weeksAgo := func(n int) time.Time { return now.Add(-time.Duration(n) * 7 * 24 * time.Hour) }

	computer := func(name, address string, asn uint32) string {
		p := &Provider{ID: uuid.NewString(), OwnerUserID: uuid.NewString(), DisplayName: name, PublicKey: []byte(name),
			NetworkInfo: NetworkInfo{PublicIP: address, ASN: asn}, RegisteredAt: weeksAgo(9), LastSeenAt: now}
		if err := st.CreateProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	set := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	cloud, home := computer("cloud", "203.0.113.7", 16509), computer("home", "198.51.100.34", 3320)
	before, none := computer("before", "192.0.2.9", 64500), computer("none", "", 0)
	set(`UPDATE provider_addresses SET since = $1 WHERE provider_id = $2`, weeksAgo(3), cloud)
	set(`UPDATE provider_addresses SET since = $1 WHERE provider_id = $2`, weeksAgo(3), home)
	if _, err := st.UpdateProvider(ctx, home, []byte("home"), func(p *Provider) { p.NetworkInfo.PublicIP = "198.51.100.35" }); err != nil {
		t.Fatal(err)
	}
	set(`UPDATE provider_addresses SET since = NULL WHERE provider_id = $1`, before)

	want := map[string]uplink.Uplink{
		cloud:  {Kind: uplink.DataCenter, Address: uplink.Fixed},
		home:   {Kind: uplink.Home, Address: uplink.Changing},
		before: {Kind: uplink.Unknown, Address: uplink.Unknown},
		none:   {Kind: uplink.Unknown, Address: uplink.Unknown},
	}
	check := func(when string) {
		t.Helper()
		got, err := book.Uplinks(ctx, cloud, home, before, none, uuid.NewString())
		if err != nil || len(got) != len(want) {
			t.Fatalf("%s: %+v, %v", when, got, err)
		}
		for id, u := range want {
			if got[id] != u {
				t.Errorf("%s: %+v, want %+v", when, got[id], u)
			}
		}
	}
	check("today")
	set(`UPDATE provider_addresses SET noted_at = $1 WHERE provider_id = $2`, weeksAgo(2), before)
	want[before] = uplink.Uplink{Kind: uplink.Unknown, Address: uplink.Fixed}
	check("two weeks after the first day")

	if got, err := book.Uplinks(ctx); err != nil || len(got) != 0 {
		t.Errorf("of nobody: %+v, %v", got, err)
	}
}

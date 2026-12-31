//go:build integration

package store

import (
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A home gets another address. A report of misuse from before finds the computer that had the address then, and not the
// one that has it today.
func TestPG_WhoHadAnAddress(t *testing.T) {
	pool, _, cleanup := pgFixture(t)
	defer cleanup()
	ctx, st := t.Context(), NewPostgres(pool)
	book := st.(AddressBook)
	now := time.Now()
	ago := func(hours int) time.Time { return now.Add(-time.Duration(hours) * time.Hour) }

	computer := func(name, address string) *Provider {
		p := &Provider{ID: uuid.NewString(), OwnerUserID: uuid.NewString(), DisplayName: name, PublicKey: []byte(name),
			NetworkInfo: NetworkInfo{PublicIP: address}, RegisteredAt: ago(1000), LastSeenAt: now}
		if err := st.CreateProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	moves := func(p *Provider, address string) {
		if _, err := st.UpdateProvider(ctx, p.ID, p.PublicKey, func(p *Provider) { p.NetworkInfo.PublicIP = address }); err != nil {
			t.Fatal(err)
		}
	}
	set := func(sql string, args ...any) {
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	who := func(when, address string, from, to time.Time, want ...*Provider) {
		t.Helper()
		got, err := book.HadAddress(ctx, netip.MustParseAddr(address), from, to)
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, h := range got {
			names[h.ProviderID] = true
		}
		if len(got) != len(want) {
			t.Errorf("%s: %+v", when, got)
		}
		for _, p := range want {
			if !names[p.ID] {
				t.Errorf("%s: %s is missing in %+v", when, p.DisplayName, got)
			}
		}
	}

	first := computer("first", "192.0.2.7")
	moves(first, "192.0.2.7") // the same one: nothing is written
	moves(first, "192.0.2.8")
	second := computer("second", "192.0.2.7")
	set(`UPDATE provider_addresses SET since = $1, until = $2 WHERE provider_id = $3 AND address = '192.0.2.7'`, ago(50), ago(20), first.ID)
	set(`UPDATE provider_addresses SET since = $1 WHERE provider_id = $2 AND address = '192.0.2.8'`, ago(20), first.ID)
	set(`UPDATE provider_addresses SET since = $1 WHERE provider_id = $2`, ago(10), second.ID)

	who("then", "192.0.2.7", ago(31), ago(29), first)
	who("today", "192.0.2.7", ago(1), now, second)
	who("over both", "192.0.2.7", ago(21), now, first, second)
	who("between the two", "192.0.2.7", ago(15), ago(14))
	who("too early", "192.0.2.7", ago(60), ago(55))
	who("nobody's", "192.0.2.99", ago(60), now)
	who("written like IPv6", "::ffff:192.0.2.7", ago(1), now, second)

	// It was not heard of since: whether it still had the address nobody knows.
	set(`UPDATE providers SET last_seen_at = $1 WHERE id = $2`, ago(8), second.ID)
	who("silent", "192.0.2.7", ago(2), now)
	who("before it was silent", "192.0.2.7", ago(9), ago(7), second)

	six := computer("six", "2001:db8:1:2::3")
	set(`UPDATE provider_addresses SET since = NULL WHERE provider_id = $1`, six.ID)
	who("the same home over IPv6", "2001:db8:1:2:aaaa::1", ago(500), ago(499), six)
	who("another home", "2001:db8:1:3::3", ago(500), now)

	// A month after it has another one, an address is forgotten; the one it has stays.
	set(`UPDATE provider_addresses SET until = $1 WHERE provider_id = $2 AND until IS NOT NULL`, ago(31*24+1), first.ID)
	if err := book.ForgetAddresses(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM provider_addresses WHERE provider_id = $1`, first.ID).Scan(&left); err != nil || left != 1 {
		t.Errorf("%d addresses of the first one are left, %v", left, err)
	}

	moves(second, "") // its owner has left
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM provider_addresses WHERE provider_id = $1 AND until IS NULL`, second.ID).Scan(&left); err != nil || left != 0 {
		t.Errorf("it has no address any more, and %d are open, %v", left, err)
	}
}

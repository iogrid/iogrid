//go:build integration

package store

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPostgres_WhatAnOperatorSees(t *testing.T) {
	pool, done := newPostgresPool(t)
	defer done()
	wipeAndMigrate(t, pool)
	ctx := t.Context()
	s := NewPostgres(pool).(*pgStore)
	const anna, ben = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	mac, mini := uuid.NewString(), uuid.NewString()
	order := func(customer, kind, status, began, ended string, machines ...string) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO workloads (id, workspace_id, type, status, submitted_at, started_at, finished_at)
			VALUES ($1, $2, $3, $4, now() - $5::interval, now() - $5::interval, now() - NULLIF($6, '')::interval)`, id, customer, kind, status, began, ended); err != nil {
			t.Fatal(err)
		}
		for i, m := range machines {
			if _, err := pool.Exec(ctx, `INSERT INTO workload_assignments (id, workload_id, provider_id, created_at, latest_status)
				VALUES ($1, $2, $3, now() - $4::interval + make_interval(secs => $5), $6)`, uuid.New(), id, m, began, i, status); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	old := order(anna, "ios_build", "succeeded", "40 days", "39 days", mac)
	two := order(anna, "ios_build", "succeeded", "3 hours", "2 hours", mini, mac)
	bad := order(ben, "android_build", "failed", "90 minutes", "80 minutes", mac)
	now := order(ben, "program", "running", "1 minute", "", mini)
	waits := order(anna, "ios_build", "queued", "10 seconds", "")
	if _, err := pool.Exec(ctx, `INSERT INTO build_macs (provider_id, last_poll_at, platforms, cannot_build) VALUES
		($1, now(), '{ios,android}', 'it is busy'), ($2, now() - interval '1 day', '{}', 'old news')`, mac, mini); err != nil {
		t.Fatal(err)
	}

	offers, err := s.Offers(ctx, time.Now().Add(-5*time.Minute))
	if err != nil || len(offers) != 2 {
		t.Fatalf("%+v, %v", offers, err)
	}
	for _, o := range offers {
		switch o.ID {
		case mac:
			if !slices.Equal(o.Platforms, []string{"ios", "android"}) || o.CannotBuild != "it is busy" || o.Open != 0 || o.Month != 2 || o.Seconds != 3600+600 {
				t.Errorf("the Mac: %+v", o)
			}
		case mini:
			if len(o.Platforms) != 0 || o.CannotBuild != "" || o.Open != 1 || o.Month != 2 {
				t.Errorf("the mini, silent since yesterday: %+v", o)
			}
		}
	}

	hour, then := time.Now().Add(-time.Hour), time.Now().Add(-150*time.Minute)
	for name, c := range map[string]struct {
		which WhichOrders
		want  []string
	}{
		"all":             {WhichOrders{Limit: 9}, []string{waits, now, bad, two, old}},
		"the first two":   {WhichOrders{Limit: 2}, []string{waits, now}},
		"open":            {WhichOrders{Limit: 9, OnlyOpen: true}, []string{waits, now}},
		"of anna":         {WhichOrders{Limit: 9, Customer: anna}, []string{waits, two, old}},
		"on the mini":     {WhichOrders{Limit: 9, Machine: mini}, []string{now, two}},
		"before the hour": {WhichOrders{Limit: 9, Before: &hour}, []string{bad, two, old}},
		"since the hour":  {WhichOrders{Limit: 9, Since: &hour}, []string{waits, now}},
		"on the Mac then": {WhichOrders{Limit: 9, Machine: mac, Since: &then, Before: &hour}, []string{bad, two}},
		"by its number":   {WhichOrders{Limit: 9, Order: bad}, []string{bad}},
	} {
		all, err := s.Orders(ctx, c.which)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, o := range all {
			got = append(got, o.ID)
			if o.ID == two && (o.Machine != mac || o.Computers != 2 || o.Customer != anna || o.Kind != "ios_build") {
				t.Errorf("%s: %+v", name, o)
			}
			if o.ID == waits && (o.Machine != "" || o.Computers != 0 || o.Ended != nil) {
				t.Errorf("%s: %+v", name, o)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}

	days, err := s.OrderDays(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	orders, failed, seconds := 0, 0, int64(0)
	for _, d := range days {
		orders, failed, seconds = orders+d.Orders, failed+d.Failed, seconds+d.Seconds
	}
	if orders != 4 || failed != 1 || seconds != 3600+600 {
		t.Errorf("three days: %+v", days)
	}

	// Of the first two connections nobody has written down that they began: one of last week was not there an hour ago.
	// Of the others it is known, however long ago they began.
	home := uuid.NewString()
	order(ben, TypeBandwidth, "dispatched", "7 days", "", home)
	proxy := order(ben, TypeBandwidth, "dispatched", "100 minutes", "", home)
	order(ben, TypeBandwidth, "succeeded", "90 minutes", "80 minutes", home)
	open := order(ben, TypeBandwidth, "running", "8 days", "", home)
	ended := order(ben, TypeBandwidth, "succeeded", "9 days", "30 minutes", home)
	gone := order(ben, TypeBandwidth, "cancelled", "10 days", "30 minutes", home)
	// Nobody has written down when these began. The computers had called the first two rejected at once: one may have been
	// there, one of last week was not. The third has carried nothing, the fourth could not be sent to this computer.
	refused := order(ben, TypeBandwidth, "rejected", "99 minutes", "98 minutes", home)
	never := []string{refused, order(ben, TypeBandwidth, "rejected", "7 days", "1 minute", home), order(ben, TypeBandwidth, "succeeded", "5 minutes", "4 minutes", home)}
	if _, err := pool.Exec(ctx, `UPDATE workloads SET started_at = NULL WHERE id = ANY ($1::uuid[]) OR status = 'dispatched'`, never); err != nil {
		t.Fatal(err)
	}
	elsewhere := order(ben, TypeBandwidth, "running", "3 minutes", "", home, mini)
	if _, err := pool.Exec(ctx, `UPDATE workload_assignments SET latest_status = CASE workload_id WHEN $1 THEN 'rejected' ELSE 'dispatched' END
		WHERE (workload_id = $1 OR workload_id = ANY ($2::uuid[])) AND provider_id = $3`, elsewhere, never, home); err != nil {
		t.Fatal(err)
	}
	all, err := s.Orders(ctx, WhichOrders{Limit: 9, Machine: home, Since: &hour})
	var got []string
	for _, o := range all {
		got = append(got, o.ID)
		if o.ID == refused && o.Ended != nil {
			t.Errorf("an end that nobody knows: %+v", o)
		}
	}
	if want := []string{refused, proxy, open, ended, gone}; err != nil || !slices.Equal(got, want) {
		t.Errorf("the proxy connections: %v, want %v, %v", got, want, err)
	}
}

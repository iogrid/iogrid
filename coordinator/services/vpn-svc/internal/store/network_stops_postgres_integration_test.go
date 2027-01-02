//go:build integration

package store

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

// A stop holds as long as it was given, and its address is gone with it.
func TestPostgresNetworkStops(t *testing.T) {
	pool, cleanup := newPostgresFixture(t)
	defer cleanup()
	stops, ctx := NewNetworkStops(pool), t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	has := func(when, network string, want bool) {
		t.Helper()
		if is, err := stops.Has(ctx, network); err != nil || is != want {
			t.Errorf("%s, %s: %v, %v", when, network, is, err)
		}
	}
	const day, home, forEver = "203.0.113.7", "2001:db8:1:2::/64", "203.0.113.9"
	must(stops.Stop(ctx, day, "many_new", 24*time.Hour))
	must(stops.Stop(ctx, home, "trial", 7*24*time.Hour))
	must(stops.Stop(ctx, forEver, "misuse", 0))
	has("stopped", day, true)
	has("stopped", home, true)
	has("stopped", forEver, true)
	has("another one", "203.0.113.8", false)
	all, err := stops.All(ctx)
	must(err)
	if len(all) != 3 || all[0].Network != forEver || all[0].Until != nil || all[2].Network != day || all[2].Until == nil || all[2].Until.Sub(all[2].At) != 24*time.Hour {
		t.Fatalf("the list: %+v", all)
	}

	must(stops.Stop(ctx, home, "misuse", 0))
	if all, err = stops.All(ctx); err != nil || len(all) != 3 || all[0].Network != home || all[0].Why != "misuse" || all[0].Until != nil {
		t.Errorf("stopped once more: %+v, %v", all, err)
	}
	must(stops.Lift(ctx, home))
	must(stops.Lift(ctx, home))
	has("lifted", home, false)

	if _, err := pool.Exec(ctx, `UPDATE vpn_network_stops SET until = now() WHERE network = $1`, day); err != nil {
		t.Fatal(err)
	}
	has("when its time is over", day, false)
	if all, err = stops.All(ctx); err != nil || len(all) != 1 {
		t.Errorf("when its time is over: %+v, %v", all, err)
	}
	running, stop := context.WithCancel(ctx)
	defer stop()
	go ForgetEveryHour(running, pool, slog.New(slog.DiscardHandler))
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var left int
		must(pool.QueryRow(ctx, `SELECT count(*) FROM vpn_network_stops WHERE network = $1`, day).Scan(&left))
		if left == 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the address is still there")
		}
	}
	has("after that", forEver, true)
}

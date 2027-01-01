//go:build integration

package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestTraffic_SomebodyIsToldWhenTheVPNHasNoExitOrTheyCarryNothing(t *testing.T) {
	tr, p, machine, connect := traffic(t)
	ctx := context.Background()
	set := func(sql string, args ...any) {
		t.Helper()
		if _, err := p.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	look := func(what string, want ...string) {
		t.Helper()
		told := map[string]string{}
		if err := tr.TellOfExits(ctx, func(_ context.Context, kind, reference, text string) error {
			if reference != time.Now().UTC().Format(time.DateOnly) {
				t.Errorf("%s: the reference is %q, so it comes more than once a day", what, reference)
			}
			told[kind] = text
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if len(told) != len(want)/2 {
			t.Errorf("%s: told %v", what, told)
		}
		for i := 0; i < len(want); i += 2 {
			if !strings.Contains(told[want[i]], want[i+1]) {
				t.Errorf("%s: %s says %q, want %q in it", what, want[i], told[want[i]], want[i+1])
			}
		}
	}

	look("nobody has sent anything")
	id, run := connect(uuid.New()), uuid.New()
	add(t, tr, machine, run, 1, Measured{SessionID: id, BytesIn: asked - 1})
	look("a phone that has hardly asked")
	add(t, tr, machine, run, 1, Measured{SessionID: id, BytesIn: 30_000})
	look("nothing comes back", "vpn_exits_silent", "through 1 of the 1 computers that are there, and nothing comes back. They are: de-frankfurt ("+machine.String())
	add(t, tr, machine, run, 1, Measured{SessionID: id, BytesIn: 5_000_000, BytesOut: 40_000})
	look("somebody sends a large file")

	set(`UPDATE vpn_traffic_hours SET hour = hour - interval '1 hour', bytes_out = 0`)
	look("it was so in the hour before, and nobody has tried since", "vpn_exits_silent", "de-frankfurt")
	set(`INSERT INTO vpn_traffic_hours VALUES (date_trunc('hour', now()), $1, 50000, 900000)`, machine)
	look("it works again")

	set(`UPDATE vpn_providers SET last_seen_at = now() - interval '6 minutes'`)
	look("the only computer has gone", "vpn_no_exit", "The last one was heard of at ")
	set(`UPDATE vpn_providers SET last_seen_at = now(), status = 'stopped'`)
	look("the only one is stopped by hand", "vpn_no_exit", "nobody can connect")
	set(`TRUNCATE vpn_providers CASCADE`)
	look("there never was one")
}

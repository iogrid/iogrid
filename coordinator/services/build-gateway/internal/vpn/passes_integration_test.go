//go:build integration

package vpn

import (
	"context"
	"errors"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run: BUILD_GATEWAY_TEST_DATABASE_URL=postgres://… go test -tags integration ./internal/vpn
func realPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// inOneDay waits when a new day is about to begin: these tests count what was used today.
func inOneDay() {
	now := time.Now().UTC()
	if left := now.Truncate(24 * time.Hour).Add(24 * time.Hour).Sub(now); left < 20*time.Second {
		time.Sleep(left + time.Second)
	}
}

func TestTheTable(t *testing.T) {
	inOneDay()
	ctx, pool := t.Context(), realPool(t)
	table := NewTable(pool)
	// Where the VPN was never on there is no table, and whoever leaves has nothing in it.
	if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS vpn_devices, vpn_amounts`); err != nil {
		t.Fatal(err)
	}
	if err := table.EndAll(ctx, "somebody"); err != nil {
		t.Error(err)
	}
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			if err := table.EnsureSchema(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	const me, other = "me-of-the-vpn-test", "another-of-the-vpn-test"
	clean := func(ctx context.Context) {
		for _, who := range []string{me, other} {
			_ = table.EndAll(ctx, who)
		}
	}
	clean(ctx)
	t.Cleanup(func() { clean(context.WithoutCancel(ctx)) })

	made, pass, err := table.Make(ctx, me, "computer", "Study", "iPhone")
	if err != nil || len(pass) != passLetters || made.ID == "" || made.Owner != me || made.Computer != "computer" || made.ComputerName != "Study" || made.Name != "iPhone" || made.UsedAt != nil {
		t.Fatalf("%+v, %d letters, %v", made, len(pass), err)
	}
	if target, ok := target(pass + ":1"); !ok {
		t.Errorf("the pass has other letters: %s", target)
	}
	found, err := table.Find(ctx, pass)
	if err != nil || found.ID != made.ID || found.Owner != me {
		t.Errorf("%+v, %v", found, err)
	}
	if _, err := table.Find(ctx, pass[:42]+"-"); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	// The pass is nowhere in the table.
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_devices d WHERE d::text LIKE '%' || $1::text || '%'`, pass).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d rows have it, %v", rows, err)
	}

	for want := int64(700); want <= 1400; want += 700 {
		if today, err := table.Count(ctx, made.ID, made.Amount, 700); err != nil || today != want {
			t.Errorf("%d, %v", today, err)
		}
	}
	if found, _ = table.Find(ctx, pass); found.Today != 1400 || found.UsedAt == nil {
		t.Errorf("%+v", found)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_amounts SET day = day - 1 WHERE device_id = $1`, made.ID); err != nil {
		t.Fatal(err)
	}
	if found, _ = table.Find(ctx, pass); found.Today != 0 {
		t.Errorf("yesterday counts today: %+v", found)
	}
	// Nobody needs the amount of yesterday.
	var kept int64
	if err := errors.Join(table.Tidy(ctx), pool.QueryRow(ctx, `SELECT bytes FROM vpn_amounts WHERE device_id = $1`, made.ID).Scan(&kept)); err != nil || kept != 0 {
		t.Errorf("%d bytes of yesterday are kept, %v", kept, err)
	}
	if today, err := table.Count(ctx, made.ID, made.Amount, 5); err != nil || today != 5 {
		t.Errorf("%d, %v", today, err)
	}
	if err := errors.Join(table.Tidy(ctx), pool.QueryRow(ctx, `SELECT bytes FROM vpn_amounts WHERE device_id = $1`, made.ID).Scan(&kept)); err != nil || kept != 5 {
		t.Errorf("%d bytes of today are kept, %v", kept, err)
	}

	// As many at once as there may be, and no more.
	made2 := make(chan error, 2*maxDevices)
	for range cap(made2) {
		all.Go(func() {
			_, _, err := table.Make(ctx, me, "computer", "Study", "iPad")
			made2 <- err
		})
	}
	all.Wait()
	close(made2)
	good := 0
	for err := range made2 {
		if err == nil {
			good++
		} else if !errors.Is(err, ErrTooMany) {
			t.Error(err)
		}
	}
	if of, err := table.Of(ctx, me); err != nil || good != maxDevices-1 || len(of) != maxDevices || of[maxDevices-1].ID != made.ID {
		t.Errorf("%d were made, %+v, %v", good, of, err)
	}
	if of, err := table.Of(ctx, other); err != nil || len(of) != 0 {
		t.Errorf("%+v, %v", of, err)
	}

	if err := table.End(ctx, other, made.ID); !errors.Is(err, ErrNone) {
		t.Errorf("somebody else ends it: %v", err)
	}
	if err := table.End(ctx, me, made.ID); err != nil {
		t.Error(err)
	}
	if err := table.End(ctx, me, made.ID); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	if _, err := table.Find(ctx, pass); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	if _, err := table.Count(ctx, made.ID, made.Amount, 5); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	if _, err := table.Count(ctx, "none", "none", 5); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	// Nothing of a person who leaves stays.
	if _, _, err := table.Make(ctx, other, "computer", "Study", "iPad"); err != nil {
		t.Fatal(err)
	}
	left := func(who string, want int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM vpn_devices WHERE owner_id = $1) + (SELECT count(*) FROM vpn_amounts WHERE owner_id = $1)`, who).Scan(&rows); err != nil || rows != want {
			t.Errorf("%s: %d rows, %v", who, rows, err)
		}
	}
	left(me, 2*maxDevices-1) // and what the one has used until the day is over
	for range 2 {
		if err := table.EndAll(ctx, me); err != nil {
			t.Error(err)
		}
	}
	left(me, 0)
	left(other, 2)
}

// What may go through in a day outlives its device, and the next one has it.
func TestTheAmountOutlivesItsDevice(t *testing.T) {
	inOneDay()
	ctx, table := t.Context(), NewTable(realPool(t))
	if err := table.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	who := uuid.NewString()
	t.Cleanup(func() { _ = table.EndAll(context.WithoutCancel(ctx), who) })
	add := func(want int64) Device {
		t.Helper()
		d, pass, err := table.Make(ctx, who, "computer", "Study", "iPhone")
		if err != nil || d.Today != want {
			t.Errorf("it begins with %d and not with %d, %v", d.Today, want, err)
		}
		if found, err := table.Find(ctx, pass); err != nil || found.Amount != d.Amount || found.Today != want {
			t.Errorf("%+v, %v", found, err)
		}
		return d
	}
	uses := func(d Device, bytes int64) {
		t.Helper()
		if _, err := table.Count(ctx, d.ID, d.Amount, bytes); err != nil {
			t.Error(err)
		}
	}
	end := func(d Device) {
		t.Helper()
		if err := table.End(ctx, who, d.ID); err != nil {
			t.Error(err)
		}
	}
	one, two, three := add(0), add(0), add(0)
	uses(one, 5)
	uses(two, 9)
	uses(three, 7)
	end(one)
	end(two)
	// What still arrives for a device that is gone counts, and its pass is gone all the same.
	if _, err := table.Count(ctx, two.ID, two.Amount, 100); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	next := add(109)
	if _, err := table.Count(ctx, two.ID, two.Amount, 1); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	if of, err := table.Of(ctx, who); err != nil || len(of) != 2 || of[0].ID != next.ID || of[0].Today != 110 || of[1].Today != 7 {
		t.Errorf("%+v, %v", of, err)
	}
	add(5)
	fourth := add(0) // nobody has ended any more than those
	// Two at the same moment do not get the same one.
	uses(fourth, 3)
	end(fourth)
	end(three)
	var both [2]Device
	var all sync.WaitGroup
	for i := range both {
		all.Go(func() {
			var err error
			if both[i], _, err = table.Make(ctx, who, "computer", "Study", "iPhone"); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if both[0].Amount == both[1].Amount || both[0].Today+both[1].Today != 10 {
		t.Errorf("%+v", both)
	}

	// The next day everybody begins anew, and what has no device is forgotten.
	end(both[0])
	if _, err := table.pool.Exec(ctx, `UPDATE vpn_amounts SET day = day - 1 WHERE owner_id = $1`, who); err != nil {
		t.Fatal(err)
	}
	add(0)
	amounts := func(want int) {
		t.Helper()
		var rows int
		if err := table.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_amounts WHERE owner_id = $1`, who).Scan(&rows); err != nil || rows != want {
			t.Errorf("%d amounts and not %d, %v", rows, want, err)
		}
	}
	amounts(5)
	if err := table.Tidy(ctx); err != nil {
		t.Error(err)
	}
	amounts(4)
}

// A pass is taken back while forty connections come at once, half of them given up within 2 ms: none goes on.
func TestThePassEndsHoweverManyComeAtOnce(t *testing.T) {
	table := NewTable(realPool(t))
	if err := table.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	w.its.connect(t, w.line)
	w.Passes = table
	for try := range 40 {
		d, pass, err := table.Make(t.Context(), owner, home, "Study", "iPhone")
		if err != nil {
			t.Fatal(err)
		}
		p := w.phone(pass)
		p.refusal(t, "nothing") // its connection to us stands
		w.forget()
		var all sync.WaitGroup
		stand := make(chan *tunnel, 40)
		for n := range cap(stand) {
			ctx, giveUp := context.WithCancel(t.Context())
			defer giveUp()
			if n%2 == 0 {
				time.AfterFunc(time.Duration(n*50)*time.Microsecond, giveUp)
			}
			all.Go(func() {
				if conn, err := p.connect(ctx, "shop.example:443"); err == nil && conn.resp.StatusCode == http.StatusOK && n%2 == 1 {
					stand <- conn
				}
			})
		}
		all.Wait()
		close(stand)
		if len(stand) == 0 {
			t.Errorf("try %d: none stands", try)
		}
		if err := table.End(t.Context(), owner, d.ID); err != nil {
			t.Fatal(err)
		}
		w.End(d.ID)
		for conn := range stand {
			conn.breaksOff(t)
		}
		if t.Failed() {
			t.Fatalf("at try %d", try)
		}
	}
}

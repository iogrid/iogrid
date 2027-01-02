//go:build integration

// The ledger on a real PostgreSQL, with many connections at once.
//
// DATABASE_URL must name a throwaway database: every test drops what is in it.
// scripts/go-integration.sh gives it one.
package ledger

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib" // the driver of db.MigrateUpFS

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/db"
)

const (
	minutePrice = Grid / 2
	connections = 50
	who         = "11111111-1111-4111-8111-111111111111"
)

// wide lets every test but the one of the limits ignore them.
var wide = Limits{
	MinutesPerDay: 1_000_000, OpenBuilds: 1_000_000, BuildsPerHour: 1_000_000, WorkspaceOpenBuilds: 1_000_000,
	OpenPrograms: 1_000_000, ProgramsPerHour: 1_000_000, AIPerDay: 1_000_000 * Grid,
	GrantMax: 1_000_000 * Grid, GrantsPerDay: 1_000_000 * Grid, VPNStartsPerDay: 1_000_000 * Grid, BookedPerDay: 1_000_000 * Grid,
	Site: "iogrid.example",
}

// fresh returns a ledger on an empty database. At the end of the test every
// balance must be the sum of its entries, and what the holds say.
func fresh(t *testing.T, limits Limits) *Ledger {
	t.Helper()
	return migrated(t, limits, store.Migrations)
}

// migrated is fresh with these migrations only.
func migrated(t *testing.T, limits Limits, files fs.FS) *Ledger {
	t.Helper()
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL is not set")
	}
	pool := connect(t, nil)
	if _, err := pool.Exec(t.Context(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	migrate(t, files)
	t.Cleanup(func() { checkSums(t, pool) })
	return New(pool, limits)
}

func migrate(t *testing.T, files fs.FS) {
	t.Helper()
	if err := db.MigrateUpFS(t.Context(), os.Getenv("DATABASE_URL"), files, "migrations"); err != nil {
		t.Fatal(err)
	}
}

func connect(t *testing.T, dial func(context.Context, string, string) (net.Conn, error)) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = connections
	if dial != nil {
		cfg.ConnConfig.DialFunc = dial
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func checkSums(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	// A test of older tables ends on the newest: the sums are read with those.
	if err := db.MigrateUpFS(context.Background(), os.Getenv("DATABASE_URL"), store.Migrations, "migrations"); err != nil {
		t.Errorf("the newest tables did not come: %v", err)
		return
	}
	rows, err := pool.Query(context.Background(), `
		SELECT a.workspace_id::text, a.available, a.reserved,
		       coalesce((SELECT sum(e.available) FROM credit_entry e WHERE e.workspace_id = a.workspace_id), 0)::bigint,
		       coalesce((SELECT sum(e.reserved) FROM credit_entry e WHERE e.workspace_id = a.workspace_id), 0)::bigint,
		       coalesce((SELECT sum(e.available) FROM credit_entry e WHERE e.workspace_id = a.workspace_id AND e.kind IN ('grant', 'topup', 'takeback', 'send', 'send_back', 'storage', 'earned', 'vpn', 'vpn_gb')), 0)::bigint,
		       coalesce((SELECT sum(minutes_cost(h.price, h.low_price, h.reserved_minutes, h.reserved_low) - minutes_cost(h.price, h.low_price, h.first_minutes, h.first_low)) FROM credit_hold h
		                  WHERE h.workspace_id = a.workspace_id AND h.closed_at IS NULL), 0)::bigint,
		       coalesce((SELECT sum(minutes_cost(h.price, h.low_price, h.reserved_minutes, h.reserved_low)) FROM credit_hold h
		                  WHERE h.workspace_id = a.workspace_id AND h.closed_at IS NULL), 0)::bigint,
		       coalesce((SELECT sum(minutes_cost(h.price, h.low_price, h.charged_minutes, h.charged_low)) FROM credit_hold h WHERE h.workspace_id = a.workspace_id), 0)::bigint
		       - coalesce((SELECT sum(e.available) FROM credit_entry e WHERE e.workspace_id = a.workspace_id AND e.kind = 'refund'), 0)::bigint
		  FROM credit_account a`)
	if err != nil {
		t.Errorf("the sums were not compared: %v", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var ws string
		var available, reserved, sumAvailable, sumReserved, granted, grown, open, charged int64
		if err := rows.Scan(&ws, &available, &reserved, &sumAvailable, &sumReserved, &granted, &grown, &open, &charged); err != nil {
			t.Error(err)
			return
		}
		if available != sumAvailable-grown || reserved != sumReserved+grown {
			t.Errorf("%s has %d and %d, its entries say %d and %d, and open holds grew by %d", ws, available, reserved, sumAvailable, sumReserved, grown)
		}
		if reserved != open || available != granted-charged-open {
			t.Errorf("%s has %d and %d; granted %d, open holds %d, charged %d", ws, available, reserved, granted, open, charged)
		}
	}
	if err := rows.Err(); err != nil {
		t.Errorf("the sums were not compared: %v", err)
	}

	// Money that is booked is one entry of the ledger, with its amount, and the other way round:
	// what a person wrote down, and what came through Ping.
	for what, query := range map[string]string{
		"entries without their money": `credit_entry e WHERE e.kind = 'topup' AND NOT EXISTS (SELECT 1 FROM credit_money m
			WHERE m.transaction = e.reference AND m.state = 'booked' AND m.workspace_id = e.workspace_id AND m.amount = e.available)
			AND NOT EXISTS (SELECT 1 FROM ping_money m
			WHERE m.id = e.reference AND m.state = 'booked' AND m.receipt AND m.workspace_id = e.workspace_id AND m.credit = e.available)`,
		"booked money without its entry": `credit_money m WHERE m.state = 'booked' AND NOT EXISTS (SELECT 1 FROM credit_entry e
			WHERE e.kind = 'topup' AND e.reference = m.transaction)`,
		"receipts without their entry": `ping_money m WHERE m.state = 'booked' AND NOT EXISTS (SELECT 1 FROM credit_entry e
			WHERE e.kind = 'topup' AND e.reference = m.id)`,
		"receipts with other credit taken back than their entries say": `ping_money m WHERE m.taken_back <> coalesce((SELECT -sum(e.available) FROM credit_entry e
			WHERE e.kind = 'takeback' AND e.workspace_id = m.workspace_id AND e.reference LIKE m.id || ' %'), 0)`,
		"accounts with other credit taken back than their entries say": `credit_account a WHERE a.taken_back <> coalesce((SELECT -sum(e.available) FROM credit_entry e
			WHERE e.kind = 'takeback' AND e.workspace_id = a.workspace_id), 0)
			AND NOT EXISTS (SELECT 1 FROM credit_entry e WHERE e.workspace_id = a.workspace_id AND e.why = 'lost in a restore')`, // 10.4 of the runbook
		"tokens whose lines are not what was counted": `(SELECT token, decimals, sum(transfers) AS n, sum(amount) AS s FROM ping_money WHERE day IS NOT NULL GROUP BY 1, 2) l
			FULL JOIN (SELECT token, decimals, sum(transfers) AS n, sum(amount) AS s FROM ping_small GROUP BY 1, 2) c USING (token, decimals)
			WHERE l.n IS DISTINCT FROM c.n OR l.s IS DISTINCT FROM c.s`,
		"transactions that went back beside credit, or twice": `ping_money m WHERE m.state = 'sent_back' AND NOT m.receipt AND EXISTS (SELECT 1 FROM ping_money x
			WHERE x.outside = m.outside AND x.id <> m.id AND (x.state = 'booked' OR x.state = 'sent_back' AND NOT x.receipt))`,
		"transactions that a person and Ping both handled": `credit_money m JOIN ping_money x ON x.outside = m.transaction
			WHERE m.state IN ('booked', 'sent_back') AND x.state IN ('booked', 'sent_back')`,
		"transactions that Ping named and that wait twice": `credit_money m JOIN ping_money x ON x.outside = m.transaction WHERE m.state = 'operator' AND x.day IS NULL`,
	} {
		var n int
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM `+query).Scan(&n); err != nil || n != 0 {
			t.Errorf("%d %s (%v)", n, what, err)
		}
	}
	checkEarnings(t, pool)
}

// checkEarnings: every charge has one earning that fits it, and every payout its builds.
func checkEarnings(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	l := New(pool, Limits{})
	if err := l.checkBooks(context.Background()); err != nil {
		t.Errorf("the books were not checked: %v", err)
	}
	alarms, err := l.OpenAlarms(context.Background())
	if err != nil {
		t.Errorf("the alarms were not read: %v", err)
	}
	for _, a := range alarms {
		if a.Kind == "books_do_not_balance" {
			t.Error(a.Text)
		}
	}
}

func build() string { return strings.ReplaceAll(uuid.NewString(), "-", "") }

// funded returns a workspace with credit for so many minutes.
func (l *Ledger) funded(t *testing.T, minutes int64) uuid.UUID {
	t.Helper()
	ws := uuid.New()
	if err := l.Grant(t.Context(), uuid.New(), ws, minutes*minutePrice, who, "a test"); err != nil {
		t.Fatal(err)
	}
	return ws
}

func order(ws uuid.UUID, minutes int) Order {
	return Order{BuildID: build(), WorkspaceID: ws, APIKey: "ci", Minutes: minutes}
}

func (l *Ledger) reserved(t *testing.T, ws uuid.UUID, minutes int) string {
	t.Helper()
	o := order(ws, minutes)
	if _, err := l.Reserve(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	return o.BuildID
}

// has checks the balance, in minutes.
func (l *Ledger) has(t *testing.T, ws uuid.UUID, available, reserved int64) {
	t.Helper()
	var a, r int64
	if err := l.pool.QueryRow(t.Context(),
		`SELECT available, reserved FROM credit_account WHERE workspace_id = $1`, ws).Scan(&a, &r); err != nil {
		t.Fatal(err)
	}
	if a != available*minutePrice || r != reserved*minutePrice {
		t.Errorf("the workspace has %d and %d, want %d and %d", a, r, available*minutePrice, reserved*minutePrice)
	}
}

func (l *Ledger) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := l.pool.QueryRow(t.Context(), `SELECT count(*) FROM `+query, args...).Scan(&n); err != nil {
		t.Fatalf("not counted: %v, in %s", err, query)
	}
	return n
}

// refused checks that err is a refusal with this code, or none for "".
func refused(t *testing.T, err error, code, reason string) Refusal {
	t.Helper()
	var no *Refusal
	if !errors.As(err, &no) {
		no = &Refusal{}
		if err != nil {
			t.Errorf("not a refusal: %v", err)
			return *no
		}
	}
	if no.Code != code || no.Reason != reason {
		t.Errorf("answer %q %q, want %q %q", no.Code, no.Reason, code, reason)
	}
	return *no
}

// atOnce runs f n times, each on a connection of its own.
func (l *Ledger) atOnce(t *testing.T, n int, f func(i int) error) []error {
	t.Helper()
	var open []*pgxpool.Conn
	for range min(n, connections) {
		c, err := l.pool.Acquire(t.Context())
		if err != nil { // the pool cannot close while somebody holds a connection
			t.Errorf("%d connections and no more: %v", len(open), err)
			break
		}
		open = append(open, c)
	}
	for _, c := range open {
		c.Release()
	}
	if t.Failed() {
		t.FailNow()
	}
	errs, start := make([]error, n), make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			errs[i] = f(i)
		})
	}
	close(start)
	wg.Wait()
	return errs
}

func ran(d time.Duration, mac uuid.UUID) *Run {
	start := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	return &Run{Started: start, Finished: start.Add(d), ProviderID: mac}
}

func TestFiftyBuildsAtOnceForTheCreditOfTen(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 10*60)
	orders := make([]Order, 50)
	for i := range orders {
		orders[i] = order(ws, 60)
	}
	yes := 0
	for _, err := range l.atOnce(t, len(orders), func(i int) error {
		_, err := l.Reserve(context.Background(), orders[i])
		return err
	}) {
		if err == nil {
			yes++
		} else {
			refused(t, err, TryAgainLater, "credit")
		}
	}
	if n := l.count(t, `credit_hold WHERE closed_at IS NULL`); yes != 10 || n != 10 {
		t.Errorf("%d builds were accepted and %d have a hold, want exactly 10", yes, n)
	}
	l.has(t, ws, 0, 600)
}

func TestTheSameReserveManyTimes(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	o := order(ws, 60)
	for _, err := range l.atOnce(t, 20, func(int) error {
		h, err := l.Reserve(context.Background(), o)
		if err == nil && (h.BuildID != o.BuildID || h.Reserved() != 60*minutePrice || h.ClosedAt != nil) {
			err = fmt.Errorf("the hold is %+v", h)
		}
		return err
	}) {
		refused(t, err, "", "")
	}
	l.has(t, ws, 40, 60)

	other := o
	other.Minutes = 61
	_, err := l.Reserve(t.Context(), other)
	refused(t, err, OtherContent, "")
	other = o
	other.APIKey = "another"
	_, err = l.Reserve(t.Context(), other)
	refused(t, err, OtherContent, "")
	other = o
	other.WorkspaceID = l.funded(t, 100)
	_, err = l.Reserve(t.Context(), other)
	refused(t, err, OtherContent, "")
	l.has(t, ws, 40, 60)
}

func TestTheChargeIsTheStartedMinutes(t *testing.T) {
	l := fresh(t, wide)
	for _, c := range []struct {
		ran    time.Duration
		charge int64
	}{
		{0, 1}, {time.Second, 1}, {time.Minute, 1}, {time.Minute + time.Nanosecond, 2},
		{9*time.Minute + 30*time.Second, 10}, {10 * time.Minute, 10}, {10*time.Minute + time.Second, 10}, {time.Hour, 10},
	} {
		ws := l.funded(t, 50)
		h, err := l.Close(t.Context(), l.reserved(t, ws, 10), ws, ran(c.ran, uuid.New()))
		if err != nil || h.Charged() != c.charge*minutePrice {
			t.Errorf("%s cost %d (%v), want %d minutes", c.ran, h.Charged(), err, c.charge)
		}
		l.has(t, ws, 50-c.charge, 0)
	}
}

func TestCloseTwice(t *testing.T) {
	l := fresh(t, wide)
	ws, mac := l.funded(t, 100), uuid.New()
	b := l.reserved(t, ws, 30)
	for _, err := range l.atOnce(t, 20, func(int) error {
		h, err := l.Close(context.Background(), b, ws, ran(7*time.Minute, mac))
		if err == nil && (h.ChargedMinutes != 7 || h.ClosedAt == nil || h.ProviderID == nil || *h.ProviderID != mac) {
			err = fmt.Errorf("the hold is %+v", h)
		}
		return err
	}) {
		refused(t, err, "", "")
	}
	l.has(t, ws, 93, 0)
	if n := l.count(t, `alarm WHERE kind <> 'earning_without_owner'`); n != 0 {
		t.Errorf("%d alarms about a close that was only repeated", n)
	}

	// Other numbers change nothing, and it is one alarm however often they come.
	for _, run := range []*Run{ran(8*time.Minute, mac), ran(7*time.Minute, uuid.New()), nil} {
		_, err := l.Close(t.Context(), b, ws, run)
		refused(t, err, OtherContent, "")
	}
	_, err := l.Close(t.Context(), b, l.funded(t, 1), ran(7*time.Minute, mac))
	refused(t, err, OtherContent, "")
	l.has(t, ws, 93, 0)
	if n := l.count(t, `alarm WHERE kind = 'close_with_other_numbers' AND reference = $1`, b); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}

	// A reserve that arrives now opens nothing.
	_, err = l.Reserve(t.Context(), Order{BuildID: b, WorkspaceID: ws, APIKey: "ci", Minutes: 30})
	refused(t, err, HoldClosed, "")
	l.has(t, ws, 93, 0)
}

func TestCloseWithNothingGivesEverythingBack(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	b := l.reserved(t, ws, 30)
	for range 2 {
		h, err := l.Close(t.Context(), b, ws, nil)
		if err != nil || h.ClosedAt == nil || h.Charged() != 0 {
			t.Errorf("%+v, %v", h, err)
		}
	}
	l.has(t, ws, 100, 0)
}

func TestCloseBeforeReserve(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	late := order(ws, 30)
	for range 2 {
		if _, err := l.Close(t.Context(), late.BuildID, ws, nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err := l.Reserve(t.Context(), late)
	refused(t, err, HoldClosed, "")
	l.has(t, ws, 100, 0)

	unknown := build()
	for range 2 {
		_, err = l.Close(t.Context(), unknown, ws, ran(time.Minute, uuid.New()))
		refused(t, err, UnknownBuild, "")
	}
	if n := l.count(t, `alarm WHERE kind = 'charge_without_hold' AND reference = $1`, unknown); n != 1 {
		t.Errorf("%d alarms, want 1", n)
	}
	l.has(t, ws, 100, 0)
}

// Both arrive at the same time, so either may win. The hold is closed in the end
// and holds nothing.
func TestReserveAgainstClose(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1000)
	for range 25 {
		o := order(ws, 30)
		errs := l.atOnce(t, 2, func(i int) error {
			if i == 0 {
				_, err := l.Reserve(context.Background(), o)
				return err
			}
			_, err := l.Close(context.Background(), o.BuildID, ws, nil)
			return err
		})
		if errs[0] != nil {
			refused(t, errs[0], HoldClosed, "")
		}
		refused(t, errs[1], "", "")
	}
	l.has(t, ws, 1000, 0)
}

func TestALateReserveAfterANo(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 20)
	o := order(ws, 60)
	_, err := l.Reserve(t.Context(), o)
	if no := refused(t, err, InsufficientCredit, ""); no.Needed != 60*minutePrice || no.Available != 20*minutePrice {
		t.Errorf("needed %d, available %d", no.Needed, no.Available)
	}
	if err := l.Grant(t.Context(), uuid.New(), ws, 100*minutePrice, who, "more"); err != nil {
		t.Fatal(err)
	}
	_, err = l.Reserve(t.Context(), o)
	refused(t, err, InsufficientCredit, "")
	l.has(t, ws, 120, 0)
	if _, err := l.Close(t.Context(), o.BuildID, ws, nil); err != nil {
		t.Errorf("a close with nothing after a no: %v", err)
	}
	l.reserved(t, ws, 60) // a new build gets it
	l.has(t, ws, 60, 60)
}

func TestRefund(t *testing.T) {
	l := fresh(t, wide)
	ws, mac := l.funded(t, 100), uuid.New()
	b := l.reserved(t, ws, 30)
	if _, err := l.Close(t.Context(), b, ws, ran(12*time.Minute, mac)); err != nil {
		t.Fatal(err)
	}
	l.has(t, ws, 88, 0)
	for _, err := range l.atOnce(t, 20, func(int) error {
		h, err := l.Refund(context.Background(), b, who, "our store was away")
		if err == nil && (!h.Refunded || h.ChargedMinutes != 12) {
			err = fmt.Errorf("the hold is %+v", h)
		}
		return err
	}) {
		refused(t, err, "", "")
	}
	l.has(t, ws, 100, 0)
	if h, err := l.Close(t.Context(), b, ws, ran(12*time.Minute, mac)); err != nil || !h.Refunded {
		t.Errorf("the close again after the refund: %+v, %v", h, err)
	}
	l.has(t, ws, 100, 0)

	// On an open hold it is a close with nothing. The charge that comes later is refused.
	open := l.reserved(t, ws, 30)
	for range 2 {
		h, err := l.Refund(t.Context(), open, who, "nobody closed it")
		if err != nil || h.ClosedAt == nil || h.Charged() != 0 {
			t.Errorf("%+v, %v", h, err)
		}
	}
	l.has(t, ws, 100, 0)
	_, err := l.Close(t.Context(), open, ws, ran(time.Minute, mac))
	refused(t, err, OtherContent, "")
	l.has(t, ws, 100, 0)
	if n := l.count(t, `credit_entry WHERE reference = $1 AND kind = 'close' AND who = $2 AND why = 'nobody closed it'`, open, who); n != 1 {
		t.Error("the entry does not say who closed the hold, and why")
	}

	_, err = l.Refund(t.Context(), build(), who, "x")
	refused(t, err, UnknownBuild, "")
}

func TestGrant(t *testing.T) {
	limits := wide
	limits.GrantMax, limits.GrantsPerDay = 1000*Grid, 10_000*Grid
	l := fresh(t, limits)
	ws, id := uuid.New(), uuid.New()
	for _, err := range l.atOnce(t, 20, func(int) error {
		return l.Grant(context.Background(), id, ws, 30*Grid, who, "for the trial")
	}) {
		refused(t, err, "", "")
	}
	l.has(t, ws, 60, 0)
	refused(t, l.Grant(t.Context(), id, ws, 31*Grid, who, "for the trial"), OtherContent, "")
	refused(t, l.Grant(t.Context(), id, ws, 30*Grid, who, "another reason"), OtherContent, "")
	refused(t, l.Grant(t.Context(), id, uuid.New(), 30*Grid, who, "for the trial"), OtherContent, "")
	refused(t, l.Grant(t.Context(), uuid.New(), ws, 1000*Grid+1, who, "too much"), GrantTooLarge, "")
	l.has(t, ws, 60, 0)

	// 9,970 GRID are left of the day, for all workspaces together.
	yes := 0
	for _, err := range l.atOnce(t, 30, func(int) error {
		return l.Grant(context.Background(), uuid.New(), uuid.New(), 1000*Grid, who, "many at once")
	}) {
		if err == nil {
			yes++
		} else {
			refused(t, err, GrantsUsedUp, "")
		}
	}
	if yes != 9 {
		t.Errorf("%d grants of 1000 GRID went through, want 9", yes)
	}
	refused(t, l.Grant(t.Context(), id, ws, 30*Grid, who, "for the trial"), "", "") // repeated, so not new
}

func TestLimits(t *testing.T) {
	limits := wide
	limits.MinutesPerDay, limits.OpenBuilds, limits.BuildsPerHour, limits.WorkspaceOpenBuilds = 100, 2, 5, 3
	l := fresh(t, limits)
	mac := uuid.New()
	try := func(ws uuid.UUID, key string, minutes int, code, reason string) string {
		t.Helper()
		o := order(ws, minutes)
		o.APIKey = key
		_, err := l.Reserve(t.Context(), o)
		refused(t, err, code, reason)
		return o.BuildID
	}
	end := func(b string, ws uuid.UUID, minutes int) {
		t.Helper()
		if _, err := l.Close(t.Context(), b, ws, ran(time.Duration(minutes)*time.Minute, mac)); err != nil {
			t.Fatal(err)
		}
	}

	// Open builds: two for a key, three for a workspace.
	ws := l.funded(t, 1000)
	first := try(ws, "a", 10, "", "")
	try(ws, "a", 10, "", "")
	try(ws, "a", 10, TryAgainLater, "open_builds")
	try(ws, "b", 10, "", "")
	try(ws, "b", 10, TryAgainLater, "open_builds")
	end(first, ws, 1)
	try(ws, "b", 10, "", "")

	// Minutes: what is charged counts for 24 hours, what is held only until it ends.
	ws = l.funded(t, 1000)
	first = try(ws, "a", 70, "", "")
	try(ws, "a", 40, TryAgainLater, "minutes")
	try(ws, "a", 101, DailyLimitReached, "")
	end(first, ws, 65)
	try(ws, "a", 36, DailyLimitReached, "")
	try(ws, "a", 35, "", "")
	try(ws, "b", 36, "", "") // the limit is of the key
	if _, err := l.pool.Exec(t.Context(),
		`UPDATE credit_hold SET created_at = now() - interval '26 hours', closed_at = now() - interval '25 hours' WHERE build_id = $1`,
		first); err != nil {
		t.Fatal(err)
	}
	try(ws, "a", 65, "", "")

	// Submissions: five in an hour. A refused one counts for nothing, a cancelled one counts.
	ws = l.funded(t, 1000)
	for range 5 {
		b := try(ws, "a", 1, "", "")
		try(ws, "a", 101, DailyLimitReached, "")
		if _, err := l.Close(t.Context(), b, ws, nil); err != nil {
			t.Fatal(err)
		}
	}
	try(ws, "a", 1, TryAgainLater, "submissions")
	try(ws, "b", 1, "", "")

	// Credit: later, if the open builds hold it, else never.
	ws = l.funded(t, 50)
	first = try(ws, "a", 30, "", "")
	try(ws, "a", 40, TryAgainLater, "credit")
	try(ws, "a", 51, InsufficientCredit, "")
	end(first, ws, 30)
	try(ws, "a", 40, InsufficientCredit, "")

	// A frozen workspace gets nothing until it is thawed.
	if err := l.Freeze(t.Context(), ws, true, who, "abuse"); err != nil {
		t.Fatal(err)
	}
	try(ws, "a", 1, AccountFrozen, "")
	if err := l.Freeze(t.Context(), ws, false, who, "a mistake"); err != nil {
		t.Fatal(err)
	}
	try(ws, "a", 1, "", "")

	// The GRID of a key with a limit of its own, here for 40 minutes: the same way as the minutes.
	ws = l.funded(t, 1000)
	mine, other := uuid.New(), uuid.New()
	limit := int64(40 * minutePrice)
	for id, most := range map[uuid.UUID]*int64{mine: &limit, other: nil} {
		if err := store.New(l.pool).InsertApiKey(t.Context(), store.ApiKey{ID: id, WorkspaceID: ws, KeyHash: id.String(), Scope: "builds", DailyLimit: most}); err != nil {
			t.Fatal(err)
		}
	}
	first = try(ws, mine.String(), 30, "", "")
	waits := try(ws, mine.String(), 11, TryAgainLater, "key_limit")
	never := try(ws, mine.String(), 41, DailyLimitReached, "")
	try(ws, other.String(), 41, "", "")
	end(first, ws, 25)
	try(ws, mine.String(), 16, DailyLimitReached, "")
	try(ws, mine.String(), 15, "", "")
	for build, code := range map[string]string{waits: TryAgainLater, never: DailyLimitReached} { // the same call gets the same answer
		o := order(ws, 1)
		o.BuildID, o.APIKey = build, mine.String()
		_, err := l.Reserve(t.Context(), o)
		refused(t, err, code, map[string]string{TryAgainLater: "key_limit"}[code])
	}
	if _, err := l.pool.Exec(t.Context(),
		`UPDATE credit_hold SET created_at = now() - interval '26 hours', closed_at = now() - interval '25 hours' WHERE build_id = $1`, first); err != nil {
		t.Fatal(err)
	}
	try(ws, mine.String(), 26, TryAgainLater, "key_limit")
	last := try(ws, mine.String(), 25, "", "")

	// What was given back can be spent again with the same key.
	end(last, ws, 25)
	try(ws, mine.String(), 1, TryAgainLater, "key_limit") // 15 minutes are still held
	if _, err := l.Refund(t.Context(), last, who, "it did not work"); err != nil {
		t.Fatal(err)
	}
	try(ws, mine.String(), 26, TryAgainLater, "key_limit")
	try(ws, mine.String(), 25, "", "")
}

func TestAFreezeSaysWhoAndWhy(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	for _, err := range l.atOnce(t, 20, func(int) error {
		return l.Freeze(context.Background(), ws, true, "first", "abuse")
	}) {
		refused(t, err, "", "")
	}
	for _, step := range []struct {
		frozen   bool
		who, why string
	}{{true, "second", "other words"}, {false, "third", "a mistake"}, {false, "fourth", "again"}, {true, "fifth", "abuse after all"}} {
		if err := l.Freeze(t.Context(), ws, step.frozen, step.who, step.why); err != nil {
			t.Fatal(err)
		}
	}
	var trail string
	if err := l.pool.QueryRow(t.Context(), `
		SELECT string_agg(concat_ws(' ', kind, available, reserved, who, why), '; ' ORDER BY id)
		  FROM credit_entry WHERE workspace_id = $1 AND kind <> 'grant'`, ws).Scan(&trail); err != nil {
		t.Fatal(err)
	}
	if want := "freeze 0 0 first abuse; unfreeze 0 0 third a mistake; freeze 0 0 fifth abuse after all"; trail != want {
		t.Errorf("the entries say %q, want %q", trail, want)
	}
	l.has(t, ws, 100, 0)
}

func TestIsTheHoldGood(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	is := func(b, want string) {
		t.Helper()
		if _, reason, err := l.Good(t.Context(), b); err != nil || reason != want {
			t.Errorf("%q, %v, want %q", reason, err, want)
		}
	}
	is(build(), UnknownBuild)

	b := l.reserved(t, ws, 10) // with a key from the settings of build-gateway
	is(b, "")
	if err := l.Freeze(t.Context(), ws, true, who, "abuse"); err != nil {
		t.Fatal(err)
	}
	is(b, AccountFrozen)
	if _, err := l.Close(t.Context(), b, ws, ran(time.Minute, uuid.New())); err != nil {
		t.Errorf("a build that ran before the freeze: %v", err)
	}
	if err := l.Freeze(t.Context(), ws, false, who, "a mistake"); err != nil {
		t.Fatal(err)
	}
	is(b, HoldClosed)

	k := uuid.New()
	if err := store.New(l.pool).InsertApiKey(t.Context(), store.ApiKey{ID: k, WorkspaceID: ws, KeyHash: "a hash"}); err != nil {
		t.Fatal(err)
	}
	o := order(ws, 10)
	o.APIKey = k.String()
	if _, err := l.Reserve(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	is(o.BuildID, "")
	if _, err := l.pool.Exec(t.Context(), `UPDATE api_key SET revoked_at = now() WHERE id = $1`, k); err != nil {
		t.Fatal(err)
	}
	is(o.BuildID, "key_revoked")
}

func TestTheDatabaseGuardsItself(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	refused(t, l.CloseMoney(t.Context(), l.written(t, found(1)), true, who, "x"), "", "")
	l.written(t, found(1))
	for _, sql := range []string{
		`UPDATE credit_money SET state = 'operator', done_at = NULL WHERE state = 'sent_back'`,
		`UPDATE credit_money SET done_by = 'somebody else' WHERE state = 'sent_back'`,
		`UPDATE credit_money SET amount = 7 WHERE state = 'operator'`,
		`UPDATE credit_money SET checked = true WHERE state = 'operator'`,
		`DELETE FROM credit_money`,
		`TRUNCATE credit_money`,
		`INSERT INTO credit_account (workspace_id, currency) VALUES (gen_random_uuid(), 'USD')`,
		`UPDATE credit_account SET currency = 'USD'`,
		`UPDATE price SET currency = 'USD'`,
		`UPDATE price SET currency = 'GRID'`,
		`UPDATE price SET amount = 0 WHERE item = 'grid'`,
		`UPDATE price SET amount = 'NaN' WHERE item = 'grid'`,
		`UPDATE price SET amount = 'Infinity' WHERE item = 'grid'`,
		`UPDATE price SET most = 9 WHERE item = 'grid'`,
		`UPDATE price SET most = NULL WHERE item = 'grid'`,
		`UPDATE price SET most = 100 WHERE item = 'ios_build_minute'`,
		`UPDATE credit_account SET available = -1`,
		`UPDATE credit_account SET reserved = -1`,
		`UPDATE credit_entry SET available = 0`,
		`DELETE FROM credit_entry`,
		`TRUNCATE credit_entry`,
		`TRUNCATE credit_account CASCADE`,
		`UPDATE credit_account SET taken_back = 1, available = -2`,
		`UPDATE credit_account SET taken_back = -1`,
		`INSERT INTO credit_money (transaction, amount, note, noted_by) VALUES ('one', 0, 'x', 'x')`,
		`INSERT INTO credit_money (transaction, amount, note, noted_by) VALUES ('one', 1, 'x', 'x'), ('one', 1, 'y', 'y')`,
		`INSERT INTO credit_money (transaction, amount, note, noted_by) VALUES ('1' || repeat('x', 40), 1, 'x', 'x'), ('2' || repeat('x', 40), 1, 'x', 'x')`,
		`INSERT INTO credit_money (transaction, amount, note, noted_by) VALUES (repeat('x', 40) || '1', 1, 'x', 'x'), (repeat('x', 40) || '2', 1, 'x', 'x')`,
		`INSERT INTO credit_money (transaction, amount, note, noted_by, state, done_at) VALUES ('one', 1, 'x', 'x', 'booked', now())`,
		`INSERT INTO credit_money (transaction, amount, note, noted_by, state) VALUES ('one', 1, 'x', 'x', 'sent_back')`,
		`INSERT INTO credit_money (transaction, amount, note, noted_by, workspace_id) SELECT 'one', 1, 'x', 'x', workspace_id FROM credit_account`,
		`INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who)
		   SELECT workspace_id, kind, reference, available, reserved, who FROM credit_entry`,
	} {
		if _, err := l.pool.Exec(t.Context(), sql); err == nil {
			t.Errorf("the database took %s", sql)
		}
	}

	// The time is the database's own. This entry goes away with the transaction.
	tx, err := l.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var recent bool
	if err := tx.QueryRow(t.Context(), `
		INSERT INTO credit_entry (workspace_id, kind, reference, available, reserved, who, created_at)
		VALUES ($1, 'grant', 'x', 1, 0, 'x', '2001-01-01') RETURNING created_at > now() - interval '1 minute'`, ws).Scan(&recent); err != nil || !recent {
		t.Errorf("the caller set the time of an entry (%v)", err)
	}
}

func TestWithoutAPriceNothingIsAccepted(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	if _, err := l.pool.Exec(t.Context(), `DELETE FROM price`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Reserve(t.Context(), order(ws, 1)); !errors.Is(err, ErrNoPrice) {
		t.Errorf("without a price: %v", err)
	}
	l.has(t, ws, 100, 0)
}

func TestAPriceForEachPlatform(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	o := order(ws, 10)
	o.Platform = "android"
	if h, err := l.Reserve(t.Context(), o); err != nil || h.Price != minutePrice {
		t.Fatalf("a build for Android: %+v, %v", h, err)
	}
	if _, err := l.pool.Exec(t.Context(), `UPDATE price SET amount = 3 * amount WHERE item = 'android_build_minute'`); err != nil {
		t.Fatal(err)
	}
	for platform, want := range map[string]int64{"": minutePrice, "ios": minutePrice, "android": 3 * minutePrice} {
		o := order(ws, 1)
		o.Platform = platform
		if h, err := l.Reserve(t.Context(), o); err != nil || h.Price != want {
			t.Errorf("%q: %+v, %v", platform, h, err)
		}
	}
	o = order(ws, 1)
	o.Platform = "windows"
	if _, err := l.Reserve(t.Context(), o); !errors.Is(err, ErrNoPrice) {
		t.Errorf("a platform without a price: %v", err)
	}
}

func TestAnOpenHoldKeepsItsPrice(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 100)
	b := l.reserved(t, ws, 30)
	if _, err := l.pool.Exec(t.Context(), `UPDATE price SET amount = amount * 2`); err != nil {
		t.Fatal(err)
	}
	if h, err := l.Close(t.Context(), b, ws, ran(10*time.Minute, uuid.New())); err != nil || h.Charged() != 10*minutePrice {
		t.Errorf("charged %d, %v", h.Charged(), err)
	}
	l.has(t, ws, 90, 0)
}

// Whatever comes in whatever order from many callers: fresh checks the sums at the end.
func TestRandomStepsKeepEverySum(t *testing.T) {
	limits := wide
	limits.OpenBuilds = 6
	l := fresh(t, limits)
	mac, macOwner, person := uuid.New(), uuid.New(), uuid.New()
	type known struct {
		id    string
		ws    uuid.UUID
		phone bool
	}
	var spaces []uuid.UUID
	var builds []known
	for range 3 {
		ws := l.funded(t, 60)
		spaces = append(spaces, ws)
		for i := range 40 {
			builds = append(builds, known{build(), ws, i%2 == 0})
		}
	}
	var money []int64
	for range 60 {
		money = append(money, l.written(t, found(3)))
	}
	var kinds [9]atomic.Int64
	for _, err := range l.atOnce(t, 24, func(worker int) error {
		r := rand.New(rand.NewPCG(868, uint64(worker)))
		var phone known // the last one that this worker got a hold for
		for range 60 {
			b := builds[r.IntN(len(builds))]
			step, err := r.IntN(17), error(nil)
			switch {
			case step < 4:
				_, err = l.Reserve(context.Background(), Order{BuildID: b.id, WorkspaceID: b.ws, APIKey: "ci", Minutes: 10, Renewable: b.phone})
				if err == nil && b.phone {
					phone = b
				}
				step = 0
			case step < 6:
				_, err = l.Close(context.Background(), b.id, b.ws, ran(time.Duration(r.IntN(12))*time.Minute, mac))
				step = 1
			case step < 7:
				_, err = l.Close(context.Background(), b.id, b.ws, nil)
				step = 2
			case step < 8:
				_, err = l.Refund(context.Background(), b.id, who, "x")
				step = 3
			case step < 9:
				err = l.Book(context.Background(), money[r.IntN(len(money))], spaces[r.IntN(len(spaces))], who, "x")
				step = 5
			case step < 10:
				err = l.CloseMoney(context.Background(), money[r.IntN(len(money))], r.IntN(2) == 0, who, "x")
				step = 6
			case step < 11:
				err = l.TakeBack(context.Background(), uuid.New(), spaces[r.IntN(len(spaces))], r.Int64N(20)*minutePrice+1, who, "x")
				step = 7
			case step < 15:
				slice := 1 + r.IntN(3)
				if phone.phone && r.IntN(4) > 0 { // or it would mostly meet a build without a hold
					b, slice = phone, 1+r.IntN(2)
				}
				var use *Use // or its owner is not known yet
				if r.IntN(3) > 0 {
					use = &Use{Minutes: r.IntN(25), ProviderID: mac, OwnerID: macOwner, OrderedBy: person}
				}
				_, err = l.Extend(context.Background(), b.id, b.ws, slice, 5+r.IntN(20), use)
				step = 8
			default:
				err = l.Grant(context.Background(), uuid.New(), spaces[r.IntN(len(spaces))], r.Int64N(5)*minutePrice+1, who, "x")
				step = 4
			}
			var no *Refusal
			if err == nil {
				kinds[step].Add(1)
			} else if !errors.As(err, &no) {
				return err
			}
		}
		return nil
	}) {
		if err != nil {
			t.Error(err)
		}
	}
	if err := l.checkBooks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := l.count(t, `alarm WHERE kind = 'books_do_not_balance'`); n != 0 {
		t.Errorf("%d alarms about the books", n)
	}
	if l.count(t, `earning WHERE part > 0`) == 0 {
		t.Error("no slice earned anything, so it was not tried")
	}
	for i := range kinds {
		if kinds[i].Load() == 0 {
			t.Errorf("no step of kind %d worked, so it was not tried", i)
		}
	}
}

// Where a connection is cut around the next commit.
const (
	before int32 = iota + 1 // the server never hears of the commit
	after                   // it has committed, and nobody hears of that
)

// cut is a connection to the database that dies when it is told to, as if the
// service had been killed.
type cut struct {
	net.Conn
	where *atomic.Int32
	dying atomic.Bool
}

func (c *cut) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("commit\x00")) {
		switch c.where.Swap(0) {
		case before:
			c.Close()
			return 0, net.ErrClosed
		case after:
			c.dying.Store(true)
		}
	}
	return c.Conn.Write(b)
}

func (c *cut) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if c.dying.Load() {
		c.Close()
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}

func TestKilledAroundTheCommitThenRepeated(t *testing.T) {
	l := fresh(t, wide)
	var where atomic.Int32
	dying := New(connect(t, func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		return &cut{Conn: c, where: &where}, err
	}), wide)

	for name, at := range map[string]int32{"before": before, "after": after} {
		t.Run(name, func(t *testing.T) {
			ws, id, b, mac := uuid.New(), uuid.New(), build(), uuid.New()
			a, closed := found(50), l.written(t, found(1))
			for _, step := range []struct {
				kind, reference     string
				available, reserved int64
				do                  func() error
			}{
				{"grant", id.String(), 100, 0, func() error {
					return dying.Grant(t.Context(), id, ws, 100*minutePrice, who, "x")
				}},
				{"reserve", b, 70, 30, func() error {
					_, err := dying.Reserve(t.Context(), Order{BuildID: b, WorkspaceID: ws, APIKey: "ci", Minutes: 30})
					return err
				}},
				{"close", b, 88, 0, func() error {
					_, err := dying.Close(t.Context(), b, ws, ran(12*time.Minute, mac))
					return err
				}},
				{"refund", b, 100, 0, func() error {
					_, err := dying.Refund(t.Context(), b, who, "x")
					return err
				}},
				{"topup", a.Transaction, 150, 0, func() error {
					n, err := l.WriteDown(t.Context(), a)
					if err != nil {
						t.Fatal(err)
					}
					return dying.Book(t.Context(), n, ws, who, "x")
				}},
				{"takeback", id.String(), 30, 0, func() error {
					return dying.TakeBack(t.Context(), id, ws, 120*minutePrice, who, "x")
				}},
			} {
				entries := func() int {
					return l.count(t, `credit_entry WHERE kind = $1 AND reference = $2`, step.kind, step.reference)
				}
				where.Store(at)
				var no *Refusal
				if err := step.do(); err == nil || errors.As(err, &no) {
					t.Fatalf("%s: the connection was cut and the answer is %v", step.kind, err)
				}
				if n, want := entries(), int(at-before); n != want {
					t.Errorf("%s: %d entries after the cut, want %d", step.kind, n, want)
				}
				if err := step.do(); err != nil {
					t.Errorf("%s, repeated: %v", step.kind, err)
				}
				if n := entries(); n != 1 {
					t.Errorf("%s: %d entries, want 1", step.kind, n)
				}
				l.has(t, ws, step.available, step.reserved)
			}

			// Money that goes back is no entry of the ledger.
			back := func() error { return dying.CloseMoney(t.Context(), closed, true, who, "x") }
			where.Store(at)
			if err := back(); err == nil {
				t.Error("the connection was cut while money was sent back, and nobody noticed")
			}
			if err := back(); err != nil {
				t.Errorf("sent back, repeated: %v", err)
			}
			if n := l.count(t, `credit_money WHERE number = $1 AND state = 'sent_back'`, closed); n != 1 {
				t.Error("the money that was sent back still waits")
			}
		})
	}
}

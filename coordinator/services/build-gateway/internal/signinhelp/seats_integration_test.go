//go:build integration

package signinhelp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// alone is a store in a schema of its own: the limit of a day counts all seats that are there.
func alone(t *testing.T) *Store {
	t.Helper()
	admin := newStore(t).pool
	name := fmt.Sprintf("seats_%d", time.Now().UnixNano())
	if _, err := admin.Exec(t.Context(), "CREATE SCHEMA "+name); err != nil {
		t.Fatal(err)
	}
	config := admin.Config()
	config.ConnConfig.RuntimeParams["search_path"] = name
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	s := NewStore(pool)
	if err := s.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *Store) sits(t *testing.T, when string, phone, seat Hash, newInADay int, want string) {
	t.Helper()
	step, err := s.Sit(t.Context(), phone, seat, newInADay)
	if err != nil || step != want {
		t.Errorf("%s: %q, %v, want %q", when, step, err, want)
	}
	if known, _, err := s.Mac(t.Context(), phone); err != nil || known != (want == good) {
		t.Errorf("%s: on the list: %v, %v", when, known, err)
	}
}

func (s *Store) do(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := s.pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (s *Store) count(t *testing.T, sql string, args ...any) (n int) {
	t.Helper()
	if err := s.pool.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// older lets all that stands beside a seat have come so much earlier.
func (s *Store) older(t *testing.T, by time.Duration) {
	t.Helper()
	s.do(t, `UPDATE sign_in_help_seats SET came_at = came_at - $1::interval`, by)
}

func nobody(context.Context, string, string, string) error { return nil }

func TestPhonesOfASeat(t *testing.T) {
	s := alone(t)
	seat, first := hash(), hash()
	s.sits(t, "the first", first, seat, 9, good)
	s.older(t, 24*time.Hour-time.Minute)
	second := hash()
	s.sits(t, "the second on the same day", second, seat, 9, seatFull)
	s.older(t, time.Minute)
	s.sits(t, "the second a day later", second, seat, 9, good)
	s.sits(t, "the third on that day", hash(), seat, 9, seatFull)
	s.older(t, 24*time.Hour)
	s.sits(t, "the third a day later", hash(), seat, 9, seatFull)
	s.sits(t, "of the list, again", first, seat, 9, good)
	s.sits(t, "of the list, with another seat", first, hash(), 9, good)
	if n := s.count(t, `SELECT count(*) FROM sign_in_help_seats`); n != 2 {
		t.Errorf("%d rows for 2 iPhones", n)
	}

	// Who came with the old ticket is on the list, and takes no seat.
	old := hash()
	if is, err := s.Add(t.Context(), old, hash(), 1); err != nil || !is {
		t.Fatal(is, err)
	}
	s.sits(t, "with a ticket before", old, seat, 9, good)

	// It is full until the first one is 30 days old. Nobody loses his Mac by that.
	s.older(t, seatStays-2*24*time.Hour-time.Minute)
	if err := s.look(t.Context(), 9, nobody); err != nil {
		t.Fatal(err)
	}
	s.sits(t, "in the last minute", hash(), seat, 9, seatFull)
	s.older(t, time.Minute)
	s.sits(t, "after 30 days, before anybody has cleaned up", hash(), seat, 9, good)
	if err := s.look(t.Context(), 9, nobody); err != nil {
		t.Fatal(err)
	}
	if n := s.count(t, `SELECT count(*) FROM sign_in_help_seats`); n != 2 {
		t.Errorf("%d rows after 30 days, want the second and the new one", n)
	}
	s.sits(t, "the first after 30 days", first, seat, 9, good)
}

func TestNewSeatsOfADay(t *testing.T) {
	s := alone(t)
	one, two, three := hash(), hash(), hash()
	s.sits(t, "the first seat", hash(), one, 2, good)
	s.older(t, 23*time.Hour)
	s.sits(t, "the second seat", hash(), two, 2, good)
	phone := hash()
	s.sits(t, "the third seat", phone, three, 2, dayFull)
	if n := s.count(t, `SELECT count(*) FROM sign_in_help_seats WHERE seat_hash = $1`, three[:]); n != 0 {
		t.Error("a seat that was refused stands there")
	}
	s.sits(t, "the third seat, when a day takes more", hash(), three, 3, good)
	s.sits(t, "a fourth one", phone, hash(), 3, dayFull)
	// The first one is a day old now, and the two others are not.
	s.older(t, time.Hour)
	s.sits(t, "after the day of the first one", phone, hash(), 3, good)
	s.sits(t, "one more on that day", hash(), hash(), 3, dayFull)
	s.sits(t, "another iPhone of the first seat, which is not new", hash(), one, 3, good)

	// Somebody has taken an iPhone off the list by hand: it comes again, and no error is in its way.
	s.do(t, `DELETE FROM sign_in_help_phones WHERE phone_hash = $1`, phone[:])
	var its Hash
	var b []byte
	if err := s.pool.QueryRow(t.Context(), `SELECT seat_hash FROM sign_in_help_seats WHERE phone_hash = $1`, phone[:]).Scan(&b); err != nil {
		t.Fatal(err)
	}
	copy(its[:], b)
	s.sits(t, "taken off by hand", phone, its, 3, good)
	s.sits(t, "one more after that", hash(), hash(), 3, dayFull)
}

// However many come at the same moment, at two pods, with however many calls each: never one too many.
func TestSeatsAtTheSameMoment(t *testing.T) {
	s := alone(t)
	other, err := pgxpool.NewWithConfig(t.Context(), s.pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	pods := []*Store{s, NewStore(other)}
	// Each of these seats and iPhones comes three times at the same moment.
	together := func(seats []Hash, phonesOfEach, newInADay int) (let int) {
		var in atomic.Int32
		var all sync.WaitGroup
		start := make(chan struct{})
		for _, seat := range seats {
			for range phonesOfEach {
				phone := hash()
				var its sync.WaitGroup
				var yes atomic.Int32
				for i := range 3 {
					its.Go(func() {
						<-start
						if step, err := pods[i%2].Sit(t.Context(), phone, seat, newInADay); err != nil {
							t.Error(err)
						} else if step == good {
							yes.Add(1)
						}
					})
				}
				all.Go(func() {
					its.Wait()
					switch yes.Load() {
					case 3:
						in.Add(1)
					case 0:
					default:
						t.Errorf("one iPhone heard yes %d of 3 times", yes.Load())
					}
				})
			}
		}
		close(start)
		all.Wait()
		return int(in.Load())
	}
	for range 10 {
		s.do(t, `TRUNCATE sign_in_help_seats`)
		if n := together([]Hash{hash()}, 5, 9); n != 1 {
			t.Fatalf("%d iPhones got in with one seat on one day", n)
		}
		s.do(t, `TRUNCATE sign_in_help_seats`)
		if n := together([]Hash{hash(), hash(), hash(), hash(), hash()}, 1, 2); n != 2 {
			t.Fatalf("%d new seats got in on a day for 2", n)
		}
	}
}

func TestADayIsFull(t *testing.T) {
	s := alone(t)
	type alarm struct{ kind, reference, text string }
	var all []alarm
	raise := func(_ context.Context, kind, reference, text string) error {
		all = append(all, alarm{kind, reference, text})
		return nil
	}
	look := func(newInADay, want int) {
		t.Helper()
		all = nil
		if err := s.look(t.Context(), newInADay, raise); err != nil || len(all) != want {
			t.Errorf("a day takes %d: %d alarms, %v", newInADay, len(all), err)
		}
	}
	seat := hash()
	s.sits(t, "the first seat", hash(), seat, 2, good)
	s.older(t, 24*time.Hour)
	s.sits(t, "the same seat a day later", hash(), seat, 2, good)
	look(1, 0)
	s.sits(t, "the second seat", hash(), hash(), 2, good)
	s.sits(t, "the third seat", hash(), hash(), 2, good)
	look(3, 0)
	look(0, 0) // no pass is taken
	look(2, 1)
	if len(all) == 1 {
		if _, err := time.Parse(time.DateOnly, all[0].reference); err != nil || all[0].kind != "mac_passes_day_full" || !strings.Contains(all[0].text, "2 iPhones") || strings.Contains(all[0].text, hex.EncodeToString(seat[:])) {
			t.Errorf("the alarm: %+v", all[0])
		}
	}
	s.older(t, 24*time.Hour)
	look(2, 0)
}

// Keep goes on after an error, says it, and ends with its program.
func TestKeep(t *testing.T) {
	s := alone(t)
	s.sits(t, "old", hash(), hash(), 1, good)
	s.older(t, seatStays)
	s.sits(t, "new", hash(), hash(), 1, good)
	ctx, stop := context.WithCancel(t.Context())
	var log bytes.Buffer
	ended := make(chan struct{})
	asked := make(chan struct{}, 9)
	go func() {
		defer close(ended)
		s.Keep(ctx, slog.New(slog.NewJSONHandler(&log, nil)), 1, func(context.Context, string, string, string) error {
			asked <- struct{}{}
			return errors.New("nobody there")
		})
	}()
	select {
	case <-asked:
	case <-time.After(20 * time.Second):
		t.Fatal("the day is full, and nobody hears it")
	}
	if n := s.count(t, `SELECT count(*) FROM sign_in_help_seats`); n != 1 {
		t.Errorf("%d rows, want the new one alone", n)
	}
	select {
	case <-ended:
		t.Error("it ended with an error")
	case <-time.After(100 * time.Millisecond):
	}
	stop()
	<-ended
	if said := log.String(); strings.Count(said, "\n") != 1 || !strings.Contains(said, `"level":"ERROR"`) || !strings.Contains(said, "nobody there") {
		t.Errorf("the log: %s", said)
	}
}

// What an operator does by hand, with the very statements of his page.
func TestLockASeat(t *testing.T) {
	page, err := os.ReadFile("../../../../../docs/operator/passes-for-a-mac.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile("(?s)```sql\n(.*?)```").FindAllStringSubmatch(string(page), -1)
	back := regexp.MustCompile("`(DELETE FROM sign_in_help_locked_seats [^`]*)`").FindStringSubmatch(string(page))
	if len(blocks) != 2 || back == nil {
		t.Fatalf("the page has %d statements; and the way back: %q", len(blocks), back)
	}
	s := alone(t)
	seat, first, second, other := hash(), hash(), hash(), hash()
	s.sits(t, "the first", first, seat, 9, good)
	s.older(t, 24*time.Hour)
	s.sits(t, "the second", second, seat, 9, good)
	s.sits(t, "of another seat", other, hash(), 9, good)

	var text string
	var phones int
	if err := s.pool.QueryRow(t.Context(), "SELECT seat, iphones FROM ("+strings.TrimSuffix(strings.TrimSpace(blocks[0][1]), ";")+") AS its WHERE iphones = 2").Scan(&text, &phones); err != nil || text != hex.EncodeToString(seat[:]) {
		t.Fatalf("the list says %q, %v", text, err)
	}
	for range 2 { // the second time does no harm
		s.do(t, strings.ReplaceAll(blocks[1][1], "<seat>", text))
	}
	for when, phone := range map[string]Hash{"the first": first, "the second": second, "a new one": hash()} {
		s.sits(t, when+" of the locked seat", phone, seat, 9, seatLocked)
	}
	s.sits(t, "of another seat", other, seat, 9, good)
	// The page says that too.
	if is, err := s.Add(t.Context(), second, hash(), 1); err != nil || !is {
		t.Errorf("with an old ticket: %v, %v", is, err)
	}
	if n := s.count(t, `SELECT count(*) FROM sign_in_help_seats WHERE seat_hash = $1`, seat[:]); n != 0 {
		t.Errorf("%d rows stand beside the locked seat", n)
	}
	// It stays longer than all others.
	s.older(t, seatStays)
	if err := s.look(t.Context(), 9, nobody); err != nil {
		t.Fatal(err)
	}
	s.sits(t, "after 30 days", first, seat, 9, seatLocked)
	s.do(t, strings.ReplaceAll(back[1], "<seat>", text))
	s.sits(t, "let in again", first, seat, 9, good)
}

// One seat with five keys, day after day, against a Mac with the limits of the program there: five places, three new ones a
// day. ioGrid starts anew each day here, so nothing holds but the list. What the operator's page says of it is all of it.
func TestOneSeatLeavesRoomAtAMac(t *testing.T) {
	s := alone(t)
	in, today, want := map[string]bool{}, 0, 0
	mac := func(ctx context.Context, question string) (*http.Response, error) {
		var its struct{ Phone string }
		if err := json.Unmarshal([]byte(question), &its); err != nil {
			return nil, err
		}
		if !in[its.Phone] {
			if len(in) >= 5 || today >= 3 {
				return says(503, words, `{"error":{"code":"none_free","message":""}}`)(ctx)
			}
			in[its.Phone] = true
			today++
		}
		return yes(at(1))(ctx, question)
	}
	key, seat := newSigner(), aSeat()
	his := []iPhone{newIPhone(), newIPhone(), newIPhone(), newIPhone(), newIPhone()}
	for day := 1; day <= 61; day++ {
		w := newSeeker(1)
		w.door.finder.phones = s
		w.door.finder.passes = Passes{Keys: []ed25519.PublicKey{key.key()}, NewSeats: 9}
		w.there[at(1)].says = mac
		for _, one := range his {
			w.find(one.brings(key.pass(seat, time.Now().Add(time.Hour))))
		}
		if slices.Contains([]int{1, 2, 31, 32, 61}, day) {
			want++
		}
		if len(in) != want {
			t.Fatalf("day %d: %d places of the Mac are his, want %d", day, len(in), want)
		}
		if want < 5 {
			before := maps.Clone(in)
			w.wants(t, fmt.Sprintf("somebody else on day %d", day), newIPhone().brings(key.pass(aSeat(), time.Now().Add(time.Hour))), at(1))
			in = before // that one goes again
		}
		s.older(t, 24*time.Hour)
		today = 0
	}
}

// Many who come at the same moment wait for the lock of all pods, and something else needs the database: speech, a line.
func TestWhoWaitsForASeatHoldsNoConnection(t *testing.T) {
	s := alone(t)
	config := s.pool.Config()
	config.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pod := NewStore(pool)

	lock, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Exec(t.Context(), `SELECT pg_advisory_xact_lock(hashtextextended('sign-in-help-tickets', 0))`); err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	for range 30 {
		all.Go(func() {
			if step, err := pod.Sit(t.Context(), hash(), hash(), 100); err != nil || step != good {
				t.Error(step, err)
			}
		})
	}
	time.Sleep(300 * time.Millisecond) // until all of them wait
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var one int
	if err := pool.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		t.Errorf("something else waits for them: %v", err)
	}
	short, end := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer end()
	if _, err := pod.Sit(short, hash(), hash(), 100); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("one that has no time left: %v", err)
	}
	if err := lock.Rollback(t.Context()); err != nil {
		t.Error(err)
	}
	all.Wait()
}

// A dump reads the table for long, and meanwhile a pod starts. It must not wait, or all iPhones wait behind it.
func TestAStartBesideADump(t *testing.T) {
	s := alone(t)
	dump, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dump.Rollback(context.WithoutCancel(t.Context())) }()
	if _, err := dump.Exec(t.Context(), `SELECT count(*) FROM sign_in_help_phones`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.EnsureSchema(ctx); err != nil {
		t.Errorf("the pod that starts: %v", err)
	}
}

// The table from before: each iPhone in it has a ticket, and keeps its Mac.
func TestTheTableFromBefore(t *testing.T) {
	s := alone(t)
	s.do(t, `DROP TABLE sign_in_help_phones, sign_in_help_seats, sign_in_help_locked_seats`)
	s.do(t, `CREATE TABLE sign_in_help_phones (
    phone_hash  BYTEA PRIMARY KEY,
    ticket_hash BYTEA NOT NULL,
    place_hash  BYTEA,
    came_at     TIMESTAMPTZ NOT NULL DEFAULT now()
)`)
	old, ticket := hash(), hash()
	s.do(t, `INSERT INTO sign_in_help_phones (phone_hash, ticket_hash) VALUES ($1, $2)`, old[:], ticket[:])
	for range 2 {
		if err := s.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	s.sits(t, "from before", old, hash(), 1, good)
	s.sits(t, "with a pass", hash(), hash(), 1, good)
	if is, err := s.Add(t.Context(), hash(), ticket, 1); err != nil || is {
		t.Errorf("the ticket is used up: %v, %v", is, err)
	}
}

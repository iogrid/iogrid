//go:build integration

package ledger

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/uuid"
)

// The end of each test looks at the books of its database too (migrated): the charge, the
// owner's part and the days of the phone.

func (l *Ledger) available(t *testing.T, ws uuid.UUID) (n int64) {
	t.Helper()
	if err := l.pool.QueryRow(t.Context(), `SELECT available FROM credit_account WHERE workspace_id = $1`, ws).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Somebody pauses his phone after 24 minutes and opens it again at once, before the end of the first
// opening is booked. Then credit goes back from the hold of the second one, and he spends all he has.
// The second opening ends all the same.
func TestAnEndAfterCreditWentBack(t *testing.T) {
	for _, spent := range []string{"nothing", "a build", "a phone behind a link", "a build, and the phone is paid back"} {
		t.Run(spent, func(t *testing.T) {
			l := fresh(t, wide)
			ws := l.funded(t, 80)
			now := time.Now().Truncate(time.Second)
			first := l.opens(t, ws, "a", now.Add(-24*time.Minute))
			l.goesOn(t, first, 24)
			second := l.opens(t, ws, "a", now)
			l.closed(t, first.id, ws, first.ran(24))
			if h := l.goesOn(t, second, 11); h.grown() >= 0 {
				t.Fatalf("the hold grew by %d, no credit went back", h.grown())
			}
			var other string
			if spent != "nothing" {
				o := order(ws, int(l.available(t, ws)/minutePrice))
				if spent == "a phone behind a link" {
					o.Renewable = true
				}
				if _, err := l.Reserve(t.Context(), o); err != nil {
					t.Fatal(err)
				}
				if left := l.available(t, ws); left >= minutePrice {
					t.Fatalf("%d is not spent", left)
				}
				other = o.BuildID
			}
			want := cost(20, 4) + cost(0, 8)
			if spent == "a build, and the phone is paid back" {
				want = cost(20, 4)
				if h, err := l.Refund(t.Context(), second.id, who, "a test"); err != nil || h.RefundedAmount != cost(0, 5) {
					t.Fatalf("%+v, %v", h, err)
				}
			} else if h, err := l.Close(t.Context(), second.id, ws, second.ran(8)); err != nil || h.Charged() != cost(0, 8) {
				t.Fatalf("%+v, %v", h, err)
			}
			if other != "" {
				l.closed(t, other, ws, nil)
			}
			l.spent(t, ws, 40*Grid, want)
		})
	}
}

// Openings of one phone that overlap at their ends: the customer pays what the owner of the Mac and
// we get, to the last digit.
func TestOpeningsThatOverlapAtTheirEnds(t *testing.T) {
	l := fresh(t, wide)
	ws := l.funded(t, 1000)
	now := time.Now().Truncate(time.Second)
	for i := range 40 {
		l.runs(t, l.opens(t, ws, "a", now.Add(time.Duration(i-40)*50*time.Minute)), 1+i%35)
	}
	var charged, his int64
	if err := l.pool.QueryRow(t.Context(), `SELECT sum(charged), sum(amount) FROM earning`).Scan(&charged, &his); err != nil {
		t.Fatal(err)
	}
	if charged%100 != 0 || charged/100*85 != his {
		t.Errorf("%d was charged, and the owners get %d", charged, his)
	}
	l.spent(t, ws, 500*Grid, charged)
}

// One phone whose openings overlap at random, with little credit and with builds beside it that take
// what is left. Whatever may be refused, an end never is, and no two days of the phone overlap.
func TestOpeningsOfAPhoneAtRandom(t *testing.T) {
	for seed := range uint64(12) {
		l := fresh(t, wide)
		r := rand.New(rand.NewPCG(seed, 7))
		ws := l.funded(t, 60)
		type running struct {
			owned
			slice, have int
		}
		var open []*running
		var builds []string
		clock := time.Now().Add(-50 * time.Hour).Truncate(time.Second)
		ends := func(i int) {
			o := open[i]
			minutes := max(1, int(clock.Sub(o.began)/time.Minute))
			if _, err := l.Close(t.Context(), o.id, ws, o.ran(minutes)); err != nil {
				t.Fatalf("seed %d: the end after %d minutes: %v", seed, minutes, err)
			}
			open = append(open[:i], open[i+1:]...)
		}
		for range 700 {
			clock = clock.Add(time.Duration(1+r.IntN(5)) * time.Minute)
			for i := len(open) - 1; i >= 0; i-- {
				o := open[i]
				used := int(clock.Sub(o.began) / time.Minute)
				if used+5 < o.have {
					continue
				}
				h, err := l.Extend(t.Context(), o.id, ws, o.slice+1, used+11, o.used(used))
				if err != nil { // no credit: it goes on to the end of what it has
					if used >= o.have {
						ends(i)
					}
					continue
				}
				o.slice, o.have = o.slice+1, h.ReservedMinutes
			}
			switch n := r.IntN(12); {
			case n < 2 && len(open) < 3:
				o := order(ws, 10)
				o.Renewable, o.PhoneID = true, "a"
				if h, err := l.Reserve(t.Context(), o); err == nil {
					open = append(open, &running{owned: owned{aPhone{o.BuildID, ws, uuid.New(), uuid.New(), uuid.New()}, "a", clock}, have: h.ReservedMinutes})
				}
			case n < 4 && len(open) > 0:
				ends(r.IntN(len(open)))
			case n == 4:
				if minutes := int(l.available(t, ws) / minutePrice); minutes > 0 {
					o := order(ws, minutes)
					if _, err := l.Reserve(t.Context(), o); err != nil {
						t.Fatal(err)
					}
					builds = append(builds, o.BuildID)
				}
			case n == 5 && len(builds) > 0:
				l.closed(t, builds[0], ws, nil)
				builds = builds[1:]
			case n == 6:
				if err := l.Grant(t.Context(), uuid.New(), ws, int64(r.IntN(4))*Grid+1, who, "a test"); err != nil {
					t.Fatal(err)
				}
			}
		}
		for len(open) > 0 {
			ends(0)
		}
		for _, b := range builds {
			l.closed(t, b, ws, nil)
		}
		if n := l.count(t, `phone_day a JOIN phone_day b ON b.begins_at > a.begins_at AND b.begins_at < a.begins_at + interval '24 hours'`); n != 0 {
			t.Errorf("seed %d: %d days overlap", seed, n)
		}
		checkEarnings(t, l.pool)
		if n := l.count(t, `phone_day`); n < 2 {
			t.Errorf("seed %d: %d days, it tries nothing", seed, n)
		}
	}
}

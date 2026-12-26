package phoneday

import (
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"
)

const grid = int64(1_000_000_000)

var (
	price = Price{Full: grid / 2, Low: grid / 100}
	noon  = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
)

func after(minutes int) time.Time { return noon.Add(time.Duration(minutes) * time.Minute) }

func TestADayOfAPhone(t *testing.T) {
	low, days := Days(nil).Count(noon, 24*60, math.MaxInt)
	if got := price.Of(24*60, low); got != 24*grid+grid/5 {
		t.Errorf("a day that is never off costs %d, want 24.2 GRID", got)
	}
	if len(days) != 1 || !days[0].Begins.Equal(noon) || days[0].Full != First {
		t.Errorf("days after it: %+v", days)
	}
	// The minute after it begins the next day, at the full price.
	low, days = days.Count(after(24*60), 21, math.MaxInt)
	if low != 1 || len(days) != 2 || days[1].Full != First {
		t.Errorf("21 minutes of the next day: %d low, days %+v", low, days)
	}
}

func TestTheDayCountsForAllOpenings(t *testing.T) {
	low, days := Days(nil).Count(noon, 15, math.MaxInt)
	if low != 0 {
		t.Errorf("the first 15 minutes: %d low", low)
	}
	// Three hours later 5 minutes of the full price are left.
	if full, ends := days.Left(after(180)); full != 5 || !ends.Equal(noon.Add(Length)) {
		t.Errorf("left: %d until %v", full, ends)
	}
	low, days = days.Count(after(180), 15, math.MaxInt)
	if low != 10 || len(days) != 1 {
		t.Errorf("15 more minutes: %d low, days %+v", low, days)
	}
	// Over the end of the day: 10 minutes before it, 30 after it.
	low, days = days.Count(after(24*60-10), 40, math.MaxInt)
	if low != 10+10 || len(days) != 2 || !days[1].Begins.Equal(noon.Add(Length)) {
		t.Errorf("40 minutes over the end of the day: %d low, days %+v", low, days)
	}
	if full, ends := days.Left(after(3 * 24 * 60)); full != First || ends != nil {
		t.Errorf("two days later: %d left until %v", full, ends)
	}
}

// The minutes of an earlier opening may be counted after those of a later one. Together the two
// have 20 minutes at the full price, not 40 and not none.
func TestMinutesThatAreCountedLate(t *testing.T) {
	low, days := Days(nil).Count(after(30), 12, math.MaxInt)
	if low != 0 {
		t.Fatalf("the later opening: %d low", low)
	}
	low, days = days.Count(noon, 12, math.MaxInt)
	if low != 4 || len(days) != 1 || days[0].Full != First {
		t.Errorf("the earlier opening, counted late: %d low, days %+v", low, days)
	}
	// One of the day before has its own day, and the days stay in order.
	low, days = days.Count(after(-3*24*60), 3, math.MaxInt)
	if low != 0 || len(days) != 2 || !days[0].Begins.Before(days[1].Begins) {
		t.Errorf("an opening of three days before: %d low, days %+v", low, days)
	}
}

func TestNoMoreThanTheHoldHasAtTheFullPrice(t *testing.T) {
	low, days := Days(nil).Count(noon, 10, 3)
	if low != 7 || days[0].Full != 3 {
		t.Errorf("3 of 10 at the full price: %d low, days %+v", low, days)
	}
	if low, days := Days(nil).Count(noon, 10, 0); low != 10 || len(days) != 0 {
		t.Errorf("none at the full price: %d low, days %+v", low, days)
	}
}

func TestPays(t *testing.T) {
	used := Days{{Begins: noon.Add(-time.Hour), Full: First}}
	for name, c := range map[string]struct {
		days   Days
		amount int64
		most   int
		want   int
	}{
		"nothing":                       {nil, 0, 1000, 0},
		"less than a minute":            {nil, grid/2 - 1, 1000, 0},
		"one minute":                    {nil, grid / 2, 1000, 1},
		"the first minutes":             {nil, 10 * grid, 1000, 20},
		"after the first minutes":       {nil, 10*grid + grid/100, 1000, 21},
		"900 minutes, not 20":           {nil, 10*grid + 880*grid/100, 1000, 900},
		"at most so many":               {nil, 100 * grid, 10, 10},
		"a day used":                    {used, grid / 100, 1000, 1},
		"a day used, 100 minutes":       {used, grid, 1000, 100},
		"until its end, not the next":   {used, 23*60*grid/100 + grid/4, 1e6, 23 * 60},
		"and one of the next":           {used, 23*60*grid/100 + grid/2, 1e6, 23*60 + 1},
		"three days and 20 minutes":     {nil, 3*(24*grid+grid/5) + 10*grid, 1e6, 3*24*60 + 20},
		"at most, within the whole day": {nil, 1000 * grid, 24*60 + 7, 24*60 + 7},
	} {
		if got := c.days.Pays(price, noon, c.most, c.amount); got != c.want {
			t.Errorf("%s: %d minutes, want %d", name, got, c.want)
		}
	}
}

// Count goes over the low minutes of a day in one step. It says the same as one that asks for
// each minute by itself.
func TestCountIsTheSumOfItsMinutes(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		var days Days
		for begins := noon.Add(-30 * time.Hour); random.IntN(3) > 0; {
			begins = begins.Add(time.Duration(random.IntN(30*3600)) * time.Second)
			days = append(days, Day{Begins: begins, Full: 1 + random.IntN(First)})
			begins = begins.Add(Length)
		}
		from := noon.Add(time.Duration(random.IntN(3600)) * time.Second)
		minutes, full := random.IntN(4000), random.IntN(100)
		if random.IntN(2) == 0 {
			full = math.MaxInt
		}
		low, after := days.Count(from, minutes, full)

		wantLow, want := oneByOne(days, from, minutes, full)
		if low != wantLow || !reflect.DeepEqual(after, want) {
			t.Fatalf("%d minutes from %s, %d of them at the full price, days %+v:\n%d low, days %+v\nwant %d, days %+v", minutes, from, full, days, low, after, wantLow, want)
		}
	}
}

// oneByOne is Count as it is said: each minute alone.
func oneByOne(days Days, from time.Time, minutes, full int) (low int, after Days) {
	after = slices.Clone(days)
	for i := range minutes {
		begins := from.Add(time.Duration(i) * time.Minute)
		day := slices.IndexFunc(after, func(d Day) bool {
			return begins.Before(d.Begins.Add(Length)) && d.Begins.Before(begins.Add(Length))
		})
		switch {
		case full == 0 || day >= 0 && after[day].Full >= First:
			low++
			continue
		case day >= 0:
			after[day].Full++
		default:
			after = append(after, Day{Begins: begins, Full: 1})
			slices.SortFunc(after, func(a, b Day) int { return a.Begins.Compare(b.Begins) })
		}
		full--
	}
	return low, after
}

func TestStartedGB(t *testing.T) {
	for bytes, want := range map[int64]int64{0: 0, 1: 1, 1<<30 - 1: 1, 1 << 30: 1, 1<<30 + 1: 2, 5 << 30: 5} {
		if got := StartedGB(bytes); got != want {
			t.Errorf("%d bytes: %d GB, want %d", bytes, got, want)
		}
	}
}

// Phones that run side by side are paid from one credit.
func TestTogether(t *testing.T) {
	fresh := Phone{Price: price, From: noon}
	used := Phone{Price: price, From: noon, Days: Days{{Begins: noon.Add(-time.Hour), Full: First}}}
	flat := Phone{Price: Price{Full: grid / 2, Low: grid / 2}, From: noon}
	for name, c := range map[string]struct {
		phones []Phone
		amount int64
		want   int
	}{
		"no phone":                         {nil, 0, 5000},
		"two new ones":                     {[]Phone{fresh, fresh}, 20 * grid, 20},
		"two new ones, and after that":     {[]Phone{fresh, fresh}, 20*grid + grid/10, 25},
		"half a minute of both is nothing": {[]Phone{fresh, fresh}, grid - 1, 0},
		"a new one and one that goes on":   {[]Phone{fresh, used}, 10*grid + 2*grid/10 + 40*2*grid/100, 60},
		"one with one price":               {[]Phone{flat}, 60 * grid, 120},
		"at most so many":                  {[]Phone{fresh, flat}, 1e6 * grid, 5000},
	} {
		if got := Together(c.phones, 5000, c.amount); got != c.want {
			t.Errorf("%s: %d minutes, want %d", name, got, c.want)
		}
	}
}

// What Pays says is what Count charges, at every amount and from every day.
func TestPaysIsWhatCountCharges(t *testing.T) {
	for _, days := range []Days{nil, {{noon.Add(-23 * time.Hour), 3}}, {{noon.Add(-time.Hour), First}, {noon.Add(24 * time.Hour), 4}}} {
		for amount := int64(0); amount < 80*grid; amount += 7*grid/10 + 3 {
			n := days.Pays(price, noon, 1<<18, amount)
			low, _ := days.Count(noon, n, math.MaxInt)
			more, _ := days.Count(noon, n+1, math.MaxInt)
			if price.Of(n, low) > amount || price.Of(n+1, more) <= amount {
				t.Fatalf("%d pays %d minutes, which cost %d, and one more %d", amount, n, price.Of(n, low), price.Of(n+1, more))
			}
		}
	}
}

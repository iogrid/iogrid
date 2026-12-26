package phones

import (
	"reflect"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

const (
	full  = credit.Grid / 2
	low   = credit.Grid / 100
	aGB   = credit.Grid / 10
	hours = 60 // minutes
)

var noon = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// has is a workspace with this credit, whose phones have two prices and these days.
func has(available credit.Amount, days ...credit.PhoneDay) builds.Balance {
	return builds.Balance{Available: available, Prices: credit.Prices{IOS: full, Android: full},
		Phones: credit.Phones{LowPrice: low, GBDay: aGB, Days: days}}
}

// runs adds an open phone, whose next minute begins now.
func runs(b builds.Balance, phone string, free bool, held credit.Amount) builds.Balance {
	b.Open = append(b.Open, builds.OpenPhone{BuildID: "build-" + phone, PhoneID: phone, Free: free, Held: held,
		Next: phoneday.Phone{Price: phoneday.Price{Full: int64(full), Low: int64(low)}, Days: b.Phones.Of(phone), From: noon}})
	return b
}

func iphone(id string, state State) Phone {
	return Phone{ID: id, Platform: builds.PlatformIOS, Stays: true, State: state, Keeps: true}
}

// said is the cost of one phone among all, and of all together.
func said(t *testing.T, b builds.Balance, phones ...Phone) (*Cost, *Together) {
	t.Helper()
	_, together := costs(phones, []string{builds.PlatformIOS}, b, noon)
	return phones[0].Cost, together
}

func TestCost_BeforeItIsOpened(t *testing.T) {
	began := noon.Add(-3 * time.Hour)
	ends := began.Add(24 * time.Hour)
	for name, tc := range map[string]struct {
		has     builds.Balance
		left    int
		ends    *time.Time
		minutes int
	}{
		"nothing":                         {has(0), 20, nil, 0},
		"less than a minute":              {has(full - 1), 20, nil, 0},
		"ten minutes":                     {has(5 * credit.Grid), 20, nil, 10},
		"the first 20":                    {has(10 * credit.Grid), 20, nil, 20},
		"one more":                        {has(10*credit.Grid + low), 20, nil, 21},
		"15 hours: the page said 38 once": {has(19 * credit.Grid), 20, nil, 20 + 900},
		// The day costs 24.2 GRID, and then the next one begins at the full price.
		"a whole day":             {has(24*credit.Grid + 20*low), 20, nil, 24 * hours},
		"nearly a minute more":    {has(24*credit.Grid + 20*low + full - 1), 20, nil, 24 * hours},
		"a minute of the next":    {has(24*credit.Grid + 20*low + full), 20, nil, 24*hours + 1},
		"more than anybody needs": {has(1_000_000 * credit.Grid), 20, nil, 90 * 24 * hours},
		"5 minutes today": {has(8*credit.Grid, credit.PhoneDay{PhoneID: "a", Begins: began, Minutes: 5}),
			15, &ends, 15 + 50},
		"its 20 minutes today": {has(credit.Grid, credit.PhoneDay{PhoneID: "a", Begins: began, Minutes: 20}),
			0, &ends, 100},
		"another phone's day": {has(credit.Grid, credit.PhoneDay{PhoneID: "b", Begins: began, Minutes: 20}),
			20, nil, 2},
		"yesterday's": {has(credit.Grid, credit.PhoneDay{PhoneID: "a", Begins: noon.Add(-24 * time.Hour), Minutes: 20}),
			20, nil, 2},
	} {
		t.Run(name, func(t *testing.T) {
			want := &Cost{Price: full, Low: low, First: 20, Left: tc.left, DayEnds: tc.ends, Minutes: tc.minutes, GBDay: aGB}
			if got, together := said(t, tc.has, iphone("a", Paused)); !reflect.DeepEqual(got, want) || together != nil {
				t.Errorf("%+v, want %+v; together %+v", got, want, together)
			}
		})
	}
}

// A new phone has no day yet, whatever the others have used. Where there is no price, nothing is said.
func TestCost_OfANewPhone(t *testing.T) {
	b := has(11*credit.Grid, credit.PhoneDay{PhoneID: "a", Begins: noon.Add(-time.Hour), Minutes: 20})
	b.Prices.Android = 0
	all := []Phone{iphone("a", Paused), {ID: "c", Platform: builds.PlatformAndroid, State: Paused}}
	fresh, _ := costs(all, []string{builds.PlatformAndroid, builds.PlatformIOS}, b, noon)
	want := map[string]Cost{builds.PlatformIOS: {Price: full, Low: low, First: 20, Left: 20, Minutes: 120, GBDay: aGB}}
	if !reflect.DeepEqual(fresh, want) || all[0].Cost == nil || all[1].Cost != nil {
		t.Errorf("%+v, want %+v; %+v", fresh, want, all)
	}
}

// Phones that are open use the same credit, and what is held for them already pays for their next minutes.
func TestCost_BesideOthers(t *testing.T) {
	day := func(phone string, minutes int) credit.PhoneDay {
		return credit.PhoneDay{PhoneID: phone, Begins: noon.Add(-time.Hour), Minutes: minutes}
	}
	b := runs(has(8*credit.Grid, day("a", 20), day("b", 10)), "a", false, 10*low)
	got, together := said(t, b, iphone("a", Running))
	if got == nil || got.Minutes != 810 || got.Left != 0 || !reflect.DeepEqual(together, &Together{Phones: 1, Price: low, Minutes: 810}) {
		t.Errorf("one: %+v %+v", got, together)
	}
	// Ten minutes of both cost 5.1 GRID, and each further one 0.02.
	b = runs(b, "b", false, 5*credit.Grid)
	want := 10 + int((8*credit.Grid+10*low+5*credit.Grid-10*low-10*full)/(2*low))
	got, together = said(t, b, iphone("b", Running), iphone("a", Running))
	if got == nil || got.Minutes != want || got.Left != 10 || !reflect.DeepEqual(together, &Together{Phones: 2, Price: full + low, Minutes: want}) {
		t.Errorf("two: %+v %+v, want %d minutes", got, together, want)
	}
	// One that is still paused would run beside them.
	if got, _ = said(t, b, iphone("c", Paused)); got == nil || got.Minutes != 10+int((13*credit.Grid-10*full-10*full-10*low)/(full+2*low)) {
		t.Errorf("a third: %+v", got)
	}
	// One on his own Mac costs nothing, and takes nothing from the others.
	alone, _ := said(t, has(8*credit.Grid), iphone("c", Paused))
	own, together := said(t, runs(has(8*credit.Grid), "o", true, 0), iphone("o", Running))
	beside, _ := said(t, runs(has(8*credit.Grid), "o", true, 0), iphone("c", Paused))
	if own == nil || !own.Free || own.Minutes != 0 || together != nil || !reflect.DeepEqual(alone, beside) {
		t.Errorf("his own Mac: %+v %+v; beside it %+v, alone %+v", own, together, beside, alone)
	}
	// An operator has frozen the workspace: nothing goes on, whatever is held.
	b.Frozen = true
	if got, together = said(t, b, iphone("b", Running)); got.Minutes != 0 || together.Minutes != 0 {
		t.Errorf("frozen: %+v %+v", got, together)
	}
}

// A phone that was paused goes on for some minutes until all is saved. It is not open any more: its card says what the next opening
// costs, also where it ran on his own Mac, and it uses nothing of the credit beside others. What is held for it comes back.
func TestCost_WhileItIsSaved(t *testing.T) {
	day := credit.PhoneDay{PhoneID: "a", Begins: noon.Add(-time.Hour), Minutes: 5}
	saved := func(b builds.Balance, free bool, held credit.Amount) builds.Balance {
		b = runs(b, "a", free, held)
		b.Open[len(b.Open)-1].Ended = true
		b.Runs = []builds.Run{{BuildID: "build-a", Phone: true, Minutes: 5, Amount: 5 * full}}
		return b
	}
	want, _ := said(t, has(9*credit.Grid, day), iphone("a", Paused))
	for name, b := range map[string]builds.Balance{
		"on a Mac of ours": saved(has(8*credit.Grid, day), false, credit.Grid), "on his own": saved(has(9*credit.Grid, day), true, 0),
	} {
		if got, together := said(t, b, iphone("a", Saving)); !reflect.DeepEqual(got, want) || together != nil {
			t.Errorf("%s: %+v, want %+v; together %+v", name, got, want, together)
		}
	}
	alone, one := said(t, runs(has(9*credit.Grid, day), "b", false, 0), iphone("b", Running))
	got, together := said(t, saved(runs(has(8*credit.Grid, day), "b", false, 0), false, credit.Grid), iphone("b", Running), iphone("a", Saving))
	if !reflect.DeepEqual(got, alone) || !reflect.DeepEqual(together, one) || one.Phones != 1 {
		t.Errorf("beside another: %+v %+v, want %+v %+v", got, together, alone, one)
	}
}

func TestCost_OfThisOpening(t *testing.T) {
	b := runs(has(credit.Grid), "a", false, 0)
	b.Runs = []builds.Run{{BuildID: "other", Minutes: 7, Amount: 7 * full}, {BuildID: "build-a", Phone: true, Minutes: 30, Amount: 10*credit.Grid + 10*low}}
	if got, _ := said(t, b, iphone("a", Running)); got == nil || got.UsedMinutes != 30 || got.Used != 10*credit.Grid+10*low {
		t.Errorf("%+v", got)
	}
}

// A phone that was opened before phones had two prices has a hold without its name: the page says about it what it said before.
// A billing-svc of before has one price.
func TestCost_WhileTheServicesAreReplaced(t *testing.T) {
	b := runs(has(credit.Grid), "", false, 0)
	all := []Phone{iphone("a", Running), iphone("b", Paused)}
	costs(all, nil, b, noon)
	if all[0].Cost != nil || all[1].Cost == nil {
		t.Errorf("%+v", all)
	}
	b = has(20 * credit.Grid)
	b.Phones = credit.Phones{}
	if got, _ := said(t, b, iphone("a", Paused)); got == nil || got.Price != full || got.Low != full || got.Minutes != 40 || got.GBDay != 0 {
		t.Errorf("one price: %+v", got)
	}
	b.Prices = credit.Prices{}
	if got, _ := said(t, b, iphone("a", Paused)); got != nil {
		t.Errorf("no price: %+v", got)
	}
}

func TestCost_OfItsData(t *testing.T) {
	since := noon.Add(-time.Hour)
	phone := func(bytes int64) Phone {
		p := iphone("a", Paused)
		p.Data, p.UnpaidSince = &Kept{Version: 1, Bytes: bytes}, &since
		return p
	}
	for bytes, gb := range map[int64]int64{1: 1, 1 << 30: 1, 1<<30 + 1: 2, 5 << 30: 5} {
		if got, _ := said(t, has(0), phone(bytes)); got.GB != gb || got.Storage != aGB*credit.Amount(gb) {
			t.Errorf("%d bytes: %+v", bytes, got)
		}
	}
	if got, _ := said(t, has(0), iphone("a", Paused)); got.GB != 0 || got.Storage != 0 {
		t.Errorf("without data: %+v", got)
	}
	// The mark goes as soon as the credit is enough, not only when the day is charged.
	for _, tc := range []struct {
		available credit.Amount
		frozen    bool
		marked    bool
	}{{2*aGB - 1, false, true}, {2 * aGB, false, false}, {2 * aGB, true, true}} {
		b, all := has(tc.available), []Phone{phone(1<<30 + 1)}
		b.Frozen = tc.frozen
		if costs(all, nil, b, noon); (all[0].UnpaidSince != nil) != tc.marked {
			t.Errorf("%+v: %v", tc, all[0].UnpaidSince)
		}
	}
	gone := phone(1)
	gone.State = Deleted
	if got, _ := said(t, has(credit.Grid), gone); got != nil {
		t.Errorf("a deleted one: %+v", got)
	}
}

package builds_test

import (
	"maps"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// What a phone has cost since its day began: all its openings, each minute once, and none of the day before.
func TestMinutesSince(t *testing.T) {
	st := store.NewInMemory(nil)
	svc := builds.NewService(builds.Options{Store: st, Dispatcher: workloadclient.NewInMemory(nil), Credit: credittest.New()})
	begins := time.Now().Add(-10 * time.Hour)
	at := func(minutes int) *time.Time { t := begins.Add(time.Duration(minutes) * time.Minute); return &t }
	for id, b := range map[string]builds.Build{
		"first":           {Hold: &builds.Hold{Hold: credit.Hold{PhoneID: "a", ChargedMinutes: 7}, CountsFrom: at(0), CountsUntil: at(7)}},
		"second":          {Hold: &builds.Hold{Hold: credit.Hold{PhoneID: "a", ChargedMinutes: 5}, CountsFrom: at(100), CountsUntil: at(105)}},
		"over its begin":  {Hold: &builds.Hold{Hold: credit.Hold{PhoneID: "b", ChargedMinutes: 300}, CountsFrom: at(-290), CountsUntil: at(10)}},
		"the day before":  {Hold: &builds.Hold{Hold: credit.Hold{PhoneID: "a", ChargedMinutes: 60}, CountsFrom: at(-90), CountsUntil: at(-30)}},
		"no phone":        {Hold: &builds.Hold{Hold: credit.Hold{ChargedMinutes: 50}, CountsFrom: at(1), CountsUntil: at(51)}},
		"of nobody we":    {Hold: &builds.Hold{Hold: credit.Hold{PhoneID: "c", ChargedMinutes: 9}, CountsFrom: at(1), CountsUntil: at(10)}},
		"another's":       {WorkspaceID: "theirs", Hold: &builds.Hold{Hold: credit.Hold{PhoneID: "a", ChargedMinutes: 9}, CountsFrom: at(1), CountsUntil: at(10)}},
		"still open":      {Hold: &builds.Hold{Open: true, Hold: credit.Hold{PhoneID: "a"}}},
		"booked just now": {Hold: &builds.Hold{Hold: credit.Hold{PhoneID: "b", ChargedMinutes: 4}, CountsFrom: at(590), CountsUntil: at(594)}},
	} {
		b.ID, b.Status, b.SubmittedAt = id, builds.StatusSucceeded, begins
		if b.WorkspaceID == "" {
			b.WorkspaceID = "ours"
		}
		if err := st.Create(bg, &b, 100); err != nil {
			t.Fatal(err)
		}
	}
	b := builds.Balance{Runs: []builds.Run{{BuildID: "still open", Phone: true, PhoneID: "a", Minutes: 3}, {BuildID: "booked just now", Phone: true, PhoneID: "b", Minutes: 5},
		{BuildID: "of a link", Phone: true, Minutes: 30}}}
	got, err := svc.MinutesSince(bg, "ours", map[string]time.Time{"a": begins, "b": begins}, b)
	if want := map[string]int{"a": 7 + 5 + 3, "b": 10 + 5}; err != nil || !maps.Equal(got, want) {
		t.Errorf("%v, %v, want %v", got, err, want)
	}
	if got, err := svc.MinutesSince(bg, "ours", nil, b); err != nil || len(got) != 0 {
		t.Errorf("no phone has a day: %v, %v", got, err)
	}
}

package ledger

import (
	"strings"
	"testing"
	"time"
)

// What the page tells a person to do, it also lets him do, for every check of a payer.
func TestTheTextFitsTheButtons(t *testing.T) {
	day := time.Now()
	for why := range whyText {
		for _, check := range []string{"clear", Unchecked, Restricted, "missing"} {
			for _, a := range []FromPing{
				{Money: Money{Receipt: true, Outside: "tx", Quantity: 3}, Transfers: 1},
				{Money: Money{Outside: "tx"}, Transfers: 1},
				{Money: Money{Outside: "tx"}, Transfers: 1, Day: &day},
				{Transfers: 1, Day: &day},
				{Transfers: 3, Day: &day},
			} {
				switch {
				case bookable[why] && !a.Receipt, why == WrongMoney && (a.Receipt || a.Day != nil), (why == Small) != (a.Day != nil), why == Unchecked && check != Unchecked:
					continue // there is no such entry
				}
				a.State, a.Why, a.Check = "operator", why, check
				text := a.Text()
				says := func(s string) bool { return strings.Contains(text, s) }
				yet := strings.HasPrefix(text, stillChecked)
				if says("Send it back by hand") && !yet && !a.MaySendBack() {
					t.Errorf("%s, payer %s, %d transfers, on the day %v: nothing goes back, and the page says: %s", why, check, a.Transfers, a.Day, text)
				}
				if (says("book it there") || says("book what has arrived")) && !yet && !a.MayBook() {
					t.Errorf("%s, payer %s: it cannot be booked, and the page says: %s", why, check, text)
				}
				if why == Played {
					continue // nobody has paid
				}
				if want := map[string]string{Restricted: "send nothing back", "missing": "Ask Ping"}[check]; !says(want) {
					t.Errorf("%s, payer %s: the page does not say %q: %s", why, check, want, text)
				}
				if check == Unchecked && !yet && !says("Ask Ping before you give anything") {
					t.Errorf("%s, payer %s, %d transfers: the page says: %s", why, check, a.Transfers, text)
				}
			}
		}
	}
}

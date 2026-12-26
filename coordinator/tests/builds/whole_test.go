//go:build integration

package builds

import (
	"fmt"
	"slices"
	"testing"
)

type appOnPhone struct {
	ID, App      string
	Waits        bool
	NotInstalled bool `json:"not_installed"`
}

func (p *owned) apps() (names []string, all []appOnPhone) {
	p.t.Helper()
	var now struct{ Apps []appOnPhone }
	p.w.asOwner(p.t, "GET", "/"+p.ID, "", 200, &now)
	for _, a := range now.Apps {
		names = append(names, a.App)
	}
	return names, now.Apps
}

func (p *owned) gets(name, id string) {
	p.t.Helper()
	p.w.asOwner(p.t, "POST", "/"+p.ID+"/apps", fmt.Sprintf(`{"build_id":%q}`, p.w.sends(p.t, name, id)), 200, nil)
}

// His phone has several apps and a home screen. He adds one while it is open, removes one on the phone and another one on the page, and
// each of them keeps its own data for as long as it is there. The list goes the whole way: from the page through the order and the
// Mac to the program of the device, and what became of the apps comes back.
func phoneWithSeveralApps(t *testing.T, w *world) {
	m := w.androidMac(t, 1)
	m.trust(t)
	m.start(t)
	p := w.newPhone(t)
	p.gets("Cinema", "com.example.cinema")
	p.gets("Notes", "com.example.notes.broken") // see whole.go of the made-up device

	p.begins("")
	p.until("the home screen", func(_ bool, m map[string]any) bool {
		if m["t"] != "hello" {
			return false
		}
		if got := fmt.Sprint(m["buttons"]); got != "[back home]" {
			t.Errorf("the page hears of the buttons %s", got)
		}
		return true
	})
	p.tells("app com.example.cinema: new")
	p.tells("app com.example.notes.broken: new, not installed")
	p.tells("to be seen on the home screen: com.example.shop, com.example.cinema.")
	p.types(2)
	p.gets("Chess", "com.example.chess")
	if names, all := p.apps(); !slices.Equal(names, []string{"Shop", "Cinema", "Notes", "Chess"}) || all[0].Waits || !all[3].Waits {
		t.Errorf("an app that comes while the phone is open: %+v", all)
	}
	p.say(map[string]any{"t": "text", "text": "remove com.example.shop"})
	p.pauses()
	names, all := p.apps()
	if !slices.Equal(names, []string{"Cinema", "Notes", "Chess"}) || all[0].NotInstalled || !all[1].NotInstalled || all[2].NotInstalled || all[2].Waits {
		t.Fatalf("what the phone said of its apps: %+v", all)
	}
	w.paid(t, p.order, m) // one phone, whatever is on it

	p.opens("")
	p.tells("app com.example.cinema: goes on after 3")
	p.tells("app com.example.chess: new")
	p.tells("to be seen on the home screen: com.example.cinema, com.example.chess.")
	p.types(1)
	p.pauses()
	w.asOwner(t, "DELETE", "/"+p.ID+"/apps/"+all[0].ID, "", 200, nil)
	p.opens("")
	p.tells("app com.example.chess: goes on after 4")
	p.tells("app com.example.cinema: gone")
	p.tells("to be seen on the home screen: com.example.chess.")
	p.pauses()
	if names, _ := p.apps(); !slices.Equal(names, []string{"Notes", "Chess"}) {
		t.Errorf("%v", names)
	}

	w.asOwner(t, "DELETE", "/"+p.ID, "", 204, nil)
	m.nothingLeft(t, p.ViewerKey)
}

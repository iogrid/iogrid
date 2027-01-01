package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// An administrator stops a computer and lets it work again. Everybody who gives it work or connections
// reads it, its owner reads why, and it goes on to reach us: what runs there has to be reported.
func TestAComputerIsStopped(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	id, cred := pair(t, base, st, "mac")
	url := base + "/internal/v1/providers/" + id
	const admin = "44444444-4444-4444-8444-444444444444"
	put := func(when, token, body string, want int, says string) {
		t.Helper()
		if code, answer := call(t, http.MethodPut, url+"/stop", token, body); code != want || !strings.Contains(answer, says) {
			t.Errorf("%s: %d %s, want %d %s", when, code, answer, want, says)
		}
	}
	word := func(stopped, reason string) string {
		return `{"stopped":` + stopped + `,"by":"` + admin + `","reason":"` + reason + `"}`
	}
	reads := func(when string, held bool, why string) {
		t.Helper()
		if _, body := call(t, http.MethodGet, url+"/build-trust", svcToken, ""); strings.Contains(body, `"held":true`) != held {
			t.Errorf("%s: workloads-svc reads %s", when, body)
		}
		if code, body := call(t, http.MethodGet, url+"/public-key", svcToken, ""); code != http.StatusOK || strings.Contains(body, `"held":true`) != held {
			t.Errorf("%s: vpn-svc reads %d %s", when, code, body)
		}
		_, body := call(t, http.MethodGet, base+"/internal/v1/programs?owner="+owner, svcToken, "")
		if strings.Contains(body, `"stopped_at"`) != held || strings.Contains(body, `"stopped_why":"`+why+`"`) != held {
			t.Errorf("%s: its owner reads %s", when, body)
		}
		if code, body := call(t, http.MethodPost, base+"/api/v1/providers/"+id+"/program", cred, `{"version":"0.1.9","state":"current"}`); code != http.StatusOK {
			t.Errorf("%s: it does not reach us: %d %s", when, code, body)
		}
		p, err := st.GetProvider(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if hears, err := st.UpdateLastSeen(context.Background(), id, p.PublicKey, time.Now().UTC(), false); err != nil || hears != (store.Hears{Paused: held}) {
			t.Errorf("%s: its program hears %+v, %v", when, hears, err)
		}
	}
	reads("at first", false, "")

	put("nobody", "", word("true", "Too slow."), http.StatusUnauthorized, "")
	put("the program itself", cred, word("false", "Let me."), http.StatusUnauthorized, "")
	put("nothing said", svcToken, `{"by":"`+admin+`","reason":"why"}`, http.StatusBadRequest, "")
	put("no reason", svcToken, word("true", "  "), http.StatusBadRequest, "")
	put("a long reason", svcToken, word("true", strings.Repeat("ä", 301)), http.StatusBadRequest, "")
	put("nobody's word", svcToken, `{"stopped":true,"reason":"why"}`, http.StatusBadRequest, "")
	reads("still", false, "")

	put("stopped", svcToken, word("true", " It answers\\n too slowly. "), http.StatusOK, `"before":false`)
	reads("stopped", true, "It answers too slowly.")
	put("once more", svcToken, word("true", "It answers too slowly."), http.StatusOK, `"before":true`)
	put("it works again", svcToken, word("false", "It is repaired."), http.StatusOK, `"before":true`)
	reads("it works again", false, "")

	if code, _ := call(t, http.MethodPut, base+"/internal/v1/providers/"+stranger+"/stop", svcToken, word("true", "why")); code != http.StatusNotFound {
		t.Errorf("a computer that nobody has: %d", code)
	}
}

// Whoever deletes all that ioGrid has on a stopped computer comes back with a new key, and is not stopped. The
// administrators read that it may be the same one, and its owner does not.
func TestAStoppedComputerThatComesBackIsSeen(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	before, _ := pair(t, base, st, "studio")
	const admin = "44444444-4444-4444-8444-444444444444"
	if code, body := call(t, http.MethodPut, base+"/internal/v1/providers/"+before+"/stop", svcToken, `{"stopped":true,"by":"`+admin+`","reason":"Wrong answers."}`); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	if err := st.RemoveProvider(context.Background(), "99999999-9999-4999-8999-999999999999", before); err != nil {
		t.Fatal(err)
	}
	pair(t, base, st, "studio")
	says := `"like_stopped":{"provider_id":"` + before + `","name":"studio"`
	if _, body := call(t, http.MethodGet, base+"/internal/v1/programs", svcToken, ""); !strings.Contains(body, says) || !strings.Contains(body, `"stopped_why":"Wrong answers.","same_name":true`) {
		t.Errorf("an administrator reads %s", body)
	}
	if _, body := call(t, http.MethodGet, base+"/internal/v1/programs?owner=99999999-9999-4999-8999-999999999999", svcToken, ""); strings.Contains(body, "like_stopped") || !strings.Contains(body, `"studio"`) {
		t.Errorf("its owner reads %s", body)
	}
}

func TestLikeStopped(t *testing.T) {
	at := time.Now()
	old := store.Program{ProviderID: "old", OwnerUserID: "zoe", Name: "studio", Address: "192.0.2.7", HeldAt: at, HeldWhy: "why"}
	older := old
	older.ProviderID, older.HeldAt = "older", at.Add(-time.Hour)
	six := old
	six.Address = "2001:db8:1:2::7"
	for name, c := range map[string]struct {
		is            store.Program
		stopped       store.Program
		name, address bool
	}{
		"the same name and address":  {store.Program{OwnerUserID: "zoe", Name: "studio", Address: "192.0.2.7"}, old, true, true},
		"the name with a number":     {store.Program{OwnerUserID: "zoe", Name: "Studio (2)", Address: "198.51.100.1"}, old, true, false},
		"another name":               {store.Program{OwnerUserID: "zoe", Name: "desk", Address: "192.0.2.7"}, old, false, true},
		"another half of an address": {store.Program{OwnerUserID: "zoe", Name: "desk", Address: "2001:db8:1:2:9::1"}, six, false, true},
		"another home":               {store.Program{OwnerUserID: "zoe", Name: "desk", Address: "2001:db8:1:3::7"}, six, false, false},
		"nothing known":              {store.Program{OwnerUserID: "zoe"}, store.Program{ProviderID: "old", OwnerUserID: "zoe", HeldAt: at}, false, false},
		"of somebody else":           {store.Program{OwnerUserID: "ann", Name: "studio", Address: "192.0.2.7"}, old, false, false},
		"there before the stop":      {store.Program{OwnerUserID: "zoe", Name: "studio", AddedAt: at.Add(-time.Minute)}, old, false, false},
		"stopped too":                {store.Program{OwnerUserID: "zoe", Name: "studio", HeldAt: at}, old, false, false},
	} {
		if c.is.AddedAt.IsZero() {
			c.is.AddedAt = at.Add(time.Minute)
		}
		got := likeStopped(c.is, []store.Program{c.stopped})
		if (got != nil) != (c.name || c.address) || got != nil && (got.SameName != c.name || got.SameAddress != c.address) {
			t.Errorf("%s: %+v, want the same name %v and the same address %v", name, got, c.name, c.address)
		}
	}
	is := store.Program{OwnerUserID: "zoe", Name: "studio", AddedAt: at.Add(time.Minute)}
	if got := likeStopped(is, []store.Program{older, old, older}); got == nil || got.ProviderID != "old" {
		t.Errorf("of three: %+v, want the one that was stopped last", got)
	}
}

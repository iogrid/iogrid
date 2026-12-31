package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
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
		if paused, err := st.UpdateLastSeen(context.Background(), id, p.PublicKey, time.Now().UTC(), false); err != nil || paused != held {
			t.Errorf("%s: its program hears %v, %v", when, paused, err)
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

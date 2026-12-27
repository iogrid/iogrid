package server

import (
	"net/http"
	"strings"
	"testing"
)

// A computer says what it measured, and only about itself.
func TestAComputerTellsAboutItsAI(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	id, cred := pair(t, base, st, "mac")
	other, _ := pair(t, base, st, "other")
	report := `{"version":"0.1.9","chip":" Apple\n M1\u0000 ","macos":"15.7","graphics_cores":8,"memory_mib":8192,"graphics_mib":5461,
		"models":["whisper-small.en"],"missing":[],"of_a_later_version":1,
		"measured":[{"model":"whisper-small.en","neural":false,"loaded_ms":900,"middle_ms":700,"slowest_ms":800,"first_ms":690,"work":20000,"wrong_percent":0}]}`
	tell := func(when, id, token, body string, want int) {
		t.Helper()
		if code, answer := call(t, http.MethodPost, base+"/api/v1/providers/"+id+"/ai", token, body); code != want {
			t.Errorf("%s: %d %s, want %d", when, code, answer, want)
		}
	}
	tell("its own", id, cred, report, http.StatusOK)
	tell("another", other, cred, report, http.StatusForbidden)
	tell("nobody", id, "", report, http.StatusUnauthorized)
	tell("no version", id, cred, `{"chip":"Apple M1"}`, http.StatusBadRequest)
	tell("no real version", id, cred, `{"version":"0.1.9 \u0000"}`, http.StatusBadRequest)
	tell("no JSON", id, cred, `{`, http.StatusBadRequest)
	tell("too much", id, cred, `{"version":"0.1.9","missing":["`+strings.Repeat("a", 33<<10)+`"]}`, http.StatusBadRequest)

	// What it shall listen with. Another computer does not hear it.
	if err := st.SetAIListeners(t.Context(), id, []string{"b", "a"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, token string
		code      int
		says      string
	}{
		{id, cred, http.StatusOK, `{"listeners":["b","a"]}`}, {id, "", http.StatusUnauthorized, ""}, {other, cred, http.StatusForbidden, ""},
	} {
		if code, answer := call(t, http.MethodGet, base+"/api/v1/providers/"+c.id+"/ai", c.token, ""); code != c.code || !strings.Contains(answer, c.says) {
			t.Errorf("what it shall listen with: %d %s, want %d", code, answer, c.code)
		}
	}
	for list, good := range map[string]bool{"whisper-small.en": true, "a,b": true, "": false, "a,a": false, "a, b": false, "a,": false, "A": false, "../a": false} {
		if _, err := Listeners(list); (err == nil) != good {
			t.Errorf("%q: %v", list, err)
		}
	}

	all, err := st.AIComputers(t.Context())
	if err != nil || len(all) != 1 {
		t.Fatalf("%+v, %v", all, err)
	}
	it := all[0]
	if it.ProviderID != id || it.Name != "mac" || it.Chip != "Apple M1" || it.GraphicsMiB != 5461 || len(it.Measured) != 1 ||
		it.Measured[0].MiddleMS != 700 || it.Measured[0].WrongPercent == nil {
		t.Errorf("%+v", it)
	}
}

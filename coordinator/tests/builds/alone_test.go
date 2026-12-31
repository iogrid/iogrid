//go:build integration

package builds

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
)

// hold is the word of an administrator that this Mac gets nothing new, or may go on.
func (m *mac) hold(t *testing.T, on bool) {
	t.Helper()
	code, body := call(t, http.DefaultClient, "PUT", m.w.providers.url()+"/internal/v1/providers/"+m.id+"/stop", m.w.serviceToken,
		fmt.Sprintf(`{"stopped":%v,"by":"%s","reason":"test"}`, on, admin))
	if code != 200 {
		t.Fatalf("stop: %d %s", code, body)
	}
}

// Three things that sound alike and know nothing of each other: a key of a customer that orders builds and nothing
// else, a Mac that was paired for builds and nothing else, and a Mac that an administrator has stopped for a while.
// The key opens no other door, the stop holds although the Mac may build, and after it the one builds for the other.
func buildsAloneOnBothSides(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.onlyBuilds(t)
	m.trust(t)

	code, answer := w.website(t, w.customer, "POST", "/customer/api-keys", `{"workspace_id":"`+workspace+`","label":"ci","scope":"builds"}`)
	var made struct{ Plaintext string }
	if err := json.Unmarshal([]byte(answer), &made); code != 201 || err != nil || made.Plaintext == "" {
		t.Fatalf("a key for builds: %d, %v", code, err)
	}
	if code, body := call(t, w.client, "POST", w.front.build+"/v1/programs", made.Plaintext, `{"image":"`+someImage+`"}`); code != 401 {
		t.Errorf("the key for builds orders a program: %d %s", code, body)
	}

	m.hold(t, true)
	dir, text := t.TempDir(), "private code "+random()
	write(t, dir, "a", text)
	r := w.tool(t, dir, []string{"IOGRID_API_KEY=" + made.Plaintext}, "--command", "mkdir build; python3 -m zipfile -c build/App.ipa a")
	id := r.id(t)
	r.says(t, "waiting: ")
	asks := &computer{m, "192.0.2.77"}
	for _, query := range []string{"protocol=2&platforms=ios,android&max_builds=1&memory_mib=65536", takesPrograms} {
		if got := asks.polls(t, query); len(got) != 0 {
			t.Errorf("a Mac that is stopped got %+v", got)
		}
	}
	if v := w.build(t, id); v.Status != "queued" {
		t.Errorf("while the Mac is stopped the build is %s", v.Status)
	}

	m.hold(t, false)
	m.start(t)
	r.exits(t, 0)
	if got := inZip(t, filepath.Join(dir, "iogrid-results", "App.ipa"), "a"); got != text {
		t.Errorf("result = %q", got)
	}
	w.paid(t, id, m)
	if got := asks.polls(t, takesPrograms); len(got) != 0 {
		t.Errorf("after the stop a Mac for builds got %+v", got)
	}
	m.nothingLeft(t, text)
}

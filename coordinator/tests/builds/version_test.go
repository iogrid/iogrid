//go:build integration

package builds

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// releases stands for our releases: these versions have a package that Apple has signed.
func releases(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains([]string{"/v9.0.1/iogrid.pkg", "/v9.0.2/iogrid.pkg"}, r.URL.Path) {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v"
}

// atVersion is what we see of the version of a Mac.
type atVersion struct {
	State     string
	Customers int
	Why       string
	Refused   bool
}

func (m *mac) program(t *testing.T) atVersion {
	t.Helper()
	code, body := call(t, http.DefaultClient, "GET", m.w.providers.url()+"/internal/v1/programs?owner="+m.owner.id, m.w.serviceToken, "")
	var out struct{ Machines []atVersion }
	if err := json.Unmarshal([]byte(body), &out); code != 200 || err != nil || len(out.Machines) != 1 {
		t.Fatalf("the versions of the machines: %d %s", code, body)
	}
	return out.Machines[0]
}

func (m *mac) isAt(t *testing.T, state string) atVersion {
	t.Helper()
	eventually(t, "the new version to be "+state, func() bool { return m.program(t).State == state })
	return m.program(t)
}

// order is what an administrator wants of a version, for this Mac.
func (m *mac) order(t *testing.T, want int, version, more string) {
	t.Helper()
	code, body := call(t, http.DefaultClient, "POST", m.w.providers.url()+"/internal/v1/programs/orders", m.w.serviceToken,
		fmt.Sprintf(`{"by":%q,"reason":"a test","version":%q,"what":"Phones start faster.",%s}`, admin, version, more))
	if code != want {
		t.Fatalf("the order for %s: %d %s", version, code, body)
	}
}

// wants is the file in which iogridd says to the job of root what it wants.
func (m *mac) wants(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(m.dir, ".iogrid", "update-wanted"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(raw)
}

// root says how far it is. On a Mac that is org.iogrid.update.
func (m *mac) root(t *testing.T, version, step, why string) {
	t.Helper()
	write(t, m.dir, "said.new", fmt.Sprintf(`{"version":%q,"step":%q,"why":%q}`, version, step, why))
	if err := os.Rename(filepath.Join(m.dir, "said.new"), filepath.Join(m.dir, "update.json")); err != nil {
		t.Fatal(err)
	}
}

// We say that a version is there, and the owner says yes on the page. The customer who is on it
// goes to his end, nobody else gets on it, and then root has its turn. The new version does not
// run there: the Mac works on, and we read why.
func newVersion(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	named := fmt.Sprintf(`"machines":[%q]`, m.id)
	m.order(t, http.StatusConflict, "9.0.3", `"way":"offer",`+named)
	m.order(t, http.StatusOK, "9.0.1", `"way":"offer",`+named)
	m.start(t)
	m.isAt(t, "offered")
	const there = "Version 9.0.1 is there. Phones start faster. To get it: iogridd update"
	if said, _ := m.command("status").CombinedOutput(); !strings.Contains(string(said), there) {
		t.Errorf("the owner does not read of it: %s", said)
	}
	if wish := m.wants(t); wish != "" {
		t.Errorf("root hears %q before the owner has said yes", wish)
	}

	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	first := w.tool(t, dir, nil, "--no-results", "--command", waits)
	vm, _ := m.vm(t, "a", code)
	press := fmt.Sprintf(`{"by":%q,"version":"9.0.1"}`, m.owner.id) // "Update now", as gateway-bff says it
	if code, body := call(t, http.DefaultClient, "POST", m.w.providers.url()+"/internal/v1/providers/"+m.id+"/program", m.w.serviceToken, press); code != http.StatusNoContent {
		t.Fatalf("the owner says yes on the page: %d %s", code, body)
	}
	eventually(t, "root to be asked for the package", func() bool { return m.wants(t) == "fetch 9.0.1\n" })
	m.root(t, "9.0.1", "ready", "")
	if at := m.isAt(t, "waiting"); at.Customers != 1 {
		t.Errorf("it waits for %d customers, want 1", at.Customers)
	}
	second := w.tool(t, dir, nil, "--no-results", "--command", "test -s a")
	second.says(t, "waiting: ")
	time.Sleep(35 * time.Second) // so long it wants to be free before it calls root
	if wish := m.wants(t); wish != "" {
		t.Errorf("root hears %q while a customer is there", wish)
	}
	write(t, vm, "go", "")
	first.exits(t, 0)
	eventually(t, "root to be asked for the change", func() bool { return m.wants(t) == "install 9.0.1\n" })
	if n := m.begun(t); n != 1 {
		t.Errorf("%d builds have begun, want 1: it takes none before a new version", n)
	}

	m.root(t, "9.0.1", "failed", "it does not start")
	if at := m.isAt(t, "failed"); at.Why != "it does not start" {
		t.Errorf("we read %q", at.Why)
	}
	second.exits(t, 0)
	m.order(t, http.StatusOK, "9.0.1", `"way":"offer","share":0`)
}

// A Mac has to have a version, and its program does not get it. At the time that we have set it
// gets no build any more, and with our word "now" it loses the one that runs there.
func versionThatMust(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	r := w.tool(t, dir, nil, "--no-results", "--command", waits)
	_, lost := m.vm(t, "a", code)
	must := func(now bool) {
		t.Helper()
		due := time.Now().Add(-11 * time.Minute).Format(time.RFC3339)
		m.order(t, http.StatusOK, "9.0.2", fmt.Sprintf(`"way":"must","due":%q,"now":%t,"machines":[%q]`, due, now, m.id))
		// A program has ten minutes to obey, from when it could hear of it.
		if _, err := w.providers.db.Exec(t.Context(), "UPDATE program_orders SET ordered_at = ordered_at - interval '11 minutes' WHERE version = '9.0.2'"); err != nil {
			t.Fatal(err)
		}
	}
	must(false)
	if !m.program(t).Refused {
		t.Error("we do not see that it gets no orders")
	}
	time.Sleep(15 * time.Second) // more than one poll
	if v := w.build(t, r.id(t)); v.Status != "running" {
		t.Errorf("without our word \"now\" the build is %q", v.Status)
	}
	must(true)
	m.nothingLeft(t, code)
	if v := w.build(t, r.id(t)); v.Status != "queued" {
		t.Errorf("after our word \"now\" the build is %q", v.Status)
	}
	r.says(t, "waiting: ")
	time.Sleep(15 * time.Second)
	if n := m.begun(t); n != 1 {
		t.Errorf("%d builds have begun, want the one from before", n)
	}

	// We take it back, and the Mac works again.
	m.order(t, http.StatusOK, "9.0.2", `"way":"must","share":0`)
	vm, attempt := m.vm(t, "a", code)
	if attempt == lost {
		t.Error("the build goes on in the attempt that was ended")
	}
	write(t, vm, "go", "")
	r.exits(t, 0)
	w.paid(t, r.id(t), m)
}

//go:build integration

package builds

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// remove takes the Mac out of its owner's account, as gateway-bff does for him. The second call,
// which ends at once what runs there, can fail: then the next poll of the Mac does the same.
func (m *mac) remove(t *testing.T, atOnce bool) {
	t.Helper()
	calls := []string{m.w.providers.url() + "/internal/v1/providers/" + m.id + "/removal"}
	if atOnce {
		calls = append(calls, m.w.workloads.url()+"/internal/v1/providers/"+m.id+"/release")
	}
	for _, url := range calls {
		if code, body := call(t, http.DefaultClient, "POST", url, m.w.serviceToken, fmt.Sprintf(`{"by":%q}`, m.owner.id)); code != 204 {
			t.Fatalf("%s: %d %s", url, code, body)
		}
	}
}

// An owner removes his Mac while a customer uses a phone on it. The phone ends at once. The
// customer pays the minutes that he had, and the owner keeps his share of them.
func ownerRemovesDuringPhone(t *testing.T, w *world) {
	m := w.mac(t, 1)
	m.trust(t)
	m.start(t)
	_, reference := w.app(t, w.apiKey)
	p := w.phone(t, reference, m)
	p.runs(6)
	p.takes(1, 6, 5)
	p.runs(9)
	m.remove(t, true)
	if reason := p.ends(); reason != "device_lost" {
		t.Errorf("the customer is told %q", reason)
	}
	p.charged(m, 9, map[int]int{1: 5, 0: 4})
	m.nothingLeft(t)
}

// He removes it while it builds, and nobody but the Mac itself hears of it. It asks for its next
// build, learns it so and deletes its virtual machine, and the build begins anew on another Mac.
// It gets nothing any more until he adds it again, and then it is not a checked one.
func ownerRemovesDuringBuild(t *testing.T, w *world) {
	his, other := w.mac(t, 1), w.mac(t, 1)
	his.trust(t)
	his.start(t)
	dir, code := t.TempDir(), "private code "+random()
	write(t, dir, "a", code)
	r := w.tool(t, dir, nil, "--no-results", "--command", waits)
	_, lost := his.vm(t, "a", code)
	eventually(t, "the log", func() bool { return strings.Contains(r.log.String(), "begun\n") })
	his.remove(t, false)
	his.nothingLeft(t, code)
	if v := w.build(t, r.id(t)); v.Status != "queued" {
		t.Errorf("without a Mac the build is %+v", v)
	}
	if status, body := his.call(t, "GET", "/"+lost+"/source", ""); status == 200 {
		t.Errorf("a removed Mac still gets the source: %s", body)
	}

	other.trust(t)
	other.start(t)
	vm, attempt := other.vm(t, "a", code)
	if attempt == lost {
		t.Error("the other Mac has the attempt of the removed one")
	}

	// A second build waits for a free Mac. The removed one is free.
	second := w.tool(t, dir, nil, "--no-results", "--command", "test -s a")
	second.says(t, "waiting: it waits for a free Mac (place 1 in the queue)")
	write(t, vm, "go", "")
	r.exits(t, 0)
	second.exits(t, 0)
	w.paid(t, r.id(t), other)
	if n := his.begun(t); n != 1 {
		t.Errorf("%d builds began on the removed Mac, want the one from before", n)
	}

	// Its owner adds it again, with the key that it has. Its program still runs.
	id := his.id
	his.pair(t)
	if his.id != id {
		t.Errorf("it is another machine now: %s, and before %s", his.id, id)
	}
	other.switchOff()
	public := w.submit(t, `{"git_url":"https://example.com/app.git","git_ref":"main","build_command":"true"}`)
	private := w.tool(t, dir, nil, "--no-results", "--command", "echo checked again")
	eventually(t, "the build of public code on the Mac that is back", func() bool { return his.begun(t) == 2 })
	eventually(t, "its end", func() bool { return w.build(t, public).Status != "running" && w.build(t, public).Status != "queued" })
	if v := w.build(t, private.id(t)); v.Status != "queued" {
		t.Errorf("the private build on a Mac that nobody has checked since: %+v", v)
	}
	his.trust(t)
	private.exits(t, 0)
}

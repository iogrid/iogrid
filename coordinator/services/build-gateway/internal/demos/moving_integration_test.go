//go:build integration

package demos

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/workloadclient"
)

// runbook returns the statement that begins like this in docs/RUNBOOKS.md, for this Mac.
func runbook(t *testing.T, begins, mac string) string {
	t.Helper()
	text, err := os.ReadFile("../../../../../docs/RUNBOOKS.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range regexp.MustCompile("(?s)```sql\n(.*?)```").FindAllStringSubmatch(string(text), -1) {
		if sql := strings.TrimSpace(block[1]); strings.HasPrefix(sql, begins) && strings.Contains(sql, "<id of the Mac>") {
			return strings.ReplaceAll(sql, "<id of the Mac>", mac)
		}
	}
	t.Fatalf("the runbook has no statement that begins with %q", begins)
	return ""
}

// What an operator does before he updates a Mac, with the very statements of the runbook.
func TestMoving(t *testing.T) {
	e := newEnv(t)
	e.limits.Orders = 9
	begin := func(workspace string) *Started {
		t.Helper()
		_, reference := e.linkBy("maker-"+workspace, workspace)
		d := e.start(reference)
		e.round()
		e.mac(e.order(d.ID), builds.StatusRunning)
		e.running(d)
		return d
	}
	here, elsewhere := begin("ws-1"), begin("ws-2")
	e.sql(`UPDATE build_gateway_builds SET record = record || '{"provider_id": "mac-2"}' WHERE id = $1`, e.order(elsewhere.ID))
	_, reference := e.linkBy("maker-3", "ws-3")
	waits := e.start(reference)
	left := func() int { t.Helper(); return one[int](e, runbook(t, "SELECT count(*)", "mac-1")) }
	if n := left(); n != 1 {
		t.Errorf("%d are open there", n)
	}
	e.sql(runbook(t, "UPDATE build_gateway_demos", "mac-1"))
	e.ended(here, Moving)
	if n := left(); n != 1 {
		t.Errorf("%d: its machine is still there", n)
	}
	for _, d := range []*Started{elsewhere, waits} {
		if st := e.state(d); st.State == Ended {
			t.Errorf("one of another Mac, or of none yet, has ended: %+v", st)
		}
	}
	e.round() // its order is cancelled
	e.macs.SetState(e.order(here.ID), workloadclient.State{Status: string(builds.StatusCancelled)})
	e.mac(e.order(here.ID), builds.StatusCancelled)
	e.round()
	if n := left(); n != 0 {
		t.Errorf("%d machines are left", n)
	}
}

//go:build integration

package phones

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/apk/apktest"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// fill sends apps and makes a phone of each until one is refused. Each file counts as one of 250 MB.
func (e *env) fill(workspace string) (n int, err error) {
	e.t.Helper()
	const each = int64(250 << 20)
	for ; n < 100; n++ {
		if err = e.builds.Room(bg, workspace, each); err != nil {
			return n, err
		}
		sent, err := e.send(workspace, fmt.Sprintf("App-%d.apk", n), string(apktest.Shop.Unsigned()))
		if err != nil {
			return n, err
		}
		e.sql(`UPDATE build_gateway_files SET bytes = $1 WHERE build_id = $2`, each, sent.BuildID)
		e.make(workspace, sent.BuildID, NewPhone{})
	}
	return n, nil
}

// Apps from devices stay as long as their phones and cost nothing. However many there are, everybody still gets
// his orders: the ones who have sent them, and all others.
func TestSent_LeavesRoomForOrders(t *testing.T) {
	e := newEnv(t)
	others := e.android()
	for _, w := range []struct {
		workspace string
		files     int
		then      error
	}{{theirs, 4, builds.ErrTooMuchStored}, {"aaaaaaaa-0000-4000-8000-000000000001", 4, builds.ErrTooMuchStored}, {"aaaaaaaa-0000-4000-8000-000000000002", 0, builds.ErrStoreFull}} {
		if n, err := e.fill(w.workspace); n != w.files || !errors.Is(err, w.then) {
			t.Errorf("%s: %d files, then %v", w.workspace, n, err)
		}
	}
	order, _ := e.picture(e.open(others))
	e.built(builds.PlatformAndroid, ours)
	// There is one place for a phone here.
	if err := e.pod().Pause(bg, ours, others.ID); err != nil {
		t.Fatal(err)
	}
	e.mac(order, builds.StatusCancelled)
	if err := e.demos().Round(bg); err != nil {
		t.Fatal(err)
	}
	p := e.list(theirs)[0]
	d, _, err := e.pod().Open(bg, theirs, p.ID, Choice{})
	if err != nil {
		t.Fatal(err)
	}
	e.picture(d)
}

// Several files that are on their way at the same time do not get past the share together.
func TestSent_ShareCountsWhatIsOnItsWay(t *testing.T) {
	e := newEnv(t)
	app := string(apktest.Shop.Unsigned())
	early, err := e.pod().Permit(bg, ours, "somebody", "Shop.apk", int64(len(app)))
	if err != nil {
		t.Fatal(err)
	}
	e.sql(`INSERT INTO build_gateway_files (key, build_id, place, workspace_id, bytes, touched_at) VALUES ('k', 'k', 'device/k', $1, $2, now())`, ours, int64(1000<<20))
	if _, err := e.pod().Take(bg, early.Permit, early.Path[len(appsPath):], int64(len(app)), strings.NewReader(app)); !errors.Is(err, builds.ErrTooMuchStored) {
		t.Errorf("with a permit from before: %v", err)
	}
	e.sql(`DELETE FROM build_gateway_files`)
	e.nothingIsLeft()
}

// Whose files take up all of his room, he hears that, and not that his app does not start.
func TestOpen_WithoutRoom(t *testing.T) {
	e := newEnv(t)
	p := e.android()
	e.sql(`INSERT INTO build_gateway_files (key, build_id, place, workspace_id, bytes, touched_at) VALUES ('k', 'k', 'a', $1, $2, now())`, ours, int64(2400<<20))
	d := e.open(p)
	e.hold(d, demos.HoldRequest{As: demos.AsViewer, KeySHA256: hashOf(d.ViewerKey)})
	e.round(d)
	if now := e.get(p); now.State != Paused || now.Last == nil || now.Last.Reason != demos.NoRoom {
		t.Errorf("%s %+v", now.State, now.Last)
	}
}

//go:build integration

package phones

import (
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/builds"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/demos"
)

// An open phone keeps its place for as long as it is paid. So nobody has the last one: not a workspace, and not a person
// with several of them. Of three places he has two.
func TestOpen_LeavesAPlaceForOthers(t *testing.T) {
	const third = "aaaaaaaa-0000-4000-8000-000000000003"
	e := newEnv(t)
	e.places = 3
	s := e.pod()
	by := func(workspace, user string) *Phone {
		t.Helper()
		p, err := s.Make(bg, workspace, NewPhone{BuildID: e.built(builds.PlatformAndroid, workspace), User: user})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	opens := func(workspace string, p *Phone, fresh bool) {
		t.Helper()
		if _, is, err := s.Open(bg, workspace, p.ID, Choice{}); err != nil || is != fresh {
			t.Errorf("fresh %v, %v", is, err)
		}
	}
	first, second, last, elsewhere := by(ours, "anna"), by(ours, "anna"), by(ours, "ben"), by(theirs, "anna")
	opens(ours, first, true)
	opens(ours, second, true)
	_, _, err := s.Open(bg, ours, last.ID, Choice{})
	refused(t, "a third of the workspace", err, demos.ErrWorkspace)
	_, _, err = s.Open(bg, theirs, elsewhere.ID, Choice{})
	refused(t, "a third of the person, in another workspace", err, demos.ErrWorkspace)
	opens(ours, first, false) // the way to one that is open is always there
	opens(third, by(third, "carl"), true)
	if err := s.Pause(bg, ours, first.ID); err != nil {
		t.Fatal(err)
	}
	opens(ours, last, true)
}

// With one place he has that one.
func TestOpen_TheOnlyPlace(t *testing.T) {
	e := newEnv(t)
	e.open(e.android())
	_, _, err := e.pod().Open(bg, ours, e.android().ID, Choice{})
	refused(t, "a second one", err, demos.ErrWorkspace)
}

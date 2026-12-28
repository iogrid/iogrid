//go:build integration

package demos

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Whoever deletes the account has links and an open phone in the workspace of somebody else. They end,
// with the visits. The phone itself is of the workspace and stays, and so do the links and phones of others.
func TestEndPerson(t *testing.T) {
	e := newEnv(t)
	hers, reference := e.linkBy("she", "a-team")
	his, his2 := e.linkBy("he", "a-team")
	visit, other := e.start(reference), e.start(his2)
	open := func(workspace, opens string) (string, *Started) {
		t.Helper()
		link := e.ownPhone("he", workspace)
		d, _, err := e.pod().StartOwned(bg, link, Opening{Person: opens, Phone: "phone-of-" + workspace, Key: func(demo string) string { return demo + demo },
			Also: func(pgx.Tx, string) (string, error) { return "", nil }})
		if err != nil {
			t.Fatal(err)
		}
		return link, d
	}
	phone, opened := open("a-team", "she")
	_, theirs := open("another-team", "he")
	for range 2 { // it can be repeated
		if err := e.pod().EndPerson(bg, "she"); err != nil {
			t.Fatal(err)
		}
	}
	for what, c := range map[string]struct {
		d    *Started
		want Reason // "": it goes on
	}{"a visit of her link": {visit, LinkEnded}, "the phone that she has open": {opened, Paused}, "a visit of his link": {other, ""}, "his phone": {theirs, ""}} {
		if got := one[string](e, `SELECT CASE WHEN status = 'ended' THEN reason ELSE '' END FROM build_gateway_demos WHERE id = $1`, c.d.ID); got != string(c.want) {
			t.Errorf("%s has ended: %q, want %q", what, got, c.want)
		}
	}
	for id, want := range map[string]bool{hers.ID: true, his.ID: false, phone: false} {
		if got := one[*time.Time](e, `SELECT ended_at FROM build_gateway_demo_links WHERE id = $1`, id); (got != nil) != want {
			t.Errorf("the link %s has ended: %v, want %t", id, got, want)
		}
	}
	if _, err := e.pod().Start(bg, reference); err == nil {
		t.Error("her link still opens something")
	}
	if err := e.pod().EndPerson(bg, "nobody"); err != nil {
		t.Error(err)
	}
}

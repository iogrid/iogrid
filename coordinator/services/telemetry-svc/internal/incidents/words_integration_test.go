//go:build integration

package incidents

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// What every column that can hold words or an id is for, and what becomes of it when a person leaves.
func TestEveryColumnWithWordsIsThoughtAbout(t *testing.T) {
	p, cleanup := newIncidentsFixture(t)
	defer cleanup()
	erasetest.Words(t, p.Pool, map[string]string{
		"goes: Forget deletes the row": `
			status_subscriptions.email status_subscriptions.id status_subscriptions.services_filter status_subscriptions.verify_token
		`,
		"stays: what an operator writes on the public status page, and how our services did": `
			incident_updates.body incident_updates.id incident_updates.incident_id incident_updates.status incidents.affected_services incidents.body
			incidents.id incidents.impact incidents.status incidents.title uptime_samples.service uptime_samples.state
		`,
	})
	erasetest.Shows(t, p.Pool, keptOf, map[string]string{
		"incidents":        "what an operator writes on the public status page",
		"incident_updates": "the same",
		"uptime_samples":   "how our services did",
	}, "")
}

// Every row of whoever deletes the account goes, also of a subscription that has ended before.
func TestForget(t *testing.T) {
	p, cleanup := newIncidentsFixture(t)
	defer cleanup()
	for _, mail := range []string{"zoe@example.org", "zoe@example.org", "max@example.org"} {
		if _, err := p.UpsertSubscription(t.Context(), SubscribeInput{Email: mail, ServicesFilter: []string{}}); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Pool.Exec(t.Context(), `UPDATE status_subscriptions SET email = 'Zoe@Example.org', unsubscribed_at = now() WHERE email = 'zoe@example.org' AND NOT EXISTS (
			SELECT FROM status_subscriptions WHERE unsubscribed_at IS NOT NULL)`); err != nil {
			t.Fatal(err)
		}
	}
	zoe := kept.Person{ID: uuid.New(), Mails: []string{"ZOE@example.org"}}
	if file := erasetest.Found(t, p.Pool, keptOf, zoe, "max@"); strings.Count(file, "\n") != 2 {
		t.Errorf("the file has both of hers: %s", file)
	}
	for range 2 {
		if err := p.Forget(t.Context(), []string{" ZOE@example.org", "nobody@example.org"}); err != nil {
			t.Fatal(err)
		}
	}
	erasetest.Forgotten(t, p.Pool, nil, "zoe@")
	var left int
	if err := p.Pool.QueryRow(t.Context(), `SELECT count(*) FROM status_subscriptions`).Scan(&left); err != nil || left != 1 {
		t.Errorf("%d are left, %v, want the one of somebody else", left, err)
	}
}

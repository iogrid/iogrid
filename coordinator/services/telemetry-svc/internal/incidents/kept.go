package incidents

import (
	"net/http"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// keptOf is what this service keeps about a person, for the file that they get when they ask to see it.
var keptOf = []kept.Table{
	{Name: "status_subscriptions", What: "That you want mails when something does not work", Whose: `lower(x.email) = ANY(the_mails)`, Without: "verify_token"},
}

// Kept answers POST /internal/v1/people/kept.
func (p *Postgres) Kept() http.HandlerFunc { return kept.Handler(p.Pool, keptOf) }

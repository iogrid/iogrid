package store

import (
	"net/http"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

const ofTheirs = `x.provider_id IN (SELECT id FROM providers WHERE owner_user_id = the_person)`

// keptOf is what this service keeps about the owner of computers, for the file that they get when they ask to see it.
var keptOf = []kept.Table{
	{Name: "providers", What: "Your computers", Whose: `x.owner_user_id = the_person`, Without: "public_key build_trusted_by build_trusted_key computer_mark"},
	{Name: "provider_addresses", What: "Which address your computers had when, of the last month", Whose: ofTheirs, Newest: "since"},
	{Name: "pairing_tokens", What: "When you have connected a computer", Whose: `x.owner_user_id = the_person`, Without: "token", Newest: "issued_at"},
	{Name: "owner_terms", What: "Your answers to our terms for owners", Whose: `x.owner_user_id = the_person`},
	{Name: "scheduling_configs", What: "What you allow on your computers", Whose: ofTheirs},
	{Name: "programs", What: "The ioGrid program on your computers", Whose: ofTheirs},
	{Name: "programs_before", What: "The ioGrid programs that your computers had before they were set up again", Whose: ofTheirs, Without: "public_key"},
	{Name: "build_checks", What: "When you have asked us to check a computer, and our answer", Whose: ofTheirs, Without: "answered_by"},
	{Name: "held_computers", What: "Computers of yours that we have stopped, and why", Whose: `x.public_key IN (SELECT public_key FROM providers WHERE owner_user_id = the_person)`,
		Without: "public_key held_by provider_id", Instead: map[string]string{"reason": `CASE WHEN ` + ofTheirs + ` THEN x.reason END`}},
	{Name: "proofs", What: "What your computers have proven about their protection", Whose: ofTheirs},
	{Name: "ai_computers", What: "How fast your computers answer with AI models", Whose: ofTheirs},
	{Name: "ai_listeners", What: "The AI models on your computers", Whose: ofTheirs},
	{Name: "rooms", What: "Protected rooms for work on your computers", Whose: ofTheirs, Without: "public_key order_id", Newest: "opened_at"},
	{Name: "room_challenges", What: "Our questions to your computers about such a room", Whose: ofTheirs, Without: "sha256", Newest: "made_at"},
	{Name: "earnings_entries", What: "What your computers have earned, as noted there", Whose: ofTheirs, Newest: "occurred_at"},
	{Name: "audit_events", What: "What has happened on your computers", Whose: ofTheirs, Without: "customer_display_name destination_summary metadata", Newest: "occurred_at"},
}

// Kept answers POST /internal/v1/people/kept. It is there only with a database.
func (s *pgStore) Kept() http.HandlerFunc {
	return kept.Handler(s.pool, keptOf,
		"Whose work your computers have done and where it went: that is about other people.",
		"Why we have stopped a computer of yours, if it was in the account of somebody else then: that is about them.",
		"The keys of your computers: whoever has one can speak for the computer.")
}

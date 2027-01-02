package store

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// A connection stands under the person, or under the workspace whose key has opened it.
const (
	theirs         = `x.customer_id = the_person OR x.customer_id = ANY(the_workspaces)`
	ofTheirSession = `x.session_id IN (SELECT id FROM vpn_sessions WHERE customer_id = the_person OR customer_id = ANY(the_workspaces))`
	ofTheirAccount = `x.account_id = the_person::text OR x.account_id = ANY(the_workspaces::text[])`
)

// keptOf is what this service keeps about a person, for the file that they get when they ask to see it.
var keptOf = []kept.Table{
	{Name: "vpn_sessions", What: "Your VPN connections: when, how long, how much, with which key of yours, and the region and the kind of place you chose", Whose: theirs, Newest: "created_at",
		Without: "primary_provider_id current_provider_id client_public_key customer_wg_public_key provider_wg_public_key inner_ip mlkem768_key mlkem768_answer payment_authorization"},
	{Name: "vpn_traffic", What: "How much went through each of them", Whose: ofTheirSession, Without: "provider_id run", Newest: "first_at"},
	{Name: "vpn_months", What: "The paid months of the VPN that your device uses", Whose: theirs, Without: "used"},
	{Name: "vpn_stops", What: "That we have stopped your VPN, why, and until when", Whose: theirs, Without: "id stopped_by ended_by"},
	{Name: "vpn_session_escrow", What: "What was set aside for a connection, from earlier", Whose: ofTheirSession, Without: "nonce"},
	{Name: "vpn_way_devices", What: "Your devices for your own computers", Whose: ofTheirAccount, Without: "public_key secret_hash"},
	{Name: "vpn_way_guests", What: "That a connection goes through somebody's home, as long as it lasts", Whose: ofTheirSession, Without: "public_key secret_hash"},
	{Name: "vpn_way_shared", What: "How long your computer was a place of the VPN for others, in the last days", Whose: ofTheirAccount},
	{Name: "vpn_way_codes", What: "Codes with which you add such a device", Whose: ofTheirAccount, Without: "code_hash"},
}

// Kept answers POST /internal/v1/people/kept.
func Kept(pool *pgxpool.Pool) http.HandlerFunc {
	return kept.Handler(pool, keptOf,
		"What you have visited over the VPN: we do not see it and keep nothing of it.",
		"Which computer has carried you: it belongs to somebody else.",
		"The keys of a connection: your device has made them for that connection alone.")
}

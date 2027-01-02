//go:build integration

package store

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

// What every column that can hold words is for, and what becomes of it when a person leaves.
func TestPostgresEveryColumnWithWordsIsThoughtAbout(t *testing.T) {
	pool, cleanup := newPostgresFixture(t)
	defer cleanup()
	erasetest.Words(t, pool, map[string]string{
		"stays: the id of a person. identity-svc has emptied the account, so it leads to nobody": `
			vpn_months.customer_id vpn_session_escrow.customer_id vpn_sessions.customer_id vpn_stops.customer_id
		`,
		"stays: the number of a row or of a computer, and no person": `
			vpn_provider_inner_ip_alloc.provider_id vpn_providers.id vpn_session_escrow.session_id vpn_sessions.current_provider_id vpn_sessions.id
			vpn_sessions.primary_provider_id
			vpn_traffic.provider_id vpn_traffic.run vpn_traffic.session_id vpn_traffic_hours.provider_id
		`,
		"goes: CleanCandidates deletes the addresses that a computer had offered": `
			ice_candidates.provider_id ice_candidates.session_id
			ice_candidates.candidate_type ice_candidates.connection_address ice_candidates.foundation ice_candidates.related_address ice_candidates.transport
		`,
		"stays: a key that a device made for one connection, and how that went; no name and no address of a home": `
			vpn_sessions.client_public_key vpn_sessions.customer_wg_public_key vpn_sessions.exit_reason vpn_sessions.inner_ip vpn_sessions.payment_authorization
			vpn_sessions.asked_kind vpn_sessions.provider_wg_public_key vpn_sessions.region vpn_sessions.state
		`,
		"goes: the question of a phone for a second key and the answer; TakeSecondKey empties both when the phone has it": `
			vpn_sessions.mlkem768_answer vpn_sessions.mlkem768_key
		`,
		"goes: which device of a signed-in person had a connection; Forget empties it after a month, and Erase at once": `
			vpn_sessions.key_id
		`,
		"stays: a fingerprint of a secret that only the phone knew, so that a paid month counts once": `
			vpn_months.used
		`,
		"goes: what a device on a paid month calls itself, like 'iphone'; MixMonths empties it 31 days after the month": `
			vpn_months.kind
		`,
		"stays for the law of money: a wallet and what was held from it, from before the balance": `
			vpn_payment_nonces.nonce vpn_payment_nonces.wallet_address vpn_session_escrow.nonce vpn_session_escrow.wallet_address
		`,
		"goes: gateway-bff asks for DELETE /internal/v1/vpn/accounts/{account} before the account is emptied, and RemoveAll deletes them": `
			vpn_way_codes.account_id vpn_way_codes.code_hash
			vpn_way_devices.account_id vpn_way_devices.id vpn_way_devices.name vpn_way_devices.public_key vpn_way_devices.secret_hash
			vpn_way_shared.account_id vpn_way_shared.computer_id
		`,
		"goes: what lets a guest into a home; ForgetEveryHour deletes it when the connection is over": `
			vpn_way_guests.public_key vpn_way_guests.secret_hash vpn_way_guests.session_id
		`,
		"stays until the computer has heard that its owner shares no more: its number, and no person": `
			vpn_way_offs.computer_id
		`,
		"stays: how often a place could not be given to somebody, and why; nothing says to whom": `
			vpn_refusals.region vpn_refusals.why vpn_refusal_hours.why
		`,
		"goes: the address of a network that an administrator has stopped, which can be a home, and one of three reasons; ForgetEveryHour deletes it when the stop is over": `
			vpn_network_stops.network vpn_network_stops.why
		`,
		"stays: an administrator wrote it to a number, with no name, and both stand there by their numbers only": `
			vpn_stops.reason vpn_stops.stopped_by vpn_stops.ended_by
		`,
		"stays: a computer that carries others, under its number": `
			vpn_providers.region vpn_providers.status vpn_providers.uplink_address vpn_providers.uplink_kind vpn_providers.wg_public_key
		`,
	})
}

// Whoever asks what is kept about them gets every row of theirs, whether it stands under them or under their workspace.
func TestPostgresTheFileOfAPerson(t *testing.T) {
	pool, cleanup := newPostgresFixture(t)
	defer cleanup()
	erasetest.Shows(t, pool, keptOf, map[string]string{
		"ice_candidates":              "addresses for one connection, which CleanCandidates deletes",
		"vpn_payment_nonces":          "a wallet and a number that counts once, from before the balance",
		"vpn_providers":               "a computer that carries others, under its number; providers-svc names the computers of a person",
		"vpn_provider_inner_ip_alloc": "the same",
		"vpn_traffic_hours":           "how much a computer carried in an hour",
		"vpn_way_offs":                "a computer that must still hear that its owner shares no more, under its number",
		"vpn_refusals":                "how often a place could not be given to somebody; nothing says to whom",
		"vpn_refusal_hours":           "the same by the hour",
		"vpn_network_stops":           "the address of a network with many new numbers; nothing says who was there",
	}, "vpn_sessions.key_id")

	zoe := kept.Person{ID: uuid.New(), Workspaces: []uuid.UUID{uuid.New()}}
	other, mac, admin := uuid.New(), uuid.New(), uuid.New()
	for _, who := range []uuid.UUID{zoe.ID, zoe.Workspaces[0], other} {
		id := uuid.New()
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO vpn_sessions (id, customer_id, region, primary_provider_id, current_provider_id) VALUES ($1, $2, 'eu', $3, $3)`, []any{id, who, mac}},
			{`INSERT INTO vpn_traffic (session_id, provider_id, run, bytes_in, bytes_out) VALUES ($1, $2, $2, 5, 6)`, []any{id, mac}},
			{`INSERT INTO vpn_months VALUES (encode(sha256($1::uuid::text::bytea), 'hex'), $1::uuid, now())`, []any{who}},
			{`INSERT INTO vpn_stops (customer_id, reason, stopped_by) VALUES ($1, 'why', $2)`, []any{who, admin}},
			{`INSERT INTO vpn_session_escrow (session_id, customer_id, wallet_address, escrowed_grid_atomic, max_grid_per_min_atomic, nonce) VALUES ($1, $2, 'w', 1, 1, 'n')`, []any{id, who}},
			{`INSERT INTO vpn_way_devices (id, account_id, name, public_key, secret_hash) VALUES ($1, $2::uuid::text, 'My phone', sha256($2::uuid::text::bytea), '\x00')`, []any{id, who}},
			{`INSERT INTO vpn_way_guests VALUES ($1, sha256($1::uuid::text::bytea), '\x00')`, []any{id}},
			{`INSERT INTO vpn_way_shared VALUES ($1::uuid::text, $2, now(), 60)`, []any{who, uuid.New()}},
			{`INSERT INTO vpn_way_codes VALUES (sha256($1::uuid::text::bytea), $1::uuid::text, now())`, []any{who}},
		} {
			if _, err := pool.Exec(t.Context(), q.sql, q.args...); err != nil {
				t.Fatalf("%s: %v", q.sql, err)
			}
		}
	}
	file := erasetest.Found(t, pool, keptOf, zoe, other.String(), mac.String(), admin.String())
	for _, k := range keptOf {
		if n := strings.Count("\n"+file, "\n"+k.Name+" "); n != 2 {
			t.Errorf("%d rows of %s, want the one of the person and the one of the workspace", n, k.Name)
		}
	}
}

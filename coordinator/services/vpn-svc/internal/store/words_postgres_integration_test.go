//go:build integration

package store

import (
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

// What every column that can hold words is for, and what becomes of it when a person leaves.
func TestPostgresEveryColumnWithWordsIsThoughtAbout(t *testing.T) {
	pool, cleanup := newPostgresFixture(t)
	defer cleanup()
	erasetest.Words(t, pool, map[string]string{
		"stays: the id of a person. identity-svc has emptied the account, so it leads to nobody": `
			vpn_months.customer_id vpn_session_escrow.customer_id vpn_sessions.customer_id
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
			vpn_sessions.provider_wg_public_key vpn_sessions.region vpn_sessions.state
		`,
		"goes: the question of a phone for a second key and the answer; TakeSecondKey empties both when the phone has it": `
			vpn_sessions.mlkem768_answer vpn_sessions.mlkem768_key
		`,
		"stays: a fingerprint of a secret that only the phone knew, so that a paid month counts once": `
			vpn_months.used
		`,
		"stays for the law of money: a wallet and what was held from it, from before the balance": `
			vpn_payment_nonces.nonce vpn_payment_nonces.wallet_address vpn_session_escrow.nonce vpn_session_escrow.wallet_address
		`,
		"goes: gateway-bff asks for DELETE /internal/v1/vpn/accounts/{account} before the account is emptied, and RemoveAll deletes them": `
			vpn_way_codes.account_id vpn_way_codes.code_hash
			vpn_way_devices.account_id vpn_way_devices.id vpn_way_devices.name vpn_way_devices.public_key vpn_way_devices.secret_hash
		`,
		"stays: how often a place could not be given to somebody, and why; nothing says to whom": `
			vpn_refusals.region vpn_refusals.why
		`,
		"stays: a computer that carries others, under its number": `
			vpn_providers.region vpn_providers.status vpn_providers.wg_public_key
		`,
	})
}

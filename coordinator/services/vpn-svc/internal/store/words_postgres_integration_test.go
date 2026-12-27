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
		"goes: CleanCandidates deletes the addresses that a computer had offered": `
			ice_candidates.candidate_type ice_candidates.connection_address ice_candidates.foundation ice_candidates.related_address ice_candidates.transport
		`,
		"stays: a key that a device made for one connection, and how that went; no name and no address of a home": `
			vpn_sessions.client_public_key vpn_sessions.customer_wg_public_key vpn_sessions.exit_reason vpn_sessions.inner_ip vpn_sessions.payment_authorization
			vpn_sessions.provider_wg_public_key vpn_sessions.region vpn_sessions.state
		`,
		"stays for the law of money: a wallet and what was held from it, from before the balance": `
			vpn_payment_nonces.nonce vpn_payment_nonces.wallet_address vpn_session_escrow.nonce vpn_session_escrow.wallet_address
		`,
		"stays: a computer that carries others, under its number": `
			vpn_providers.region vpn_providers.status vpn_providers.wg_public_key
		`,
	})
}

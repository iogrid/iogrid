//go:build integration

package ledger

import (
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

// What every column that can hold words is for, and what becomes of it when a person leaves.
func TestEveryColumnWithWordsIsThoughtAbout(t *testing.T) {
	erasetest.Words(t, fresh(t, wide).pool, map[string]string{
		"goes: Store.CloseAccount empties or deletes it": `
			api_key.label payout_methods.charity_id payout_methods.destination_address payout_methods.kind
		`,
		"goes: CloseOwner deletes the row": `
			payout_wallet_ask.number payout_wallet_ask.wallet payout_wallet_mail.address payout_wallet_mail.subject payout_wallet_mail.text wallet_connect.ask
			wallet_connect.message wallet_connect.signature wallet_connect.wallet
		`,
		"stays: a key that is revoked opens nothing, and only its hash is here": `
			api_key.allowed_categories api_key.geo_target api_key.key_hash api_key.last_four api_key.tier
		`,
		"stays for the law of money: a wallet, and the proof of what went to it or came from it, with no name": `
			credit_money.sender credit_money.transaction grid_build_settlement.customer_wallet grid_build_settlement.provider_wallet
			grid_build_settlement.tx_signature grid_devnet_faucet_log.tx_signature grid_devnet_faucet_log.wallet_address grid_payout_attempt.genesis_hash
			grid_payout_attempt.recipient_wallet grid_payout_attempt.signature grid_payout_attempt.signed_tx grid_settlement.customer_wallet
			grid_settlement.provider_wallet grid_settlement.tx_signature offramp_request.txn_signature offramp_request.wallet_address owner_payout.signature
			owner_payout.wallet payout_attempt.account payout_attempt.genesis payout_attempt.outcome payout_attempt.raw payout_attempt.sender
			payout_attempt.signature payout_attempt.wallet payout_attempt.why payout_known.signature payout_known.what payout_known.who payout_wallet.network
			payout_wallet.number payout_wallet.signature payout_wallet.wallet payout_wallet_message.message payout_wallet_of.wallet ping_money.outside
			ping_money.payer ping_money.token ping_small.token solana_burn.swap_signature solana_burn.tx_signature solana_payout.swap_signature
			solana_payout.tx_signature solana_payout.wallet_address
		`,
		"stays for the law of money: the number of a payment at who took it, where the name is, if there is one": `
			invoice.currency invoice.hosted_invoice_url invoice.status invoice.stripe_invoice_id offramp_request.error_message offramp_request.fiat_amount
			offramp_request.fiat_currency offramp_request.provider_name offramp_request.provider_ref_id offramp_request.redirect_url offramp_request.return_url
			offramp_request.status payout.currency payout.failure_reason payout.status payout.stripe_payout_id payout_account.country_code
			payout_account.default_currency payout_account.status payout_account.stripe_connect_account_id ping_money.buyer ping_money.id ping_money.payment_id
			ping_money.reference ping_small.payment_id subscription.status subscription.stripe_customer_id subscription.stripe_subscription_id subscription.tier
			tax_report.form_type tax_report.pdf_bytes topup.currency topup.pay_at topup.payment_id topup.request topup.status topup.who
		`,
		"stays: an operator wrote it about a payment, with the number of an account and no name": `
			alarm.closed_by alarm.kind alarm.reference alarm.text credit_account.frozen_why credit_entry.who credit_entry.why credit_money.done_by
			credit_money.done_why credit_money.note credit_money.noted_by grid_payout_attempt.note owner_payout_stop.who owner_payout_stop.why
			payout_wallet_undone.why ping_money.done_by ping_money.done_why
		`,
		"stays: a word of ours, out of a list, or the number of an order": `
			credit_account.currency credit_entry.kind credit_entry.reference credit_hold.api_key credit_hold.build_id credit_hold.phone_id credit_hold.reason
			credit_money.state earning.build_id earning.network earning_choice.goes_to grid_build_settlement.last_error grid_payout_attempt.status
			grid_payout_attempt_row.ledger grid_settlement.last_error owner_payout.network owner_payout.return_reason owner_payout_item.build_id payout_look.who
			phone_day.phone_id ping_money.kind ping_money.payer_check ping_money.state ping_money.why price.currency price.item solana_burn.error_message
			solana_burn.status solana_payout.error_message solana_payout.status usage_aggregate_daily.currency usage_aggregate_daily.workload_type
			usage_event.currency usage_event.workload_type
		`,
		"stays: how this service is set up": `
			ping_shop.address ping_shop.wallet solana_reader.mint solana_reader.rpc_fingerprint solana_reader.rpc_host
		`,
	})
}

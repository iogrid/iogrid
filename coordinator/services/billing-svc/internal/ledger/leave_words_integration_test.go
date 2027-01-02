//go:build integration

package ledger

import (
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

// What every column that can hold words is for, and what becomes of it when a person leaves.
func TestEveryColumnWithWordsIsThoughtAbout(t *testing.T) {
	pool := fresh(t, wide).pool
	erasetest.Words(t, pool, map[string]string{
		"goes: Store.CloseAccount empties or deletes it": `
			api_key.label api_key.user_id payout_methods.charity_id payout_methods.destination_address payout_methods.kind
		`,
		"goes: Store.CloseAccount or CloseOwner deletes the row": `
			payout_methods.user_id payout_wallet_ask.owner_user_id wallet_connect.id wallet_connect.owner_user_id
		`,
		"stays: the id of a person in a row that the law of money wants. identity-svc has emptied the account, so the id leads to nobody": `
			ai_hold.ordered_by ai_hold.owner_user_id earning.ordered_by earning.owner_user_id earning_choice.owner_user_id offramp_request.user_id owner_payout.owner_user_id
			owner_payout_stop.owner_user_id payout.user_id payout_account.user_id payout_wallet.owner_user_id payout_wallet_of.owner_user_id
			solana_payout.user_id tax_report.user_id
		`,
		"stays: the number of a workspace, which has no name any more": `
			ai_hold.workspace_id api_key.workspace_id credit_account.workspace_id credit_entry.workspace_id credit_hold.workspace_id credit_money.workspace_id earning.workspace_id
			earning_credit.workspace_id invoice.workspace_id phone_day.workspace_id ping_money.workspace_id subscription.workspace_id topup.workspace_id
			usage_aggregate_daily.workspace_id usage_event.workspace_id wallet_send.workspace_id
		`,
		"stays: the number of a row, of an order or of a computer, and no person": `
			ai_hold.provider_id ai_hold.run_id api_key.id credit_hold.provider_id earning.provider_id earning_credit.payout_id grid_build_settlement.attempt_id grid_build_settlement.build_id
			grid_build_settlement.id grid_build_settlement.provider_id grid_devnet_faucet_log.id grid_payout_attempt.id grid_payout_attempt_row.attempt_id
			grid_payout_attempt_row.row_id grid_settlement.id grid_settlement.provider_id grid_settlement.session_id invoice.id offramp_request.id
			owner_payout.id owner_payout_item.payout_id payout.id payout.payout_account_id payout_account.id payout_attempt.payout_id ping_money.topup_id
			solana_burn.id solana_payout.id subscription.id tax_report.id topup.id usage_aggregate_daily.provider_id usage_event.id usage_event.provider_id
			usage_event.workload_id wallet_send.id wallet_send.payout_id
		`,
		"goes: CloseOwner deletes the row, or the mail that names their wallet": `
			payout_wallet_ask.number payout_wallet_ask.wallet payout_wallet_mail.address payout_wallet_mail.subject payout_wallet_mail.text wallet_connect.ask
			wallet_connect.message wallet_connect.signature wallet_connect.wallet
		`,
		"stays: a key that is revoked opens nothing, and only its hash is here": `
			api_key.allowed_categories api_key.geo_target api_key.key_hash api_key.last_four api_key.scope api_key.tier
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
			ai_hold.api_key ai_hold.build_id credit_account.currency credit_entry.kind credit_entry.reference credit_hold.api_key credit_hold.build_id
			credit_hold.kind credit_hold.phone_id credit_hold.reason
			credit_money.state earning.build_id earning.network earning_choice.goes_to grid_build_settlement.last_error grid_payout_attempt.status
			grid_payout_attempt_row.ledger grid_settlement.last_error owner_payout.network owner_payout.return_reason owner_payout_item.build_id payout_look.who
			phone_day.phone_id ping_money.kind ping_money.payer_check ping_money.state ping_money.why price.currency price.item solana_burn.error_message
			solana_burn.status solana_payout.error_message solana_payout.status usage_aggregate_daily.currency usage_aggregate_daily.workload_type
			usage_event.currency usage_event.workload_type
		`,
		"stays: a fingerprint of a secret that only the phone knew. It says that a month of the VPN was paid and used, and not by whom": `
			vpn_month.claim vpn_month.paid
		`,
		"goes: closeAI deletes the calls of a hold 30 days after its end. Nothing is there of what was asked or answered": `
			ai_call.build_id ai_call.call_id
		`,
		"goes: ForgetConnections deletes the row a month after the last count": `
			vpn_use.connection vpn_use.workspace_id
		`,
		"stays: how this service is set up": `
			ping_shop.address ping_shop.wallet solana_reader.mint solana_reader.rpc_fingerprint solana_reader.rpc_host
		`,
	})
	const byWallet = "a wallet, a transaction or a computer, from before there was a balance: the service says so in words"
	erasetest.Shows(t, pool, store.Kept, map[string]string{
		"solana_burn":              "what ioGrid has taken out of the world",
		"solana_reader":            "how this service is set up",
		"price":                    "our prices",
		"ping_shop":                "our own shop",
		"ping_small":               "payments too small to count, with the number of the payment alone",
		"vpn_month":                "a fingerprint of a secret that only the phone knew: nobody can say whose it is",
		"payout_known":             "transfers out of our own wallets that this service did not make",
		"payout_look":              "how far we have looked for them",
		"alarm":                    "what an operator has to look at, and what was done about it",
		"grid_settlement":          byWallet,
		"grid_build_settlement":    byWallet,
		"grid_payout_attempt":      byWallet,
		"grid_payout_attempt_row":  byWallet,
		"grid_payout_legacy_check": byWallet,
		"grid_devnet_faucet_log":   byWallet,
	}, "credit_hold.api_key ai_hold.api_key ping_money.token tax_report.token_cents") // the number of a key, a kind of token and an amount
}

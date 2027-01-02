package store

import (
	"net/http"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

const (
	ofWorkspace = `x.workspace_id = ANY(the_workspaces)`
	ofPerson    = `x.user_id = the_person`
	ofOwner     = `x.owner_user_id = the_person`
	ofWallet    = `x.wallet_id IN (SELECT id FROM payout_wallet WHERE owner_user_id = the_person)`
	ofPayout    = `x.payout_id IN (SELECT id FROM owner_payout WHERE owner_user_id = the_person)`
)

// Kept is what this service keeps about a person, for the file that they get when they ask to see it. Who of ioGrid has
// changed a balance or looked after a payment is somebody else, and so is what they noted for themselves: the handler
// below says so in words. Why a balance was changed is about the person and stays, in credit_entry.why; done_why says the
// same once more.
var Kept = []kept.Table{
	{Name: "credit_account", What: "Your balance", Whose: ofWorkspace},
	{Name: "credit_entry", What: "Every change of your balance", Whose: ofWorkspace, Without: "who", Newest: "id"},
	{Name: "credit_hold", What: "What was set aside for an order, and what it cost", Whose: ofWorkspace, Without: "provider_id", Newest: "created_at"},
	{Name: "topup", What: "When you have added to your balance", Whose: ofWorkspace, Instead: kept.OnlyTheirs("who"), Newest: "created_at"},
	{Name: "credit_money", What: "Money that came for your balance", Whose: ofWorkspace, Without: "note noted_by done_by done_why", Newest: "number"},
	{Name: "ping_money", What: "Payments for your balance", Whose: ofWorkspace, Without: "done_by done_why", Newest: "number"},
	{Name: "phone_day", What: "The days of your phones that are paid", Whose: ofWorkspace, Newest: "begins_at"},
	{Name: "ai_hold", What: "Your orders to AI models", Whose: ofWorkspace, Without: "provider_id owner_user_id ordered_by", Newest: "last_call_at"},
	{Name: "ai_call", What: "The calls of these orders, without what was asked or answered",
		Whose: `x.build_id IN (SELECT build_id FROM ai_hold WHERE workspace_id = ANY(the_workspaces))`, Newest: "began_at"},
	{Name: "wallet_send", What: "What you have sent from your balance to your wallet", Whose: ofWorkspace},
	{Name: "earning_credit", What: "Earnings that went to your balance", Whose: ofWorkspace},
	{Name: "api_key", What: "Your keys, without the keys themselves", Whose: ofWorkspace + ` OR ` + ofPerson, Without: "key_hash",
		Instead: kept.OnlyTheirs("user_id")},
	{Name: "subscription", What: "Your subscriptions", Whose: ofWorkspace},
	{Name: "invoice", What: "Your invoices", Whose: ofWorkspace, Newest: "period_start"},
	{Name: "usage_event", What: "What you have used", Whose: ofWorkspace, Without: "provider_id", Newest: "recorded_at"},
	{Name: "vpn_use", What: "How much your connections of the VPN have used in the last month", Whose: ofWorkspace, Newest: "day"},
	{Name: "usage_aggregate_daily", What: "What you have used, by day", Whose: ofWorkspace, Without: "provider_id", Newest: "day"},

	{Name: "earning", What: "What your computers have earned", Whose: ofOwner, Without: "workspace_id ordered_by", Newest: "closed_at"},
	{Name: "earning_choice", What: "Where you want your earnings to go", Whose: ofOwner},
	{Name: "owner_payout", What: "What we have paid out to you", Whose: ofOwner, Newest: "created_at"},
	{Name: "owner_payout_item", What: "What each payout was for", Whose: ofPayout},
	{Name: "owner_payout_stop", What: "When we have stopped your payouts, and why", Whose: ofOwner, Without: "who"},
	{Name: "payout_attempt", What: "How we have sent your payouts", Whose: ofPayout, Without: "raw", Newest: "id"},
	{Name: "payout_wallet", What: "The wallets that you have named for payouts", Whose: ofOwner},
	{Name: "payout_wallet_of", What: "The wallets that are yours", Whose: ofOwner},
	{Name: "payout_wallet_ask", What: "A wallet that you have not confirmed yet", Whose: ofOwner},
	{Name: "payout_wallet_undone", What: "Wallets that you have changed again", Whose: ofWallet},
	{Name: "payout_wallet_ended", What: "Wallets that you have disconnected", Whose: ofWallet},
	{Name: "payout_wallet_message", What: "What you have signed with a wallet", Whose: ofWallet},
	{Name: "payout_wallet_mail", What: "Mails about your wallet that are on their way", Whose: `lower(x.address) = ANY(the_mails)`},
	{Name: "wallet_connect", What: "A wallet that you are connecting", Whose: ofOwner, Without: "id ask"},
	{Name: "payout_methods", What: "How you wanted to be paid, from earlier", Whose: ofPerson},
	{Name: "payout_account", What: "Your account for payouts in money", Whose: ofPerson},
	{Name: "payout", What: "Payouts in money", Whose: ofPerson},
	{Name: "solana_payout", What: "Payouts to a wallet, from earlier", Whose: ofPerson},
	{Name: "offramp_request", What: "When you wanted to change tokens into money", Whose: ofPerson},
	{Name: "tax_report", What: "Your tax reports, without the document", Whose: ofPerson, Without: "pdf_bytes"},
}

// Kept answers POST /internal/v1/people/kept.
func (s *Store) Kept() http.HandlerFunc {
	return kept.Handler(s.pool, Kept,
		"The document of a tax report: ask us for it, and we send it.",
		"Payments between wallets from before there was a balance: they have the number of a wallet and nobody's name.",
		"What the company that took a payment knows about you: ask it there.",
		"Who else of your workspace has ordered or made something: the file says when and what, not who.",
		"Which person of ioGrid has changed your balance or looked after a payment, and what they noted about it for themselves: the file says when and what, not who.")
}

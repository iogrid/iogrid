package store

import "github.com/iogrid/iogrid/coordinator/shared/kept"

const (
	ownRow   = `x.user_id = the_person`
	toThem   = `lower(x.address) = ANY(the_mails)`
	theyTold = `lower(x.mail) = ANY(the_mails)`
	ownWork  = `SELECT id FROM workspaces WHERE owner_user_id = the_person`

	// lookedAt is an act without the ids that gateway-bff has put behind "customer=" and "machine=", but for their own.
	// It leaves out their own computers too: this service does not know whose a computer is.
	lookedAt = `regexp_replace(x.act, '(customer|machine)=(?!(' || array_to_string(the_workspaces || the_person, '|') || '))\S+', '\1=(not shown)', 'g')`
)

// Kept is what this service keeps about a person, for the file that they get when they ask to see it.
var Kept = []kept.Table{
	{Name: "users", What: "Your account", Whose: `x.id = the_person`, Without: "apple_sub_hash"},
	{Name: "identifiers", What: "The ways you sign in", Whose: ownRow},
	{Name: "removed_sign_ins", What: "Ways to sign in that you have removed", Whose: ownRow},
	{Name: "sessions", What: "Where and when you have signed in", Whose: ownRow, Without: "refresh_token_hash previous_refresh_hash other_refresh_hash", Newest: "created_at"},
	{Name: "magic_link_tokens", What: "Links to sign in that we have sent you", Whose: ownRow + ` OR x.user_id IS NULL AND lower(x.email::text) = ANY(the_mails)`,
		Without: "token_hash", Newest: "created_at"},
	{Name: "sign_in_codes", What: "Codes to sign in that you have asked for", Whose: toThem + ` OR lower(x.mailbox) = ANY(the_mails)`,
		Without: "browser code_hash", Newest: "asked_at"},
	{Name: "merge_audit", What: "Accounts that were put together as one", Whose: `x.primary_user_id = the_person OR x.merged_user_id = the_person`},
	{Name: "customer_wallet_bindings", What: "Your wallet", Whose: ownRow},
	{Name: "invited_addresses", What: "Your address on the list of the invited", Whose: toThem},
	{Name: "wishes", What: "What you have asked us for", Whose: toThem},
	{Name: "mails", What: "Mails to you about your computers and your account, without their text", Whose: ownRow + ` OR x.user_id IS NULL AND ` + toThem, Newest: "made_at"},
	{Name: "workspaces", What: "Your workspaces", Whose: `x.owner_user_id = the_person`},
	{Name: "workspace_members", What: "The workspaces that you are in", Whose: ownRow},
	{Name: "workspace_invites", What: "Whom you have invited into a workspace", Whose: `x.invited_by = the_person`, Newest: "created_at"},
	{Name: "workspace_invites", What: "Workspaces that somebody has invited you into", Whose: `x.invited_by <> the_person AND lower(x.invitee_email::text) = ANY(the_mails)`,
		Without: "invited_by", Newest: "created_at"},
	{Name: "asked_in", What: "When you have invited somebody", Whose: `x.owner_user_id = the_person`, Newest: "asked_at"},
	{Name: "key_makers", What: "The keys that you have made", Whose: ownRow},
	{Name: "leavings", What: "Your wish that we delete the account", Whose: ownRow},
	{Name: "data_requests", What: "What you have asked us about your data", Whose: ownRow},
	{Name: "data_request_steps", What: "What we have done about it", Whose: `x.request_id IN (SELECT id FROM data_requests WHERE user_id = the_person)`, Without: "by"},
	{Name: "misuse_reports", What: "What you have told us about misuse of ioGrid", Whose: theyTold},
	{Name: "misuse_steps", What: "What came of it", Without: "by",
		Whose: `x.what IN ('came', 'answered', 'nothing') AND x.report_id IN (SELECT x.id FROM misuse_reports x WHERE ` + theyTold + `)`},
	{Name: "misuse_steps", What: "That we have stopped your balance or your VPN after somebody had told us of misuse", Whose: `x.workspace_id = ANY(the_workspaces || the_person)`, Without: "by report_id"},
	{Name: "admin_acts", What: "When somebody of ioGrid has looked at your account or changed something there", Whose: `
		EXISTS (SELECT 1 FROM unnest(the_workspaces || the_person) his WHERE strpos(x.act, his::text) > 0 OR strpos(x.said::text, his::text) > 0)`,
		Without: "by", Newest: "id", Instead: map[string]string{"act": lookedAt}},
}

// NotShown is what this service has about a person and does not show, and why.
var NotShown = []string{
	"The codes, links and marks of your browser that let you sign in: we keep only their fingerprints, and those say nothing about you.",
	"Which person of ioGrid has looked at your account: the file says when and what, not who.",
	"Which other customer or computer they looked at together with you: the file says \"(not shown)\" there.",
	"Who has told us about misuse, when that is not you, and what they have told us: that is about them.",
}

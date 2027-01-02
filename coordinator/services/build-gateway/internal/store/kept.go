package store

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

const (
	inTheirs = `x.workspace_id = ANY(the_workspaces::text[])`
	ofMaker  = `x.maker_id = ANY(the_workspaces::text[])`
	byThem   = ` = the_person::text`
	links    = `SELECT id FROM build_gateway_demo_links WHERE workspace_id = ANY(the_workspaces::text[]) OR made_by = the_person::text`
	demos    = `SELECT id FROM build_gateway_demos WHERE workspace_id = ANY(the_workspaces::text[]) OR person = the_person::text`
	programs = `SELECT id FROM programs WHERE workspace_id = ANY(the_workspaces::text[]) OR user_id = the_person::text`
)

// Kept is what this service and program-gateway, which has the same database, keep about a person, for the file that
// they get when they ask to see it. A table that only one of the two makes may not be there.
var Kept = []kept.Table{
	{Name: "build_gateway_builds", What: "Your builds", Whose: inTheirs + ` OR x.record->>'submitted_by_user_id'` + byThem, Newest: "submitted_at",
		Instead: kept.OnlyTheirs("record.submitted_by_user_id"),
		Without: "record.env_vars record.webhook record.provider_id record.provider_attempt_id job.source_key job.nonce job.statement job.measured job.artifacts job.artifacts_on_failure"},
	{Name: "build_gateway_files", What: "The files of your builds that we still have, without the files themselves", Whose: inTheirs, Without: "key place", Newest: "touched_at"},
	{Name: "build_gateway_orders", What: "Which of your orders is which build", Whose: inTheirs, Without: "key fingerprint", Newest: "ordered_at"},
	{Name: "build_gateway_makers", What: "The mark that phones know you by as the maker of an app", Whose: inTheirs},
	{Name: "build_gateway_install_files", What: "Your apps, ready for a phone", Whose: inTheirs, Newest: "made_at",
		Without: "provider_id attempt_id statement sha256 result_sha256"},
	{Name: "build_gateway_install_links", What: "Links with which somebody could install your app", Whose: ofMaker, Without: "reference_hash", Newest: "created_at"},
	{Name: "build_gateway_installations", What: "How often your app was installed over such a link", Whose: ofMaker, Without: "key_hash", Newest: "created_at"},
	{Name: "build_gateway_app_certificates", What: "What your apps for Android are signed with", Whose: inTheirs},
	{Name: "build_gateway_demo_links", What: "Links with which somebody could try your app in the browser", Without: "reference_sha256", Newest: "created_at",
		Whose: inTheirs + ` OR x.made_by` + byThem, Instead: kept.OnlyTheirs("made_by")},
	{Name: "build_gateway_demo_link_apps", What: "The apps behind them", Whose: `x.link_id IN (` + links + `)`, Newest: "added_at"},
	{Name: "build_gateway_demos", What: "Phones in the browser, yours and those of the visitors of your links", Whose: inTheirs + ` OR x.person` + byThem, Newest: "created_at",
		Without: "viewer_key_sha256 device_key_sha256 again_key_sha256 data_key_sha256 data_url relay", Instead: kept.OnlyTheirs("person", "tell")},
	{Name: "build_gateway_demo_gaps", What: "When such a phone could not be used", Whose: `x.demo_id IN (` + demos + `)`, Newest: "lost_at"},
	{Name: "build_gateway_phones", What: "Your phones", Whose: inTheirs, Without: "data_key"},
	{Name: "build_gateway_phone_openings", What: "When you have opened them", Newest: "number", Without: "key_sha256 last_sha256",
		Whose: `x.phone_id IN (SELECT id FROM build_gateway_phones WHERE workspace_id = ANY(the_workspaces::text[]))`},
	{Name: "build_gateway_phone_files", What: "The saved data of your phones, without the data itself", Whose: inTheirs, Without: "place sha256"},
	{Name: "build_gateway_asks", What: "Programs that you have let into your account", Whose: inTheirs + ` OR x.user_id` + byThem, Without: "code_hash user_code",
		Instead: kept.OnlyTheirs("user_id")},
	{Name: "build_gateway_apple_keys", What: "Your key for App Store Connect, without the key itself", Whose: inTheirs + ` OR x.user_id` + byThem, Without: "sealed",
		Instead: kept.OnlyTheirs("user_id")},
	{Name: "build_gateway_testflight", What: "Your apps that we have sent to TestFlight", Whose: inTheirs + ` OR x.user_id` + byThem, Newest: "started_at",
		Without: "sha256 md5 apple_upload apple_file parts_done silent_since tries refusals next_at lease busy_until", Instead: kept.OnlyTheirs("user_id")},
	{Name: "build_gateway_closed_workspaces", What: "Your workspaces that are closed", Whose: inTheirs},
	{Name: "programs", What: "Programs that you have started", Whose: inTheirs + ` OR x.user_id` + byThem, Without: "sealed order_key order_print", Newest: "created_at",
		Instead: kept.OnlyTheirs("user_id")},
	{Name: "program_runs", What: "Where and when they ran, and what ran on your own computers", Whose: `x.program_id IN (` + programs + `) OR x.owner_id` + byThem,
		Without: "provider_id workload_id owner_id program_id reason refused", Newest: "created_at"},
	{Name: "build_gateway_direct_passes", What: "The ways that your programs had straight to a computer, and how much was used there", Whose: inTheirs + ` OR x.ordered_by` + byThem,
		Without: "run_id provider_id owner_id signs", Newest: "issued_at", Instead: kept.OnlyTheirs("ordered_by")},
	{Name: "vpn_devices", What: "Your devices that go out through a computer of your own", Whose: `x.owner_id` + byThem, Without: "pass_hash"},
	{Name: "vpn_amounts", What: "How much went through on a day", Whose: `x.owner_id` + byThem},
}

// NotKept are the tables that are not in it, and why.
var NotKept = map[string]string{
	"build_gateway_secrets":           "the secrets of a customer, sealed: the service says so in words",
	"build_gateway_logs":              "the text of a build: the service says where the person finds it",
	"build_gateway_install_addresses": "only hashes, each for some minutes",
	"program_logs":                    "the text of a program: as with a build",
	"program_lines":                   "the number of a computer and a hash; providers-svc names the computers of a person",
	"sign_in_help_phones":             "only hashes, and nobody can say whose they are",
	"sign_in_help_seats":              "only hashes, each for 30 days, and nobody can say whose they are",
	"sign_in_help_locked_seats":       "only hashes, and nobody can say whose they are",
	"ai_hours":                        "how many calls for AI an hour had: sums of everybody, with nobody in them",
}

// KeptBy answers POST /internal/v1/people/kept.
func KeptBy(pool *pgxpool.Pool) http.HandlerFunc {
	return kept.Handler(pool, Kept,
		"The text, the files and the results of your builds and programs: you find them on the page of each build, as long as we have them.",
		"The data on your phones: it is encrypted, and only your phone opens it.",
		"Who else of your workspace has ordered or made something: the file says when and what, not who.",
		"Secrets and settings that you have given to a build or a program, and your Apple key: we keep them encrypted and show them to nobody.")
}

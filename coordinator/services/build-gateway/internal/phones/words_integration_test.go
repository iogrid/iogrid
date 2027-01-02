//go:build integration

package phones

import (
	"errors"
	"testing"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/device"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/direct"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/line"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/programs"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/signinhelp"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/store"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/testflight"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/vpn"
	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

// What every column that can hold words is for, and what becomes of it when a person leaves: of all tables
// that build-gateway and program-gateway have in their database.
func TestEveryColumnWithWordsIsThoughtAbout(t *testing.T) {
	pool := newEnv(t).pool
	if err := errors.Join(programs.NewTables(pool).EnsureAll(t.Context()), line.NewStore(pool).EnsureSchema(t.Context()), device.NewTables(pool).EnsureSchema(t.Context()),
		vpn.NewTable(pool).EnsureSchema(t.Context()), signinhelp.NewStore(pool).EnsureSchema(t.Context()), ai.NewTally(pool).EnsureSchema(t.Context()),
		testflight.NewTables(pool).EnsureSchema(t.Context()), direct.NewTable(pool).EnsureSchema(t.Context())); err != nil {
		t.Fatal(err)
	}
	erasetest.Shows(t, pool, store.Kept, store.NotKept,
		// The fingerprint of a certificate that is in every copy of an app, whether a key has made a phone, the name of a key, and what
		// Apple calls one. And how much of a pass the customer's program has signed for, a number.
		"build_gateway_app_certificates.sha256 build_gateway_phones.with_key programs.key_name build_gateway_apple_keys.key_id build_gateway_testflight.key_id "+
			"build_gateway_direct_passes.key_name build_gateway_direct_passes.signed")
	erasetest.Words(t, pool, map[string]string{
		"goes: a round deletes the row of a closed workspace, or the row that it hangs on": `
			build_gateway_app_certificates.app build_gateway_app_certificates.sha256 build_gateway_app_certificates.workspace_id build_gateway_demo_gaps.demo_id
			build_gateway_demo_link_apps.app build_gateway_demo_link_apps.app_id build_gateway_demo_link_apps.artifact build_gateway_demo_link_apps.build_id
			build_gateway_demo_link_apps.id build_gateway_demo_link_apps.link_id build_gateway_demo_link_apps.why build_gateway_demo_links.app build_gateway_demo_links.artifact
			build_gateway_demo_links.build_id build_gateway_demo_links.ended_why build_gateway_demo_links.id
			build_gateway_demo_links.made_with build_gateway_demo_links.platform build_gateway_demo_links.reference_sha256 build_gateway_demo_links.size build_gateway_demo_links.workspace_id
			build_gateway_demos.again_key_sha256 build_gateway_demos.apps build_gateway_demos.could_run build_gateway_demos.data_key_sha256 build_gateway_demos.data_url
			build_gateway_demos.device_key_sha256 build_gateway_demos.ends_why build_gateway_demos.id build_gateway_demos.link_id build_gateway_demos.order_id
			build_gateway_demos.phone_id build_gateway_demos.reason build_gateway_demos.relay build_gateway_demos.size build_gateway_demos.status
			build_gateway_demos.viewer_key_sha256 build_gateway_demos.workspace_id build_gateway_files.build_id build_gateway_files.key build_gateway_files.place
			build_gateway_files.workspace_id build_gateway_install_addresses.address_hash build_gateway_install_addresses.reference_hash
			build_gateway_install_files.attempt_id build_gateway_install_files.build_id build_gateway_install_files.bundle_id build_gateway_install_files.facts
			build_gateway_install_files.id build_gateway_install_files.provider_id build_gateway_install_files.refusal_code
			build_gateway_install_files.refusal_detail build_gateway_install_files.result build_gateway_install_files.result_sha256
			build_gateway_install_files.rights build_gateway_install_files.sha256 build_gateway_install_files.state build_gateway_install_files.statement
			build_gateway_install_files.workspace_id build_gateway_install_links.build_id build_gateway_install_links.end_reason
			build_gateway_install_links.file_id build_gateway_install_links.id build_gateway_install_links.kind build_gateway_install_links.maker_id
			build_gateway_install_links.reference_hash build_gateway_installations.bundle_id build_gateway_installations.end_reason
			build_gateway_installations.file_id build_gateway_installations.key_hash build_gateway_installations.kind build_gateway_installations.link_id
			build_gateway_installations.maker_id build_gateway_logs.build_id build_gateway_logs.stream build_gateway_logs.text build_gateway_makers.mark
			build_gateway_makers.workspace_id build_gateway_orders.build_id build_gateway_orders.fingerprint build_gateway_orders.key
			build_gateway_orders.workspace_id build_gateway_phone_files.phone_id build_gateway_phone_files.place build_gateway_phone_files.platform_version
			build_gateway_phone_files.recipe build_gateway_phone_files.sha256 build_gateway_phone_files.workspace_id build_gateway_phone_openings.demo_id
			build_gateway_phone_openings.key_sha256 build_gateway_phone_openings.last_sha256 build_gateway_phone_openings.phone_id
			build_gateway_phone_openings.why build_gateway_phones.app build_gateway_phones.build_id build_gateway_phones.data_key build_gateway_phones.demo_id
			build_gateway_phones.id build_gateway_phones.link_id build_gateway_phones.name build_gateway_phones.platform build_gateway_phones.size build_gateway_phones.workspace_id
			build_gateway_secrets.build_id build_gateway_secrets.sealed
		`,
		"goes: programs.EndWorkspace deletes the program with its runs and logs, once each run is over and its hold is closed": `
			program_logs.run_id program_logs.sealed program_logs.text program_runs.hold program_runs.id program_runs.program_id program_runs.provider_id
			program_runs.reason program_runs.refused program_runs.state program_runs.workload_id programs.id programs.order_key
			programs.order_print programs.reason programs.sealed programs.spec programs.state programs.stop_why programs.workspace_id
		`,
		"goes with its workspace, or 30 days after it has ended. In the workspace of somebody else it is until then the id of a person who is gone, and leads to nobody": `
			program_runs.owner_id programs.key_name programs.user_id
		`,
		"goes with its workspace, with the person who has answered, or an hour after its time is over": `
			build_gateway_asks.client build_gateway_asks.code_hash build_gateway_asks.name build_gateway_asks.scope build_gateway_asks.state
			build_gateway_asks.user_code build_gateway_asks.user_id build_gateway_asks.workspace_id
		`,
		"goes: testflight.EndWorkspace deletes the row of a closed workspace, and testflight.EndPerson the key that the person gave and the name of who sent an app": `
			build_gateway_apple_keys.key_id build_gateway_apple_keys.kind build_gateway_apple_keys.sealed build_gateway_apple_keys.user_id build_gateway_apple_keys.workspace_id
			build_gateway_testflight.apple_file build_gateway_testflight.apple_says build_gateway_testflight.apple_upload build_gateway_testflight.build_id
			build_gateway_testflight.build_number build_gateway_testflight.bundle_id build_gateway_testflight.file build_gateway_testflight.key_id build_gateway_testflight.lease
			build_gateway_testflight.md5 build_gateway_testflight.reason build_gateway_testflight.sha256 build_gateway_testflight.state build_gateway_testflight.user_id
			build_gateway_testflight.version build_gateway_testflight.workspace_id
		`,
		"goes: direct.EndWorkspace and direct.EndPerson delete the row as soon as what was used is charged, also when the person is the owner of the computer. Else it goes after 30 days": `
			build_gateway_direct_passes.jti build_gateway_direct_passes.key_name build_gateway_direct_passes.kind build_gateway_direct_passes.ordered_by
			build_gateway_direct_passes.owner_id build_gateway_direct_passes.provider_id build_gateway_direct_passes.run_id build_gateway_direct_passes.signs
			build_gateway_direct_passes.workspace_id
		`,
		"stays: the number of a computer, and the hash of a key that opens nothing for one that was given back": `
			program_lines.key_hash program_lines.provider_id
		`,
		"goes with its workspace, or 90 days after it has ended. In the workspace of somebody else it is until then the id of a person who is gone, and leads to nobody": `
			build_gateway_demo_links.made_by build_gateway_demos.person build_gateway_demos.tell
		`,
		"goes: vpn.EndAll deletes the devices of the person, and what they have used": `
			vpn_amounts.device_id vpn_amounts.id vpn_amounts.owner_id vpn_devices.computer_name vpn_devices.id vpn_devices.name vpn_devices.owner_id
			vpn_devices.pass_hash vpn_devices.provider_id
		`,
		"stays: only hashes, and nobody can say whose they are": `
			sign_in_help_locked_seats.seat_hash sign_in_help_phones.phone_hash sign_in_help_phones.place_hash sign_in_help_phones.ticket_hash
		`,
		"goes: signinhelp.Keep deletes the row after 30 days, whoever it is. Only hashes until then, and nobody can say whose they are": `
			sign_in_help_seats.phone_hash sign_in_help_seats.seat_hash
		`,
		"goes: Build.forget empties what the customer wrote; the times, the computer, the payment and the id of whoever ordered it stay, which leads to nobody": `
			build_gateway_builds.record
		`,
		"stays: a number without a name, or a word of ours": `
			ai_hours.kind ai_hours.what
			build_gateway_builds.credit build_gateway_builds.id build_gateway_builds.job build_gateway_builds.status build_gateway_builds.workspace_id
			build_gateway_closed_workspaces.workspace_id
		`,
	})
}

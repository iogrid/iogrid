//go:build integration

package store

import (
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/erasetest"
)

// What every column that can hold words is for, and what becomes of it when a person leaves.
func TestPostgres_EveryColumnWithWordsIsThoughtAbout(t *testing.T) {
	pool, cleanup := newPostgresPool(t)
	defer cleanup()
	wipeAndMigrate(t, pool)
	erasetest.Words(t, pool, map[string]string{
		"goes: CloseWorkspace leaves only what stays names": `
			workload_assignments.rejection_reason workloads.android_build_spec workloads.bandwidth_spec workloads.docker_spec workloads.gpu_spec
			workloads.ios_build_spec workloads.labels workloads.program_spec workloads.result
		`,
		"stays: a word of ours, out of a list, or a number without a name": `
			workload_assignments.id workload_assignments.image workload_assignments.latest_status workload_assignments.provider_id workload_assignments.stage
			workloads.priority workloads.status workload_assignments.workload_id workloads.id workloads.type workloads.workspace_id
		`,
		"stays: the id of whoever ordered it. EndPerson cancels what is not over, and then the id leads to nobody": `
			workloads.submitted_by_user_id
		`,
		"stays: what a computer can do, under its number": `
			build_macs.cannot_build build_macs.cannot_fetch build_macs.cannot_start build_macs.images build_macs.off_platforms build_macs.owner_user_id
			build_macs.platforms build_macs.processor build_macs.program_ai build_macs.provider_id
		`,
		"goes: ForgetPlace, when its owner takes the computer out or leaves": `
			build_macs.address build_macs.country computer_hours.provider_id
		`,
	})
}

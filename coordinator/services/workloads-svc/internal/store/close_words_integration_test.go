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
	erasetest.Shows(t, pool, keptOf, nil, "")

	// Whoever asks gets every order of theirs, without what may open something and without where a connection went.
	zoe, other := kept.Person{ID: uuid.New(), Workspaces: []uuid.UUID{uuid.New()}}, uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO workloads (id, workspace_id, submitted_by_user_id, type, status, docker_spec, bandwidth_spec, ios_build_spec) VALUES
			($1, $1::uuid::text, $2::uuid::text, 'docker', 'succeeded', '{"Image":"hers","Env":{"A":"a-value-of-hers"}}', '{"TargetURL":"https://somewhere.example"}', '{"Scheme":"HerApp","UploadURL":"https://door.example"}')`,
			[]any{zoe.Workspaces[0], other}},
		{`INSERT INTO workloads (id, workspace_id, type, status) VALUES ($1, $1::uuid::text, 'docker', 'succeeded')`, []any{other}},
		{`INSERT INTO workload_assignments (id, workload_id, provider_id) VALUES ($1, $1, 'computer-of-another'), ($2, $2, 'computer-of-another')`, []any{zoe.Workspaces[0], other}},
		{`INSERT INTO build_macs (provider_id, owner_user_id) VALUES ('hers', $1::uuid::text), ('computer-of-another', $2::uuid::text)`, []any{zoe.ID, other}},
		{`INSERT INTO computer_hours VALUES ('hers', now()), ('computer-of-another', now())`, nil},
	} {
		if _, err := pool.Exec(t.Context(), q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}
	file := erasetest.Found(t, pool, keptOf, zoe, "a-value-of-hers", "somewhere.example", "door.example", "computer-of-another", other.String())
	if _, err := pool.Exec(t.Context(), `UPDATE workloads SET submitted_by_user_id = $1::uuid::text WHERE id = $2`, zoe.ID, zoe.Workspaces[0]); err != nil {
		t.Fatal(err)
	}
	if own := erasetest.Found(t, pool, keptOf, zoe); !strings.Contains(own, `"submitted_by_user_id": "`+zoe.ID.String()) {
		t.Errorf("it does not say that she has ordered it herself: %s", own)
	}
	for _, mark := range []string{`"Image": "hers"`, "HerApp"} {
		if !strings.Contains(file, mark) {
			t.Errorf("%s is not in the file: %s", mark, file)
		}
	}
}

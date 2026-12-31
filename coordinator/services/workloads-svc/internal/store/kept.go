package store

import (
	"net/http"
	"strings"

	"github.com/iogrid/iogrid/coordinator/shared/kept"
)

const ofTheirOrders = `x.workspace_id = ANY(the_workspaces::text[]) OR x.submitted_by_user_id = the_person::text`

// shut are the fields of an order that may open something: where its source lies for a while and where
// its files go, and the values that the customer has set.
var shut = strings.Join([]string{
	"docker_spec.Command", "docker_spec.Env", "gpu_spec.Command", "gpu_spec.Env", "bandwidth_spec.TargetURL",
	"ios_build_spec.SourceTarballS3Key", "ios_build_spec.UploadURL", "ios_build_spec.ArtifactBucket", "ios_build_spec.ArtifactPrefix",
	"result.LogsS3Key", "result.ArtifactS3Keys", "result.Measured",
}, " ")

// keptOf is what this service keeps about a person, for the file that they get when they ask to see it.
var keptOf = []kept.Table{
	{Name: "workloads", What: "Your orders: builds, phones, programs and connections of the proxy", Whose: ofTheirOrders, Without: shut, Newest: "submitted_at",
		Instead: kept.OnlyTheirs("submitted_by_user_id")},
	{Name: "workload_assignments", What: "How each of them was tried", Whose: `x.workload_id IN (SELECT id FROM workloads WHERE workspace_id = ANY(the_workspaces::text[])
		OR submitted_by_user_id = the_person::text)`, Without: "provider_id", Newest: "created_at"},
	{Name: "build_macs", What: "What your computers can do", Whose: `x.owner_user_id = the_person::text`},
	{Name: "computer_hours", What: "In which hours your computers were there", Newest: "hour",
		Whose: `x.provider_id IN (SELECT provider_id FROM build_macs WHERE owner_user_id = the_person::text)`},
}

// Kept answers POST /internal/v1/people/kept. It is there only with a database.
func (p *pgStore) Kept() http.HandlerFunc {
	return kept.Handler(p.pool, keptOf,
		"Where a connection of the proxy went: nobody of ioGrid looks at that, also not for this file.",
		"The values that you have given to an order, for they may be secret. You know them, and we show them to nobody.",
		"Who else of your workspace has ordered or made something: the file says when and what, not who.",
		"Which computer has done your work: it belongs to somebody else.")
}

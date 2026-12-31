package roller

// Workload is one object of the cluster that runs an image of ours.
type Workload struct {
	Kind       string   // Deployment or CronJob
	Name       string   // of the object
	Image      string   // harbor.openova.io/iogrid/<Image>
	File       string   // under infra/k8s/base; CI writes each new image into it
	Containers []string // which run the image
	Beside     []string // the other containers in the file; they stay as they are
}

const (
	deployment = "Deployment"
	cronJob    = "CronJob"

	itself = "image-roller"        // the version of this program that works
	backup = "image-roller-before" // the last one that has shown that it can replace itself
)

// Own is the object that starts this program.
var Own = Workload{
	Kind: cronJob, Name: "image-roller", Image: "image-roller", File: "image-roller/cronjob.yaml",
	Containers: []string{itself, backup},
}

// Workloads is what this program rolls, in this order, after itself. It is the only list:
// the tests hold it against the workflows that write images into the files, against the
// rights of the service account, and against scripts/reroll-iogrid-deployments.sh. What
// is on no list keeps its old image and nobody notices (#636).
//
// `web` is not here although web-ci.yml writes its image: another repository applies it.
var Workloads = []Workload{
	service("gateway-bff"),
	service("billing-svc"),
	service("identity-svc"),
	service("providers-svc"),
	service("vpn-svc"),
	service("workloads-svc"),
	service("vpn-gateway"),
	service("telemetry-svc", "otelcol"),
	service("proxy-gateway"),
	service("build-gateway"),
	service("antiabuse-svc"),
	service("admin"),
	service("demo-gateway"),
	service("payout-svc"),
	// A second program in the image of build-gateway (ADR 0015).
	{
		Kind: deployment, Name: "program-gateway", Image: "build-gateway", File: "program-gateway/deployment.yaml",
		Containers: []string{"program-gateway"},
	},
	{
		Kind: cronJob, Name: "antiabuse-svc-transparency-report", Image: "antiabuse-svc-transparency-report",
		File: "antiabuse-svc/cronjob-transparency.yaml", Containers: []string{"transparency-report"},
	},
}

// service is a Deployment with one container of the same name.
func service(name string, beside ...string) Workload {
	return Workload{
		Kind: deployment, Name: name, Image: name, File: name + "/deployment.yaml",
		Containers: []string{name}, Beside: beside,
	}
}

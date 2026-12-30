//go:build kubernetes

package roller

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// kube is a throwaway cluster, of which kubectl is the administrator.
type kube struct{ *testing.T }

func (r kube) kubectl(stdin string, args ...string) string {
	r.Helper()
	cmd := exec.Command("kubectl", args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		r.Fatalf("kubectl %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

func (r kube) in(args ...string) string {
	r.Helper()
	return r.kubectl("", append([]string{"--namespace=" + namespace}, args...)...)
}

// as is the cluster for a program with this service account, by the files that the kubelet
// puts into its pod.
func (r kube) as(home, account string) Cluster {
	r.Helper()
	var config struct {
		Clusters []struct {
			Cluster struct {
				Server string `json:"server"`
				CA     string `json:"certificate-authority-data"`
			} `json:"cluster"`
		} `json:"clusters"`
	}
	if err := json.Unmarshal([]byte(r.kubectl("", "config", "view", "--raw", "--minify", "--flatten", "--output=json")), &config); err != nil {
		r.Fatal(err)
	}
	at, err := url.Parse(config.Clusters[0].Cluster.Server)
	if err != nil {
		r.Fatal(err)
	}
	ca, err := base64.StdEncoding.DecodeString(config.Clusters[0].Cluster.CA)
	if err != nil {
		r.Fatal(err)
	}
	dir := r.TempDir()
	for name, content := range map[string]string{"ca.crt": string(ca), "token": r.kubectl("", "--namespace="+home, "create", "token", account)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			r.Fatal(err)
		}
	}
	r.Setenv("IOGRID_KUBERNETES_DIR", dir)
	r.Setenv("KUBERNETES_SERVICE_HOST", at.Hostname())
	r.Setenv("KUBERNETES_SERVICE_PORT", at.Port())
	c, err := InCluster()
	if err != nil {
		r.Fatal(err)
	}
	return c
}

var anyDigest = regexp.MustCompile(`(harbor\.openova\.io/iogrid/[a-z-]+@sha256:)[0-9a-f]{64}`)

// install puts the files of this repository into the cluster, with an old image each and
// without a pod.
func (r kube) install() {
	r.Helper()
	r.kubectl("", "apply", "--server-side", "--filename="+repository+base+"namespaces/namespace.yaml")
	for _, file := range []string{"serviceaccount.yaml", "policy.yaml"} {
		r.kubectl("", "apply", "--filename="+repository+base+"image-roller/"+file)
	}
	for _, w := range all() {
		file := anyDigest.ReplaceAllString(text(r.T, base+w.File), "${1}"+strings.Repeat("1", 64))
		file = regexp.MustCompile(`(?m)^  replicas: \d+$`).ReplaceAllString(file, "  replicas: 0")
		file = regexp.MustCompile(`(?m)^  schedule: `).ReplaceAllString(file, "  suspend: true\n  schedule: ")
		r.kubectl(file, "apply", "--filename=-")
	}
}

// controller says for each Deployment that its pods, of which there is none, are ready. In
// a cluster that has more than an API server, somebody else does.
func (r kube) controller() {
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	r.Cleanup(func() { stop(); <-ended })
	go func() {
		defer close(ended)
		for sleep(ctx, time.Second) {
			var list struct{ Items []object }
			out, err := exec.CommandContext(ctx, "kubectl", "--namespace="+namespace, "get", "deployments", "--output=json").Output()
			if err != nil || json.Unmarshal(out, &list) != nil {
				continue
			}
			for _, o := range list.Items {
				if o.Status.ObservedGeneration < o.Metadata.Generation {
					status, _ := json.Marshal(map[string]any{"status": map[string]any{"observedGeneration": o.Metadata.Generation}})
					_ = exec.CommandContext(ctx, "kubectl", "--namespace="+namespace, "patch", "deployment", o.Metadata.Name,
						"--subresource=status", "--type=merge", "--patch="+string(status)).Run()
				}
			}
		}
	}()
}

type change struct{ name, workload, patch string }

func (c change) body(t *testing.T) map[string]any {
	t.Helper()
	var body map[string]any
	if err := yaml.Unmarshal([]byte(c.patch), &body); err != nil {
		t.Fatal(c.name, err)
	}
	return body
}

// try sends a change that is not kept.
func (c change) try(t *testing.T, as Cluster) error {
	t.Helper()
	return as.call(t.Context(), http.MethodPatch, objectPath(workload(c.workload))+"?dryRun=All", c.body(t), &object{})
}

func pods(inner string) string { return "{spec: {template: " + inner + "}}" }
func jobs(inner string) string { return "{spec: {jobTemplate: {spec: {template: " + inner + "}}}}" }
func one(inner string) string  { return "{spec: {containers: [{" + inner + "}]}}" }

// The files of infra/k8s/base/image-roller against a real API server: the service account
// can do what the program needs, and nothing else. kubectl has to be the administrator of a
// throwaway cluster (.github/workflows/k8s-validate.yml):
//
//	go test -tags=kubernetes -run=TestRealAPIServer ./internal/roller/
func TestRealAPIServer(t *testing.T) {
	r := kube{t}
	r.install()
	roller := r.as(namespace, "image-roller")
	before := mustRead(r, roller, Own)
	const report = "antiabuse-svc-transparency-report"
	next := func(name string) string { return "image: '" + img(name, 2) + "'" }

	refused := []change{
		{"a command", "billing-svc", pods(one("name: billing-svc, command: [/bin/sh]"))},
		{"arguments", "billing-svc", pods(one("name: billing-svc, args: [more]"))},
		{"a variable", "billing-svc", pods(one("name: billing-svc, env: [{name: MORE, value: x}]"))},
		{"a Secret as variables", "billing-svc", pods(one("name: billing-svc, envFrom: [{secretRef: {name: other}}]"))},
		{"a port", "billing-svc", pods(one("name: billing-svc, ports: [{containerPort: 9999}]"))},
		{"when it is pulled", "billing-svc", pods(one("name: billing-svc, imagePullPolicy: Never"))},
		{"more rights of a container", "billing-svc", pods(one("name: billing-svc, securityContext: {privileged: true, allowPrivilegeEscalation: true}"))},
		{"an image and a command", "billing-svc", pods(one("name: billing-svc, command: [/bin/sh], " + next("billing-svc")))},
		{"one more container", "billing-svc", pods(one("name: more, " + next("billing-svc")))},
		{"a container that starts before", "billing-svc", pods("{spec: {initContainers: [{name: more, " + next("billing-svc") + "}]}}")},
		{"one container less", "telemetry-svc", pods(one("name: otelcol, $patch: delete"))},
		{"a volume with a Secret", "billing-svc", pods("{spec: {volumes: [{name: more, secret: {secretName: other}}]}}")},
		{"another service account", "billing-svc", pods("{spec: {serviceAccountName: default, serviceAccount: default}}")},
		{"root", "billing-svc", pods("{spec: {securityContext: {runAsNonRoot: false, runAsUser: 0}}}")},
		{"the network of the node", "billing-svc", pods("{spec: {hostNetwork: true}}")},
		{"another node", "billing-svc", pods("{spec: {nodeSelector: {some: node}}}")},
		{"a node that is full", "billing-svc", pods("{spec: {tolerations: [{operator: Exists}]}}")},
		{"a label of the pods", "billing-svc", pods("{metadata: {labels: {more: x}}}")},
		{"an annotation of the pods", "billing-svc", pods("{metadata: {annotations: {more: x}}}")},
		{"its own annotation on the pods of another one", "billing-svc", pods("{metadata: {annotations: {iogrid.org/image: x}}}")},
		{"more pods", "billing-svc", "{spec: {replicas: 3}}"},
		{"a pause", "billing-svc", "{spec: {paused: true}}"},
		{"a label", "billing-svc", "{metadata: {labels: {more: x}}}"},
		{"a label less", "billing-svc", "{metadata: {labels: {app.kubernetes.io/part-of: null}}}"},
		{"another annotation", "billing-svc", "{metadata: {annotations: {more: x}}}"},
		{"an annotation less", "billing-svc", "{metadata: {annotations: {kubectl.kubernetes.io/last-applied-configuration: null}}}"},
		{"a finalizer", "billing-svc", "{metadata: {finalizers: [example.org/more]}}"},
		{"another registry", "billing-svc", pods(one("name: billing-svc, image: 'docker.io/iogrid/billing-svc@sha256:" + strings.Repeat("2", 64) + "'"))},
		{"a longer name of the registry", "billing-svc", pods(one("name: billing-svc, image: 'harbor.openova.io.example.org/iogrid/billing-svc@sha256:" + strings.Repeat("2", 64) + "'"))},
		{"a tag", "billing-svc", pods(one("name: billing-svc, image: '" + registry + "billing-svc:latest'"))},
		{"the image of another service", "billing-svc", pods(one("name: billing-svc, " + next("admin")))},
		{"an image of ours in a container that has none", "telemetry-svc", pods(one("name: otelcol, " + next("telemetry-svc")))},
		{"another image of somebody else", "telemetry-svc", pods(one("name: otelcol, image: 'example.org/otelcol:1'"))},

		{"another time", report, "{spec: {schedule: '* * * * *'}}"},
		{"no end", report, "{spec: {suspend: false}}"},
		{"a longer job", report, "{spec: {jobTemplate: {spec: {activeDeadlineSeconds: 9999}}}}"},
		{"a label of the jobs", report, "{spec: {jobTemplate: {metadata: {labels: {more: x}}}}}"},
		{"a command of a job", report, jobs(one("name: transparency-report, command: [/bin/sh]"))},
		{"a tag of a job", report, jobs(one("name: transparency-report, image: '" + registry + report + ":latest'"))},
		{"the annotation of image-roller on another job", report, jobs("{metadata: {annotations: {iogrid.org/image: x}}}")},

		{"its own image without the annotation", Own.Name, jobs(one("name: image-roller, " + next("image-roller")))},
		{"its own annotation without the image", Own.Name, jobs("{metadata: {annotations: {iogrid.org/image: '" + img("image-roller", 2) + "'}}}")},
		{"another annotation of its own pods", Own.Name, jobs("{metadata: {annotations: {more: x}}}")},
		{"its own command", Own.Name, jobs(one("name: image-roller, args: [watch]"))},
		{"its own service account", Own.Name, jobs("{spec: {serviceAccountName: default, serviceAccount: default}}")},
	}
	allowed := []change{
		{"nothing", "billing-svc", "{}"},
		{"an image and the notes", "billing-svc", "{metadata: {annotations: {iogrid.org/rolled-from: x, iogrid.org/roll-previous: y, iogrid.org/roll-broken: null}}, " +
			"spec: {template: " + one("name: billing-svc, "+next("billing-svc")) + "}}"},
		{"the image beside another one", "telemetry-svc", pods(one("name: telemetry-svc, " + next("telemetry-svc")))},
		{"a program in the image of another one", "program-gateway", pods(one("name: program-gateway, " + next("build-gateway")))},
		{"the image of a job", report, jobs(one("name: transparency-report, " + next(report)))},
		{"its own next version", Own.Name, jobs("{metadata: {annotations: {iogrid.org/image: '" + img("image-roller", 2) + "'}}, spec: {containers: [{name: image-roller, " + next("image-roller") + "}]}}")},
		{"its own version before", Own.Name, jobs(one("name: image-roller-before, " + next("image-roller")))},
	}

	// The API server takes a policy into use a moment after it has it.
	for end := time.Now().Add(time.Minute); refused[0].try(t, roller) == nil; {
		if time.Now().After(end) {
			t.Fatal("the policy is not in use")
		}
		time.Sleep(time.Second)
	}

	t.Run("refused", func(t *testing.T) {
		for _, c := range refused {
			if err := c.try(t, roller); err == nil {
				t.Errorf("%s: %s could be changed", c.name, c.workload)
			} else if !strings.Contains(err.Error(), "ValidatingAdmissionPolicy 'iogrid-image-roller'") {
				t.Errorf("%s: it is not the policy that refuses: %v", c.name, err)
			} else if strings.Contains(err.Error(), "expression") {
				t.Errorf("%s: the policy could not be worked out: %v", c.name, err)
			}
		}
	})
	t.Run("allowed", func(t *testing.T) {
		for _, c := range allowed {
			if err := c.try(t, roller); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		}
	})
	t.Run("everybody else", func(t *testing.T) {
		r := kube{t}
		for _, c := range refused { // the administrator
			body, err := json.Marshal(c.body(t))
			if err != nil {
				t.Fatal(err)
			}
			r.in("patch", strings.ToLower(workload(c.workload).Kind), c.workload, "--dry-run=server", "--patch="+string(body))
		}
		// Those with the same rights, or with the same name somewhere else.
		r.kubectl("{apiVersion: v1, kind: Namespace, metadata: {name: roller-test}}", "apply", "--filename=-")
		for _, account := range [][2]string{{namespace, "stranger"}, {"roller-test", "image-roller"}} {
			name := account[0] + "-" + account[1]
			r.kubectl("{apiVersion: v1, kind: ServiceAccount, metadata: {name: "+account[1]+", namespace: "+account[0]+"}}", "apply", "--filename=-")
			r.in("delete", "rolebinding", name, "--ignore-not-found")
			r.in("create", "rolebinding", name, "--role=image-roller", "--serviceaccount="+account[0]+":"+account[1])
			as := r.as(account[0], account[1])
			for _, c := range []change{refused[0], allowed[1]} {
				if err := c.try(t, as); err != nil {
					t.Errorf("%s, %s: %v", name, c.name, err)
				}
			}
			r.in("delete", "rolebinding", name)
		}
	})
	t.Run("no right", func(t *testing.T) {
		const ours = "/api/v1/namespaces/iogrid"
		const apps = "/apis/apps/v1/namespaces/iogrid/deployments"
		for _, c := range [][2]string{
			{"GET", ours + "/secrets"}, {"GET", ours + "/secrets/billing-svc-secrets"}, {"GET", ours + "/configmaps"},
			{"GET", ours + "/pods/some"}, {"GET", ours + "/pods/some/log"}, {"POST", ours + "/pods"}, {"POST", ours + "/pods/some/exec"},
			{"POST", ours + "/serviceaccounts/billing-svc/token"},
			{"PATCH", ours}, {"GET", "/api/v1/namespaces"}, {"GET", "/api/v1/namespaces/default"},
			{"GET", "/api/v1/namespaces/default/pods"}, {"GET", "/api/v1/pods"}, {"GET", "/api/v1/nodes"},
			{"GET", apps}, {"POST", apps}, {"PATCH", apps + "/web"}, {"GET", apps + "/web"},
			{"PUT", apps + "/billing-svc"}, {"DELETE", apps + "/billing-svc"},
			{"PATCH", apps + "/billing-svc/scale"}, {"PATCH", apps + "/billing-svc/status"},
			{"POST", "/apis/batch/v1/namespaces/iogrid/jobs"}, {"DELETE", "/apis/batch/v1/namespaces/iogrid/cronjobs/image-roller"},
			{"PATCH", "/apis/rbac.authorization.k8s.io/v1/namespaces/iogrid/roles/image-roller"},
			{"PATCH", "/apis/admissionregistration.k8s.io/v1/validatingadmissionpolicies/iogrid-image-roller"},
		} {
			var body any
			if c[0] != http.MethodGet {
				body = map[string]any{}
			}
			var no *refusal
			if err := roller.call(t.Context(), c[0], c[1], body, &object{}); !errors.As(err, &no) || no.code != http.StatusForbidden {
				t.Errorf("%s %s: %v", c[0], c[1], err)
			}
		}
	})
	t.Run("somebody was faster", func(t *testing.T) {
		admin := workload("admin")
		o, err := roller.read(t.Context(), admin)
		if err != nil {
			t.Fatal(err)
		}
		kube{t}.in("annotate", "deployment", "admin", "example.org/a-person=was-here", "--overwrite")
		var no *refusal
		err = roller.write(t.Context(), admin, o, patch{images: map[string]string{"admin": img("admin", 3)}})
		if !errors.As(err, &no) || no.code != http.StatusConflict || !passes(err) {
			t.Error(err)
		}
	})
	t.Run("both of its own images at once", func(t *testing.T) {
		for i := range 40 {
			o := mustRead(kube{t}, roller, Own)
			both := patch{images: map[string]string{itself: img(Own.Image, i%2+2), backup: img(Own.Image, i%2+3)}}
			if err := roller.write(t.Context(), Own, o, both); err != nil {
				t.Fatalf("try %d: %v", i+1, err)
			}
		}
		// As it was, for the rounds.
		o := mustRead(kube{t}, roller, Own)
		was := patch{images: map[string]string{itself: before.image(itself), backup: before.image(backup)}, notes: map[string]any{}}
		if err := roller.write(t.Context(), Own, o, was); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("rounds", func(t *testing.T) { rounds(kube{t}, roller) })
}

// rounds is the program itself: it rolls everything from the old images to those of the
// files, takes over in its new version, and has nothing to do after that.
func rounds(r kube, cluster Cluster) {
	r.controller()
	main := &world{t: r.T, files: map[string]string{}, commit: strings.Repeat("c", 40), of: time.Now().Add(-time.Hour)}
	for _, w := range all() {
		main.files[w.File] = text(r.T, base+w.File)
	}
	files := branch{files: map[string][]byte{Own.File: []byte(main.files[Own.File])}}
	newest, err := files.image(Own)
	if err != nil {
		r.Fatal(err)
	}
	run := func(image string) error {
		roller := &Roller{
			Cluster: cluster, GitHub: &http.Client{Transport: trip(main.codeload), CheckRedirect: NoRedirect},
			Pod: "pod-1", Image: image, Log: slog.New(slog.NewTextHandler(r.Output(), nil)),
		}
		return roller.Roll(r.Context())
	}
	state := func() string {
		return r.in("get", "deployments,cronjobs", "--output=jsonpath={range .items[*]}{.metadata.name} {.metadata.resourceVersion}{\"\\n\"}{end}")
	}

	if placed, why, err := cluster.placed(r.Context(), mustRead(r, cluster, workload("billing-svc")), "billing-svc"); placed || why == "" || err != nil {
		r.Errorf("a Deployment without a pod: %v, %q, %v", placed, why, err)
	}
	r.kubectl("", "annotate", "namespace", namespace, "iogrid.org/roll-hold="+time.Now().UTC().Add(time.Hour).Format("2006-01-02T15:04:05Z"), "--overwrite")
	before := state()
	var held *HeldError
	if err := run(img(Own.Image, 0x1)); !errors.As(err, &held) || state() != before {
		r.Errorf("in a hold: %v", err)
	}
	r.kubectl("", "annotate", "namespace", namespace, "iogrid.org/roll-hold-")

	old := registry + Own.Image + "@sha256:" + strings.Repeat("1", 64)
	if err := run(old); err != nil {
		r.Fatal("the old version:", err)
	}
	for _, w := range all() {
		o := mustRead(r, cluster, w)
		want, err := (&branch{files: map[string][]byte{w.File: []byte(main.files[w.File])}}).image(w)
		if err != nil {
			r.Fatal(err)
		}
		if got := o.image(w.Containers[0]); got != want || o.note(rolledFrom) == "" || o.note(rollPrevious) != "" {
			r.Errorf("%s runs %s, %v", w.Name, short(got), o.Metadata.Annotations)
		}
	}
	own := mustRead(r, cluster, Own)
	if own.image(itself) != newest || own.podImage() != newest || own.image(backup) != old {
		r.Errorf("after the run of the old version: %v, %v", own.containers(), own.podImage())
	}
	if err := run(newest); err != nil {
		r.Fatal("the new version:", err)
	}
	if own := mustRead(r, cluster, Own); own.image(itself) != newest || own.image(backup) != newest {
		r.Errorf("after the first run of the new version: %v", own.containers())
	}
	before = state()
	if err := run(newest); err != nil || state() != before {
		r.Errorf("a run with nothing to do has changed something: %v\nbefore %s\nafter %s", err, before, state())
	}
}

func mustRead(r kube, c Cluster, w Workload) *object {
	r.Helper()
	o, err := c.read(r.Context(), w)
	if err != nil {
		r.Fatal(err)
	}
	return o
}

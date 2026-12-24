//go:build kubernetes

package workload_test

import (
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// A service account with no right of its own reads the keys of a real API server,
// and with them the tokens that this one signs are told apart. kubectl has to be an
// administrator of a throwaway cluster (.github/workflows/k8s-validate.yml):
//
//	go test -tags=kubernetes -run=TestRealAPIServer ./workload/
func TestRealAPIServer(t *testing.T) {
	kubectl := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("kubectl", args...)
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("kubectl %s: %v", args[0], err)
		}
		return strings.TrimSpace(string(out))
	}
	const namespace = "workload-test"
	kubectl("create", "namespace", namespace)
	t.Cleanup(func() { _ = exec.Command("kubectl", "delete", "namespace", namespace, "--wait=false").Run() })
	in := func(args ...string) string {
		t.Helper()
		return kubectl(append([]string{"--namespace=" + namespace}, args...)...)
	}
	for _, account := range []string{workload.BillingSvc, workload.GatewayBFF, workload.Web, "stranger"} {
		in("create", "serviceaccount", account)
	}

	// The files that the kubelet puts into the pod of the receiver.
	var config struct {
		Clusters []struct {
			Cluster struct {
				Server string `json:"server"`
				CA     string `json:"certificate-authority-data"`
			} `json:"cluster"`
		} `json:"clusters"`
	}
	if err := json.Unmarshal([]byte(kubectl("config", "view", "--raw", "--minify", "--flatten", "--output=json")), &config); err != nil {
		t.Fatal(err)
	}
	server, err := url.Parse(config.Clusters[0].Cluster.Server)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := base64.StdEncoding.DecodeString(config.Clusters[0].Cluster.CA)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, content := range map[string]string{
		"ca.crt": string(ca), "namespace": namespace, "token": in("create", "token", workload.BillingSvc),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(workload.ClusterDirVar, dir)
	t.Setenv("KUBERNETES_SERVICE_HOST", server.Hostname())
	t.Setenv("KUBERNETES_SERVICE_PORT", server.Port())

	receiver := workload.NewReceiver(workload.BillingSvc, slog.Default())
	audience := "--audience=" + workload.Audience(workload.BillingSvc)
	for _, c := range []struct{ want, token string }{
		{"gateway-bff ok", in("create", "token", workload.GatewayBFF, audience, "--duration=10m")},
		{"web caller", in("create", "token", workload.Web, audience, "--duration=10m")},
		{"gateway-bff audience", in("create", "token", workload.GatewayBFF, "--audience="+workload.Audience(workload.IdentitySvc))},
		{"gateway-bff audience", in("create", "token", workload.GatewayBFF)}, // what a pod has for the API server
		{"unknown caller", in("create", "token", "stranger", audience)},
	} {
		workloadtest.Counts(t, workload.BillingSvc, map[string]int{c.want: 1}, func() {
			r, err := http.NewRequest(http.MethodGet, "http://billing-svc/", nil)
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set(workload.Header, c.token)
			receiver.Count(r, workload.GatewayBFF)
		})
	}
}

//go:build integration

package startup

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/shared/workload"
	"github.com/iogrid/iogrid/coordinator/shared/workload/workloadtest"
)

// Calls through two services each, as an installation makes them. Every receiver
// counts who called, and answers the same whatever it finds
// (docs/adr/0004-paying-for-builds.md, piece 2). A service that forgot to count
// would look like one that has only good callers.
func TestServicesShowWhichOneTheyAre(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	cluster := workloadtest.New(t)
	one := func(name string) *run { return find(t, w, name, "who", "127.0.0.1:1") }
	identity, bff := one("identity-svc"), one("gateway-bff")
	billing, build, work := one("billing-svc"), one("build-gateway"), one("workloads-svc")
	report := newRun(t, w, service{name: "transparency-report"})
	all := []*run{identity, bff, billing, build, work, report}

	mark := func(token string) {
		signature := token[strings.LastIndexByte(token, '.')+1:]
		for _, r := range all {
			r.marks["the token "+signature[:8]] = signature
		}
	}
	pod := func(r *run, account string, receivers ...string) {
		maps.Copy(r.env, cluster.Pod(account, receivers...))
		r.env["IOGRID_SERVICE_TOKEN_FILE"] = identity.env["IOGRID_SERVICE_TOKEN_FILE"]
		r.marks["the service token of all"] = identity.value["IOGRID_SERVICE_TOKEN"]
		for _, receiver := range receivers {
			token, err := os.ReadFile(filepath.Join(r.env[workload.DirVar], receiver))
			if err != nil {
				t.Fatal(err)
			}
			mark(string(token))
		}
	}
	pod(identity, workload.IdentitySvc)
	pod(bff, workload.GatewayBFF, workload.IdentitySvc, workload.BillingSvc, workload.BuildGateway)
	pod(billing, workload.BillingSvc)
	pod(build, workload.BuildGateway, workload.WorkloadsSvc, workload.BillingSvc)
	pod(work, workload.WorkloadsSvc)
	pod(report, workload.TransparencyReport, workload.GatewayBFF)

	identity.withValkey(t, w.valkey.admin.Options().Addr, w.valkey.number(t))
	bff.env["IDENTITY_SVC_URL"], bff.env["BILLING_SVC_URL"] = "http://"+identity.health, "http://"+billing.health
	bff.env["BUILD_GATEWAY_URL"] = "http://" + build.health
	bff.env["JWKS_URL"] = "http://" + identity.health + "/v1/.well-known/jwks.json"
	build.env["WORKLOADS_SVC_URL"], build.env["BILLING_SVC_URL"] = "http://"+work.health, "http://"+billing.health
	work.env["BUILD_GATEWAY_DISPATCH_TOKEN_FILE"] = build.env["BUILD_GATEWAY_DISPATCH_TOKEN_FILE"]
	report.env["IOGRID_GATEWAY_BFF_URL"] = "http://" + bff.health

	// ask makes a call with the service token and these headers.
	ask := func(r *run, method, path, body string, header map[string]string) string {
		t.Helper()
		req, err := http.NewRequest(method, "http://"+r.health+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+identity.value["IOGRID_SERVICE_TOKEN"])
		for name, value := range header {
			req.Header.Set(name, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		answer, err := io.ReadAll(io.TeeReader(resp.Body, &r.out))
		if err != nil || resp.StatusCode/100 != 2 {
			t.Fatalf("%s: %d %s (%v)", path, resp.StatusCode, answer, err)
		}
		return string(answer)
	}
	// from is the header that this caller shows to this receiver, and more.
	from := func(caller, receiver string, more ...string) map[string]string {
		token := cluster.Token(workloadtest.Claims(caller, receiver))
		mark(token)
		header := map[string]string{workload.Header: token}
		for i := 0; i < len(more); i += 2 {
			header[more[i]] = more[i+1]
		}
		return header
	}
	start := func(services map[string]*run) { // with counters at zero
		for name, r := range services {
			r.start(t, name)
		}
		for _, r := range services {
			r.ready(t)
		}
	}
	websites := map[string]*run{"identity-svc": identity, "gateway-bff": bff}
	others := map[string]*run{"billing-svc": billing, "build-gateway": build, "workloads-svc": work}
	start(websites)

	// The website lets a person in and lists the workspaces.
	var person struct{ ID string }
	body := `{"kind":"magic_link","email":"who@example.org","email_verified":true}`
	if err := json.Unmarshal([]byte(ask(identity, "POST", "/internal/v1/users/sign-in", body, from(workload.Web, workload.IdentitySvc))), &person); err != nil {
		t.Fatal(err)
	}
	const user, roles, mine = "X-Iogrid-User-Id", "X-Iogrid-User-Roles", "/api/v1/workspaces"
	want := ask(bff, "GET", mine, "", from(workload.Web, workload.GatewayBFF, user, person.ID))
	if !strings.Contains(want, person.ID) {
		t.Fatalf("no workspace of this person: %s", want)
	}
	bff.counted(t, "web ok")
	identity.counted(t, "web ok", "gateway-bff ok")
	var list struct {
		Workspaces []struct{ ID struct{ Value string } }
	}
	if err := json.Unmarshal([]byte(want), &list); err != nil || len(list.Workspaces) == 0 {
		t.Fatalf("no workspace (%v) in %s", err, want)
	}
	workspace := list.Workspaces[0].ID.Value
	build.env["BUILD_GATEWAY_STATIC_WORKSPACE"] = workspace // the builds are those of this person
	start(others)

	// The website for operators asks for the credit, and the report is published.
	// It also gives this workspace the credit that a build needs.
	operator := from(workload.Admin, workload.GatewayBFF, user, person.ID, roles, "ADMIN", "Content-Type", "application/json")
	ask(bff, "GET", "/api/v1/admin/credit", "", operator)
	ask(bff, "POST", "/api/v1/admin/credit/grants", fmt.Sprintf(
		`{"id":%q,"workspace_id":%q,"amount":"100000000000","reason":"100 GRID to build with"}`, uuid.NewString(), workspace), operator)
	billing.counted(t, "gateway-bff ok")
	report.start(t, "transparency-report")
	if err := <-report.exited; err != nil {
		t.Errorf("the report ended with %v:\n%s", err, &report.out)
	}
	bff.counted(t, "web ok", "admin ok", "antiabuse-svc-transparency-report ok")

	// A customer orders a build, and a Mac says through workloads-svc that it works on it.
	id := submitBuild(t, build)
	work.counted(t, "build-gateway ok")
	billing.counted(t, "gateway-bff ok", "build-gateway ok")
	ask(build, "POST", "/internal/v1/builds/"+id+"/heartbeat", "{}",
		from(workload.WorkloadsSvc, workload.BuildGateway, "X-Iogrid-Dispatch-Token", build.value["BUILD_GATEWAY_DISPATCH_TOKEN"]))
	build.counted(t, "workloads-svc ok")

	// The person asks on the website for the links that install this app.
	ask(bff, "GET", "/api/v1/customer/builds/"+id+"/install-links?workspace_id="+workspace, "", from(workload.Web, workload.GatewayBFF, user, person.ID))
	build.counted(t, "workloads-svc ok", "gateway-bff ok")
	for _, r := range others {
		r.stop(t)
	}

	// The token of one receiver at the other one, and none at all.
	same := func(header map[string]string) {
		t.Helper()
		header[user] = person.ID
		if got := ask(bff, "GET", mine, "", header); got != want {
			t.Errorf("another answer: %s, want %s", got, want)
		}
	}
	same(from(workload.Web, workload.IdentitySvc))
	shown := filepath.Join(bff.env[workload.DirVar], workload.IdentitySvc)
	if err := os.Rename(shown, shown+".away"); err != nil {
		t.Fatal(err)
	}
	same(map[string]string{})
	bff.counted(t, "web ok", "admin ok", "antiabuse-svc-transparency-report ok", "web audience", "unknown missing")
	identity.counted(t, "web ok", "gateway-bff ok", "unknown missing")
	bff.stop(t)
	identity.stop(t)

	// Nobody can read the keys.
	if err := os.Rename(shown+".away", shown); err != nil {
		t.Fatal(err)
	}
	cluster.Break(true)
	start(websites)
	same(from(workload.Web, workload.GatewayBFF))
	bff.counted(t, "unknown keys")
	identity.counted(t, "unknown keys")
	bff.stop(t)
	identity.stop(t)
	for _, r := range all {
		r.silent(t)
	}
}

// counted waits until /metrics of the service has exactly these kinds of calls,
// each "<caller> <result>".
func (r *run) counted(t *testing.T, want ...string) {
	t.Helper()
	line := regexp.MustCompile(`(?m)^iogrid_workload_calls_total\{caller="([^"]*)",receiver="[^"]*",result="([^"]*)"\} ([1-9]\S*)$`)
	eventually(t, "the counter to have "+strings.Join(want, ", ")+" and nothing else", func() bool {
		resp, err := http.Get("http://" + r.health + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		text, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, m := range line.FindAllStringSubmatch(string(text), -1) {
			got[m[1]+" "+m[2]] = true
		}
		for _, kind := range want {
			if !got[kind] {
				return false
			}
		}
		return len(got) == len(want)
	})
}

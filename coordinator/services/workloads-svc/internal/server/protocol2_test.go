package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/handlers"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// A build with private code on its way over the calls of ADR 0003.
func TestProtocol2(t *testing.T) {
	const macA, macB = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	ctx := context.Background()
	st := store.NewInMemory()
	if err := st.CreateWorkload(ctx, &store.Workload{
		ID: "wl", Type: store.TypeIOSBuild, Status: store.StatusQueued,
		Labels:   map[string]string{"build_id": "bld", "source": "upload", "needs_trusted_mac": "true", "has_secrets": "true"},
		IOSBuild: &store.IOSBuildSpec{BuildCommand: "make"},
	}); err != nil {
		t.Fatal(err)
	}
	fwd := &recordingForwarder{}
	d := dispatcher.New(st, nil)
	trusted, trustErr := map[string]bool{}, error(nil)
	d.Trust = func(_ context.Context, id string) (dispatcher.Trust, error) {
		return dispatcher.Trust{Trusted: trusted[id]}, trustErr
	}
	d.Job = func(_ context.Context, id string) (map[string]json.RawMessage, error) {
		if id != "bld" {
			t.Errorf("asked for the job of %q", id)
		}
		return map[string]json.RawMessage{"source": json.RawMessage(`"upload"`), "secrets": json.RawMessage(`{"PASSWORD":"x"}`)}, nil
	}
	r := chi.NewRouter()
	r.Group(Mount(Deps{Store: st, Dispatcher: d, BuildGateway: fwd}))
	srv := httptest.NewServer(r)
	defer srv.Close()

	call := func(method, mac, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+"/v1/providers/"+mac+"/assigned-workloads"+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	type answer struct {
		Assignments []map[string]any
		Active      []string
	}
	poll := func(mac, query string) (a answer) {
		t.Helper()
		code, body := call("GET", mac, query, "")
		if err := json.Unmarshal([]byte(body), &a); code != 200 || err != nil {
			t.Fatalf("poll: %d %s", code, body)
		}
		return a
	}
	check := func(what string, code int, body string, want int, part string) {
		t.Helper()
		if code != want || !strings.Contains(body, part) {
			t.Errorf("%s: %d %s, want %d with %q", what, code, body, want, part)
		}
	}

	if a := poll(macA, "?protocol=2"); len(a.Assignments)+len(a.Active) != 0 {
		t.Fatalf("a Mac that is not trusted got %v", a)
	}
	trusted[macA] = true
	if a := poll(macA, ""); len(a.Assignments) != 0 || a.Active != nil {
		t.Fatalf("an old program got %v", a)
	}
	if a := poll(macA, "?protocol=2&cannot_build=the+disk+is+full"); len(a.Assignments) != 0 {
		t.Fatalf("a Mac that cannot build got %v", a)
	}
	a := poll(macA, "?protocol=2&max_builds=1")
	if len(a.Assignments) != 1 {
		t.Fatalf("the trusted Mac got %v", a)
	}
	got := a.Assignments[0]
	attempt, _ := got["attempt_id"].(string)
	if got["protocol"] != 2.0 || got["source"] != "upload" || got["build_command"] != "make" || got["native_allowed"] != false ||
		got["secrets"].(map[string]any)["PASSWORD"] != "x" || !slices.Equal(a.Active, []string{attempt}) {
		t.Fatalf("assignment = %v, active = %v", got, a.Active)
	}

	// The mark is checked again when the source is fetched.
	code, body := call("GET", macA, "/"+attempt+"/source", "")
	check("source", code, body, 200, "GET bld/source round 0")
	code, body = call("GET", macB, "/"+attempt+"/source", "")
	check("source of another Mac", code, body, 403, "another provider")
	trustErr = errors.New("providers-svc is away")
	code, body = call("GET", macA, "/"+attempt+"/source", "")
	check("source, trust not known", code, body, 503, "(fault ")
	trusted[macA], trustErr = false, nil
	code, body = call("GET", macA, "/"+attempt+"/source", "")
	check("source, not trusted any more", code, body, 403, "not trusted")
	trusted[macA] = true

	code, body = call("POST", macA, "/"+attempt+"/status", `{"status":"running"}`)
	check("running", code, body, 200, "")
	if a := poll(macA, "?protocol=2"); len(a.Assignments) != 0 || !slices.Equal(a.Active, []string{attempt}) {
		t.Fatalf("poll while it runs = %v", a)
	}
	code, body = call("PUT", macA, "/"+attempt+"/artifacts/App.ipa", "app")
	check("result", code, body, 200, "PUT bld/artifacts/App.ipa round 0: app")
	if want := (handlers.Attempt{BuildID: "bld", ProviderID: macA, ID: attempt}); fwd.from != want {
		t.Errorf("the result is said to come from %+v, want %+v", fwd.from, want)
	}

	// One of a build that has failed goes to another place, never among the results.
	code, body = call("PUT", macA, "/"+attempt+"/artifacts-on-failure/run.log", "why")
	check("file of a failure", code, body, 200, "PUT bld/artifacts-on-failure/run.log round 0: why")
	code, body = call("PUT", macB, "/"+attempt+"/artifacts-on-failure/run.log", "why")
	check("file of a failure from another Mac", code, body, 403, "another provider")

	// A line that did not arrive is reported to the Mac, which then sends it again.
	fwd.logErr = errors.New("the build-gateway is away")
	code, body = call("POST", macA, "/"+attempt+"/logs", `{"lines":["x"]}`)
	check("log, gateway away", code, body, 503, "(fault ")
	fwd.logErr = handlers.ErrBuildOver
	code, body = call("POST", macA, "/"+attempt+"/logs", `{"lines":["x"]}`)
	check("log, build over", code, body, 409, "")

	// The first Mac that cannot do its part gives the build back; the second ends it.
	// Its words may hold a secret, so they are kept only where that can be hidden.
	forwarded := len(fwd.calls)
	code, body = call("POST", macA, "/"+attempt+"/status", `{"status":"failed","exit_code":-1,"note":"no VM hunter22","retry":true}`)
	check("given back", code, body, 200, "")
	if w, _ := st.GetWorkload(ctx, "wl"); w.Status != store.StatusQueued || len(fwd.calls) != forwarded {
		t.Fatalf("build = %s, forwarded %v", w.Status, fwd.calls[forwarded:])
	}
	if a, _ := st.GetAssignment(ctx, attempt); a.RejectionReason == "" || strings.Contains(a.RejectionReason, "hunter22") {
		t.Errorf("stored: %q", a.RejectionReason)
	}
	code, body = call("PUT", macA, "/"+attempt+"/artifacts/App.ipa", "app")
	check("result of the first Mac", code, body, 409, "")
	trusted[macB] = true
	a = poll(macB, "?protocol=2")
	if len(a.Assignments) != 1 {
		t.Fatalf("the second Mac got %v", a)
	}
	attempt = a.Assignments[0]["attempt_id"].(string)
	code, body = call("POST", macB, "/"+attempt+"/status", `{"status":"running"}`)
	check("running again", code, body, 200, "")
	code, body = call("PUT", macB, "/"+attempt+"/artifacts/App.ipa", "app")
	check("result of the second Mac", code, body, 200, "round 1")
	code, body = call("POST", macB, "/"+attempt+"/status", `{"status":"failed","exit_code":-1,"note":"no VM hunter22","retry":true}`)
	check("failed for good", code, body, 200, "")
	if w, _ := st.GetWorkload(ctx, "wl"); w.Status != store.StatusFailed || w.Result.Note != "" || !w.Result.Abandoned {
		t.Fatalf("build = %s, %+v", w.Status, w.Result)
	}
	if c := fwd.calls[len(fwd.calls)-1]; c.status != "failed" || c.exitCode != -1 || c.providerID != macB || c.note != "no VM hunter22" {
		t.Fatalf("forwarded %+v", c)
	}
}

// What a Mac says about itself goes into the database, so it is cut to size.
func TestMacFromQuery(t *testing.T) {
	q := url.Values{
		"protocol": {"2"}, "runner": {"tart"}, "max_builds": {"-4"}, "cannot_fetch": {"no\x00room\xff" + strings.Repeat("x", 400)},
		"images": {"a:1,,b:2," + strings.Repeat("c,", 100)}, "cannot_start": {"d:1," + strings.Repeat("e,", 100)},
	}
	m := macFromQuery("mac", q)
	if m.Protocol != 2 || m.Native || m.MaxBuilds != 0 || len(m.CannotFetch) != 300 || !strings.HasPrefix(m.CannotFetch, "no room x") ||
		len(m.Images) != maxImages || m.Images[0] != "a:1" || m.Images[1] != "b:2" ||
		len(m.CannotStart) != maxImages || m.CannotStart[0] != "d:1" {
		t.Errorf("%+v", m)
	}
	q.Del("cannot_fetch") // then it can load any image for the iPhone; Android still asks which ones it has
	if m := macFromQuery("mac", q); m.CannotFetch != "" || len(m.Images) != maxImages {
		t.Errorf("%+v", m)
	}
}

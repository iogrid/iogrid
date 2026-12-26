package server

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	workloadsv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/workloads/v1/workloadsv1connect"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/dispatcher"
	"github.com/iogrid/iogrid/coordinator/services/workloads-svc/internal/store"
)

// removable makes provA a machine that its owner removes by setting the answer to true.
func removable(g guarded) *atomic.Bool {
	gone := &atomic.Bool{}
	g.disp.Trust = func(_ context.Context, id string) (dispatcher.Trust, error) {
		return dispatcher.Trust{Removed: id == provA && gone.Load()}, nil
	}
	return gone
}

func TestRemovedMachine_HearsThatItHasNothing(t *testing.T) {
	g := startGuarded(t, svcToken)
	gone := removable(g)
	list := "/v1/providers/" + provA + "/assigned-workloads"
	release := "/internal/v1/providers/" + provA + "/release"
	want := func(what, method, path, cred, body string, code int, part string) {
		t.Helper()
		if got, answer := g.call(t, method, path, cred, body); got != code || !strings.Contains(answer, part) {
			t.Errorf("%s: %d %s, want %d %s", what, got, answer, code, part)
		}
	}
	want("its build begins", "POST", list+"/"+attA+"/status", g.credA, `{"status":"running"}`, 200, "")
	want("release by nobody", "POST", release, "", "", 401, "")
	want("release by the machine", "POST", release, g.credA, "", 401, "")
	want("release of a machine that is not removed", "POST", release, svcToken, "", 409, "failed_precondition")
	want("release without an id", "POST", "/internal/v1/providers/x/release", svcToken, "", 400, "")
	if g.status(t, workA) != store.StatusRunning {
		t.Fatalf("the build: %s", g.status(t, workA))
	}

	gone.Store(true)
	want("release", "POST", release, svcToken, "", 204, "")
	if g.status(t, workA) != store.StatusQueued {
		t.Errorf("its build: %s, want it back in the queue", g.status(t, workA))
	}
	want("its poll", "GET", list+"?protocol=2", g.credA, "", 200, `"active":[]`)
	want("its poll with a slash", "GET", list+"/", g.credA, "", 200, `"count":0`)
	g.cached.Store(true)
	want("its poll while the key still counts", "GET", list+"?protocol=2", g.credA, "", 200, `"active":[]`)
	g.cached.Store(false)
	if g.status(t, workA) != store.StatusQueued {
		t.Errorf("a removed machine got the build again: %s", g.status(t, workA))
	}

	// That is all that its key is good for, and it is good for nobody else.
	want("the poll of another one in its name", "GET", list, strings.Replace(g.credB, provB, provA, 1), "", 401, "")
	want("its poll in the name of another one", "GET", "/v1/providers/"+provB+"/assigned-workloads", g.credA, "", 403, "")
	for _, c := range [][3]string{
		{"POST", list + "/" + attA + "/status", `{"status":"succeeded"}`},
		{"POST", list + "/" + attA + "/logs", `{}`},
		{"GET", list + "/" + attA + "/source", ""},
		{"PUT", list + "/" + attA + "/artifacts/App.ipa", "x"},
		{"POST", list, ""},
	} {
		want(c[0]+" "+c[1], c[0], c[1], g.credA, c[2], 401, "")
	}
	want("the other machine", "GET", "/v1/providers/"+provB+"/assigned-workloads?protocol=2", g.credB, "", 200, attB)
}

func TestRemovedMachine_LosesItsStream(t *testing.T) {
	g := startGuarded(t, svcToken)
	gone := removable(g)
	var h2c http.Protocols
	h2c.SetUnencryptedHTTP2(true)
	client := workloadsv1connect.NewWorkloadDispatchServiceClient(
		&http.Client{Transport: &http.Transport{Protocols: &h2c}}, g.url, connect.WithGRPC())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	open := func() (*connect.BidiStreamForClient[workloadsv1.DispatchFrame, workloadsv1.DispatchFrame], error) {
		s := client.Dispatch(ctx)
		s.RequestHeader().Set("Authorization", "Bearer "+g.credA)
		_ = s.Send(&workloadsv1.DispatchFrame{Frame: &workloadsv1.DispatchFrame_DaemonHello{
			DaemonHello: &workloadsv1.DaemonHello{ProviderId: &commonv1.UUID{Value: provA}},
		}})
		_, err := s.Receive() // the coordinator's hello
		return s, err
	}
	s, err := open()
	if err != nil {
		t.Fatal(err)
	}
	for g.disp.ConnectionByProviderID(provA) == nil && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	gone.Store(true)
	g.cached.Store(true) // its key counts for a minute more
	if code, body := g.call(t, "POST", "/internal/v1/providers/"+provA+"/release", svcToken, ""); code != 204 {
		t.Fatalf("release: %d %s", code, body)
	}
	if g.disp.ConnectionByProviderID(provA) != nil {
		t.Error("it still gets traffic")
	}
	if _, err := s.Receive(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("its stream: %v, want unauthenticated", err)
	}
	if _, err := open(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("a new stream: %v, want unauthenticated", err)
	}
	if g.disp.ConnectionByProviderID(provA) != nil {
		t.Error("the new stream gets traffic")
	}
}

// What an owner switches off on whatever device he has, his Mac hears with its next poll, once.
func TestSwitchOff(t *testing.T) {
	g := startGuarded(t, svcToken)
	const me, other = "33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444"
	g.disp.Trust = func(_ context.Context, id string) (dispatcher.Trust, error) {
		return dispatcher.Trust{OwnerUserID: map[string]string{provA: me, provB: other}[id]}, nil
	}
	off := func(mac, cred, by, platforms string, want int) {
		t.Helper()
		body := `{"by":"` + by + `","platforms":[` + platforms + `]}`
		if code, answer := g.call(t, "POST", "/internal/v1/providers/"+mac+"/switch-off", cred, body); code != want {
			t.Errorf("%s of %s by %s: %d %s, want %d", platforms, mac, by, code, answer, want)
		}
	}
	poll := func(mac, cred, says, want string) {
		t.Helper()
		code, answer := g.call(t, "GET", "/v1/providers/"+mac+"/assigned-workloads?protocol=2&platforms=ios,android"+says, cred, "")
		if has := strings.Contains(answer, "switch_off"); code != 200 || has != (want != "") || !strings.Contains(answer, want) {
			t.Errorf("poll%s: %d %s, want %s", says, code, answer, want)
		}
	}
	renews := func(want bool) {
		t.Helper()
		if _, answer := g.call(t, "GET", "/internal/v1/macs?owner="+me, svcToken, ""); strings.Contains(answer, `"renews":true`) != want {
			t.Errorf("%s, want renews %v", answer, want)
		}
	}
	off(provA, svcToken, me, `"ios"`, 404) // it has not asked for anything yet
	poll(provA, g.credA, "", "")
	off(provA, svcToken, me, `"ios"`, 409) // an older program
	poll(provA, g.credA, "&off_done=0", "")
	poll(provB, g.credB, "&off_done=0", "")
	renews(false)
	off(provA, g.credA, me, `"ios"`, 401)
	off(provA, "", me, `"ios"`, 401)
	off(provA, svcToken, other, `"ios"`, 404)
	off(provB, svcToken, me, `"ios"`, 404)
	off(provA, svcToken, "", `"ios"`, 400)
	off(provA, svcToken, me, ``, 400)
	off(provA, svcToken, me, `"ios","containers"`, 400)
	off("x", svcToken, me, `"ios"`, 400)
	poll(provA, g.credA, "", "")

	off(provA, svcToken, me, `"ios"`, 204)
	renews(true)
	poll(provB, g.credB, "", "")
	poll(provA, g.credA, "", `"switch_off":{"order":1,"platforms":["ios"]}`)
	// Before it has done that, he switches off the other one too.
	off(provA, svcToken, me, `"android"`, 204)
	poll(provA, g.credA, "", `"switch_off":{"order":2,"platforms":["android","ios"]}`)
	poll(provA, g.credA, "&off_done=2&renews=true", "")
	renews(true)
	poll(provA, g.credA, "&off_done=2", "")
	renews(false)
	// It was switched on again at the Mac, and off once more: only that counts.
	off(provA, svcToken, me, `"android"`, 204)
	poll(provA, g.credA, "&off_done=2", `"switch_off":{"order":3,"platforms":["android"]}`)
	poll(provA, g.credA, "&off_done=3", "")
	// Its owner has put it up anew, with a yes. What he switched off before does not count.
	poll(provA, g.credA, "&off_done=0", "")

	// Why it cannot get another image is told too: it may have none for the iPhone.
	poll(provA, g.credA, "&off_done=3&cannot_fetch=too+little+space", "")
	if _, answer := g.call(t, "GET", "/internal/v1/macs?owner="+me, svcToken, ""); !strings.Contains(answer, `"cannot_fetch":"too little space"`) || !strings.Contains(answer, `"hears":true`) {
		t.Errorf("macs: %s", answer)
	}

	poll(provA, g.credA, "&off_done=3&runner=native", "")
	off(provA, svcToken, me, `"ios"`, 409)
}

func TestMacsOfAnOwner(t *testing.T) {
	g := startGuarded(t, svcToken)
	const me, other = "33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444"
	g.disp.Trust = func(_ context.Context, id string) (dispatcher.Trust, error) {
		return dispatcher.Trust{OwnerUserID: map[string]string{provA: me, provB: other}[id]}, nil
	}
	ask := func(query, cred string, code int, body string) {
		t.Helper()
		if got, answer := g.call(t, "GET", "/internal/v1/macs"+query, cred, ""); got != code || body != "" && strings.TrimSpace(answer) != body {
			t.Errorf("%s: %d %s, want %d %s", query, got, answer, code, body)
		}
	}
	ask("?owner="+me, svcToken, 200, `{"macs":[]}`)
	for id, cred := range map[string]string{provA: g.credA, provB: g.credB} {
		if code, body := g.call(t, "GET", "/v1/providers/"+id+"/assigned-workloads?protocol=2&cannot_build=preparing:%20makes%20its%20image", cred, ""); code != 200 {
			t.Fatalf("poll: %d %s", code, body)
		}
	}
	ask("?owner="+strings.ToUpper(me), svcToken, 200, `{"macs":[{"provider_id":"`+provA+`","cannot_build":"preparing: makes its image"}]}`)
	ask("", svcToken, 400, "")
	ask("?owner="+me, "", 401, "")
	ask("?owner="+me, g.credA, 401, "")

	// It says that all is right, and still nothing can come: its owner reads why.
	if err := g.store.CreateWorkload(context.Background(), &store.Workload{
		Type: store.TypeIOSBuild, Status: store.StatusSucceeded, SubmittedAt: time.Now(), IOSBuild: &store.IOSBuildSpec{TartImage: "x"},
	}); err != nil {
		t.Fatal(err)
	}
	for query, why := range map[string]string{
		"images=x&cannot_start=x": "no virtual machine starts on it with an image that it has; its program tries again by itself",
		"images=x":                "",
	} {
		if code, body := g.call(t, "GET", "/v1/providers/"+provA+"/assigned-workloads?protocol=2&runner=tart&cannot_fetch=no%20space&"+query, g.credA, ""); code != 200 {
			t.Fatalf("poll: %d %s", code, body)
		}
		ask("?owner="+me, svcToken, 200, `{"macs":[{"provider_id":"`+provA+`","cannot_build":"`+why+`","cannot_fetch":"no space"}]}`)
	}
}

package server

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// The owner pauses his machine from any device, and only he: the machine hears it with the answer
// to its next heartbeat, and the services that give work and connections read it at once. A pause that
// he makes at the machine itself holds for new connections in the same way.
func TestOwnerPausesAMachine(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	id, cred := pair(t, base, st, "mac")
	url := base + "/internal/v1/providers/" + id
	pause := func(when, token, body string, want int) {
		t.Helper()
		if code, answer := call(t, http.MethodPost, url+"/pause", token, body); code != want {
			t.Errorf("%s: %d %s, want %d", when, code, answer, want)
		}
	}
	by := func(who, on string) string { return `{"by":"` + who + `","on":` + on + `}` }

	client := providersv1connect.NewSchedulingServiceClient(&http.Client{Transport: &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
	}}, base, connect.WithGRPC())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream := client.StreamHeartbeats(ctx)
	defer func() { _ = stream.CloseRequest() }()
	stream.RequestHeader().Set("Authorization", "Bearer "+cred)
	// given is whether vpn-svc may give it a new connection.
	given := func(when string, want bool) {
		t.Helper()
		if _, body := call(t, http.MethodGet, url+"/public-key", svcToken, ""); strings.Contains(body, `"held":true`) == want {
			t.Errorf("%s: vpn-svc reads %s, want new connections %v", when, body, want)
		}
	}
	// hears is one heartbeat of the program with its state, and what it is told.
	hears := func(when string, state providersv1.SchedulerState, paused, byOwner bool) {
		t.Helper()
		if err := stream.Send(&providersv1.Heartbeat{ProviderId: &commonv1.UUID{Value: id}, State: state}); err != nil {
			t.Fatal(err)
		}
		ack, err := stream.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if ack.GetOperationsPause() != paused || ack.GetPausedByOwner() != byOwner {
			t.Errorf("%s: the machine hears %v, want paused %v, by its owner %v", when, ack, paused, byOwner)
		}
	}
	says := func(when string, state providersv1.SchedulerState, want bool) {
		t.Helper()
		hears(when, state, want, want)
		if _, body := call(t, http.MethodGet, url+"/build-trust", svcToken, ""); strings.Contains(body, `"paused":true`) != want {
			t.Errorf("%s: workloads-svc reads %s, want paused %v", when, body, want)
		}
		if _, body := call(t, http.MethodGet, base+"/internal/v1/programs?owner="+owner, svcToken, ""); strings.Contains(body, `"paused_at"`) != want {
			t.Errorf("%s: its owner reads %s, want paused %v", when, body, want)
		}
		given(when, !want && state == providersv1.SchedulerState_SCHEDULER_STATE_ACTIVE)
	}
	const active = providersv1.SchedulerState_SCHEDULER_STATE_ACTIVE
	says("at first", active, false)

	pause("nobody", "", by(owner, "true"), http.StatusUnauthorized)
	pause("the program itself", cred, by(owner, "true"), http.StatusUnauthorized)
	pause("somebody else", svcToken, by(stranger, "true"), http.StatusNotFound)
	pause("nothing said", svcToken, `{"by":"`+owner+`"}`, http.StatusBadRequest)
	pause("no name", svcToken, `{"on":true}`, http.StatusBadRequest)
	says("still", active, false)

	pause("the owner", svcToken, by(owner, "true"), http.StatusNoContent)
	given("before the machine has heard of it", false)
	says("paused", active, true)
	says("and it goes on", providersv1.SchedulerState_SCHEDULER_STATE_PAUSED_OPERATIONS, true)
	pause("somebody else takes it back", svcToken, by(stranger, "false"), http.StatusNotFound)
	says("not by him", active, true)

	// A version that a machine must have reaches it all the same.
	order := `{"by":"88888888-8888-4888-8888-888888888888","reason":"a fault","version":"0.1.8","way":"must","share":0,"machines":["` + id +
		`"],"what":"Safer.","due":"` + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339) + `","now":true}`
	if code, body := call(t, http.MethodPost, base+"/internal/v1/programs/orders", svcToken, order); code != http.StatusOK {
		t.Fatalf("the order: %d %s", code, body)
	}
	if code, body := call(t, http.MethodPost, base+"/api/v1/providers/"+id+"/program", cred, `{"version":"0.1.7","can":true,"state":"current"}`); code != http.StatusOK ||
		!strings.Contains(body, `"version":"0.1.8"`) || !strings.Contains(body, `"now":true`) {
		t.Errorf("a paused machine hears of its version: %d %s", code, body)
	}
	if _, body := call(t, http.MethodGet, url+"/build-trust", svcToken, ""); !strings.Contains(body, `"must_have":"0.1.8"`) {
		t.Errorf("both hold for a paused machine: %s", body)
	}

	// Somebody has also paused it at the machine itself. The website takes back only its own pause,
	// and has no word that would end the other one: see handle_operations_pause_leaves_the_manual_one
	// in daemon/crates/scheduler.
	pause("he takes it back", svcToken, by(owner, "false"), http.StatusNoContent)
	given("from that moment on", true)
	says("it goes on", providersv1.SchedulerState_SCHEDULER_STATE_UNSPECIFIED, false)
	state, err := client.GetCurrentState(ctx, service(&providersv1.GetCurrentStateRequest{ProviderId: &commonv1.UUID{Value: id}}))
	if err != nil || state.Msg.GetState() != providersv1.SchedulerState_SCHEDULER_STATE_UNSPECIFIED {
		t.Errorf("the pause at the machine: %v, %v", state, err)
	}
	says("that one is over too", active, false)

	// An administrator stops it. It takes nothing new then either, but what is open there stays: its owner has not asked for it back.
	stop := func(on string) {
		t.Helper()
		if code, body := call(t, http.MethodPut, url+"/stop", svcToken, `{"stopped":`+on+`,"by":"`+stranger+`","reason":"why"}`); code != http.StatusOK {
			t.Fatalf("the stop: %d %s", code, body)
		}
	}
	stop("true")
	hears("stopped", active, true, false)
	pause("its owner too", svcToken, by(owner, "true"), http.StatusNoContent)
	hears("stopped and paused", active, true, true)
	pause("he takes that back", svcToken, by(owner, "false"), http.StatusNoContent)
	hears("still stopped", active, true, false)
	stop("false")
	says("it works again", active, false)

	// ioGrid stops it: that is above both.
	if err := st.DeactivateProvider(context.Background(), id, "test"); err != nil {
		t.Fatal(err)
	}
	pause("he pauses a stopped one", svcToken, by(owner, "true"), http.StatusNoContent)
	pause("and takes that back", svcToken, by(owner, "false"), http.StatusNoContent)
	if p, err := st.GetProvider(context.Background(), id); err != nil || p.Status != store.StatusDeactivated {
		t.Errorf("it was stopped: %+v, %v", p, err)
	}
	if code, _ := call(t, http.MethodGet, url+"/public-key", svcToken, ""); code != http.StatusNotFound {
		t.Errorf("a stopped machine is let in: %d", code)
	}
}

func service[T any](msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+svcToken)
	return req
}

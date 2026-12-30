package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// setUpAgain gives the machine to another key, as a pairing with the same mark does.
func setUpAgain(t *testing.T, st store.Store, id string, mark string) *store.Provider {
	t.Helper()
	ctx := context.Background()
	p := &store.Provider{DisplayName: "mac", PublicKey: []byte("another key"), Hardware: store.ReadHardwareMark(mark)}
	tok, err := st.IssuePairingToken(ctx, owner, "", time.Minute)
	if err == nil {
		err = st.Pair(ctx, tok, p)
	}
	if err != nil || p.ID != id {
		t.Fatalf("set up again: %+v, %v", p, err)
	}
	return p
}

// The credential of the program from before ends with the pairing, also for a stream that is open.
func TestSetUpAgain_TheOldKeyEnds(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	mark := strings.Repeat("c4", 32)
	id, cred := pair(t, base, st, "mac")
	now, err := st.GetProvider(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	// It has its mark since a pairing with a new version, and was not heard since.
	tok, err := st.IssuePairingToken(context.Background(), owner, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Pair(context.Background(), tok, &store.Provider{DisplayName: "mac", PublicKey: now.PublicKey, Hardware: store.ReadHardwareMark(mark)}); err != nil {
		t.Fatal(err)
	}

	var h2 http.Protocols
	h2.SetUnencryptedHTTP2(true)
	client := providersv1connect.NewSchedulingServiceClient(&http.Client{Transport: &http.Transport{Protocols: &h2}}, base, connect.WithGRPC())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream := client.StreamHeartbeats(ctx)
	defer func() { _ = stream.CloseRequest() }()
	stream.RequestHeader().Set("Authorization", "Bearer "+cred)
	beat := func() error {
		if err := stream.Send(&providersv1.Heartbeat{ProviderId: &commonv1.UUID{Value: id}}); err != nil {
			return err
		}
		_, err := stream.Receive()
		return err
	}
	if err := beat(); err != nil {
		t.Fatal(err)
	}
	p, err := st.GetProvider(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateLastSeen(ctx, id, p.PublicKey, time.Now().UTC().Add(-time.Minute)); err != nil { // it sleeps
		t.Fatal(err)
	}
	url := base + "/internal/v1/providers/" + id + "/build-trust"
	if _, body := call(t, http.MethodGet, url, svcToken, ""); strings.Contains(body, "set_up_at") {
		t.Errorf("before: %s", body)
	}
	again := setUpAgain(t, st, id, mark)

	if err := beat(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Errorf("its open stream: %v", err)
	}
	if code, _ := call(t, http.MethodPost, base+"/api/v1/providers/"+id+"/capabilities", cred, `{"ios_build_enabled":true}`); code != http.StatusUnauthorized {
		t.Errorf("its report: %d, want 401", code)
	}
	if got, err := st.GetProvider(ctx, id); err != nil || !got.LastSeenAt.Equal(again.LastSeenAt) || got.Capabilities.IOSBuildEnabled {
		t.Errorf("it has written: %+v, %v", got, err)
	}
	if _, body := call(t, http.MethodGet, url, svcToken, ""); !strings.Contains(body, `"set_up_at":"`) {
		t.Errorf("workloads-svc does not read it: %s", body)
	}
}

func TestOwnerIsAskedWhetherItIsTheSame(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	old, _ := pair(t, base, st, "studio")
	p, err := st.GetProvider(context.Background(), old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateLastSeen(context.Background(), old, p.PublicKey, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	id, cred := pair(t, base, st, "studio")
	asked := func() *sameAs {
		t.Helper()
		_, body := call(t, http.MethodGet, base+"/internal/v1/programs?owner="+owner, svcToken, "")
		var out ProgramsView
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		for _, m := range out.Machines {
			if m.ProviderID == id {
				return m.SameAs
			}
		}
		t.Fatalf("it is not there: %s", body)
		return nil
	}
	answer := func(when, path, token, body string, want int, code string) {
		t.Helper()
		if got, text := call(t, http.MethodPost, base+"/internal/v1/providers/"+path, token, body); got != want || !strings.Contains(text, code) {
			t.Errorf("%s: %d %s, want %d %s", when, got, text, want, code)
		}
	}
	yes := func(by string) string { return `{"by":"` + by + `","same_as":"` + id + `"}` }
	if q := asked(); q == nil || q.ID != old || q.Name != "studio" || time.Since(q.SeenAt) < 50*time.Minute {
		t.Fatalf("the question: %+v", q)
	}
	answer("nobody", id+"/other-computer", "", `{"by":"`+owner+`"}`, http.StatusUnauthorized, "")
	answer("the program itself", id+"/other-computer", cred, `{"by":"`+owner+`"}`, http.StatusUnauthorized, "")
	answer("without a name", id+"/other-computer", svcToken, `{}`, http.StatusBadRequest, "invalid_argument")
	answer("a stranger", id+"/other-computer", svcToken, `{"by":"`+stranger+`"}`, http.StatusNotFound, "not_found")
	answer("a stranger says yes", old+"/removal", svcToken, yes(stranger), http.StatusNotFound, "not_found")
	if asked() == nil {
		t.Fatal("somebody else has answered")
	}
	// It is heard again: a yes from a page that was open does not throw it out.
	if _, err := st.UpdateLastSeen(context.Background(), old, p.PublicKey, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	answer("it is at work", old+"/removal", svcToken, yes(owner), http.StatusConflict, "still_at_work")
	if _, err := st.UpdateLastSeen(context.Background(), old, p.PublicKey, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	answer("the owner", old+"/removal", svcToken, yes(owner), http.StatusNoContent, "")
	if asked() != nil {
		t.Error("he is asked again")
	}
	if p, err := st.GetProvider(context.Background(), id); err != nil || p.DisplayName != "studio" {
		t.Errorf("its name: %+v, %v", p, err)
	}
}

package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/go-chi/chi/v5"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1/providersv1connect"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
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
	if _, err := st.UpdateLastSeen(ctx, id, p.PublicKey, time.Now().UTC().Add(-time.Minute), false); err != nil { // it sleeps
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

// The first beat of a stream comes after the machine was set up again. The credential was still good when it was opened.
func TestSetUpAgain_BeforeTheFirstBeat(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	mark, ctx := strings.Repeat("c5", 32), context.Background()
	id, cred := pair(t, base, st, "mac")
	p, err := st.GetProvider(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.IssuePairingToken(ctx, owner, "", time.Minute)
	if err == nil {
		err = st.Pair(ctx, tok, &store.Provider{DisplayName: "mac", PublicKey: p.PublicKey, Hardware: store.ReadHardwareMark(mark)})
	}
	if err == nil {
		_, err = st.UpdateLastSeen(ctx, id, p.PublicKey, time.Now().UTC().Add(-time.Hour), false)
	}
	if err != nil {
		t.Fatal(err)
	}
	var h2 http.Protocols
	h2.SetUnencryptedHTTP2(true)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stream := providersv1connect.NewSchedulingServiceClient(&http.Client{Transport: &http.Transport{Protocols: &h2}}, base, connect.WithGRPC()).StreamHeartbeats(ctx)
	defer func() { _ = stream.CloseRequest() }()
	stream.RequestHeader().Set("Authorization", "Bearer "+cred)
	if err := stream.Send(nil); err != nil { // only the headers
		t.Fatal(err)
	}
	// Nothing says from outside that it is open now. If it was not, the answer below is another one.
	time.Sleep(time.Second)
	again := setUpAgain(t, st, id, mark)
	_ = stream.Send(&providersv1.Heartbeat{ProviderId: &commonv1.UUID{Value: id}})
	if _, err := stream.Receive(); connect.CodeOf(err) != connect.CodeUnauthenticated || !strings.Contains(err.Error(), "set up again") {
		t.Errorf("the first beat of the program from before: %v", err)
	}
	if now, err := st.GetProvider(ctx, id); err != nil || !now.LastSeenAt.Equal(again.LastSeenAt) {
		t.Errorf("it counts as heard: %+v, %v", now, err)
	}
}

// What the other services read of a machine that was trusted and set up again: billing-svc pays what was earned until
// then, and build-gateway keeps the links.
func TestSetUpAgain_WhatWasDoneStaysGood(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	mark, ctx := store.ReadHardwareMark(strings.Repeat("c6", 32)), context.Background()
	tok, err := st.IssuePairingToken(ctx, owner, "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p := &store.Provider{DisplayName: "mac", PublicKey: []byte("a key"), Hardware: mark}
	if err := st.Pair(ctx, tok, p); err != nil {
		t.Fatal(err)
	}
	url := base + "/internal/v1/providers/" + p.ID + "/build-trust"
	read := func() (out buildTrust) {
		t.Helper()
		code, body := call(t, http.MethodGet, url, svcToken, "")
		if err := json.Unmarshal([]byte(body), &out); code != http.StatusOK || err != nil {
			t.Fatalf("%d %s", code, body)
		}
		return out
	}
	trusted, err := st.SetBuildTrust(ctx, p.ID, true, stranger, "looked at it", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(); !got.Earns || got.EarnedUntil != nil || got.TrustedBefore != nil {
		t.Errorf("before: %+v", got)
	}
	again := setUpAgain(t, st, p.ID, strings.Repeat("c6", 32))
	got := read()
	if got.Trusted || got.TrustedAt != nil || got.Earns || got.EarnedUntil == nil || !got.EarnedUntil.Equal(again.SetUpAt) ||
		len(got.TrustedBefore) != 1 || !got.TrustedBefore[0].From.Equal(trusted.BuildTrust.At) || !got.TrustedBefore[0].Until.Equal(again.SetUpAt) {
		t.Errorf("after it was set up again: %+v", got)
	}

	// The next yes names what somebody has looked at, with a time that we have said.
	yes := func(looked string) (int, string) {
		t.Helper()
		return call(t, http.MethodPut, url, svcToken, `{"trusted":true,"by":"`+stranger+`","reason":"looked again"`+looked+`}`)
	}
	for _, looked := range []string{"", `,"looked_at":"` + time.Now().UTC().Format(time.RFC3339Nano) + `"`} {
		if code, body := yes(looked); code != http.StatusConflict || !strings.Contains(body, `"set_up_again"`) || read().Trusted {
			t.Errorf("a yes with %q: %d %s", looked, code, body)
		}
	}
	if code, body := yes(`,"looked_at":"yesterday"`); code != http.StatusBadRequest {
		t.Errorf("no time: %d %s", code, body)
	}
	at, err := got.SetUpAt.MarshalJSON() // as it stands in the answer
	if err != nil {
		t.Fatal(err)
	}
	if code, body := yes(`,"looked_at":` + string(at)); code != http.StatusOK || !read().Trusted {
		t.Errorf("a yes for the program that is there: %d %s", code, body)
	}
}

// Two copies of one disk have one mark and one name, and one of them sleeps while the other is set up. When it wakes,
// its key is refused, and that is what tells us that there are two: the owner reads it, and what to do.
func TestTheOldKeyComesAgain(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	mark, ctx := strings.Repeat("c5", 32), context.Background()
	id, cred := pair(t, base, st, "mac")
	p, err := st.GetProvider(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := st.IssuePairingToken(ctx, owner, "", time.Minute)
	if err == nil {
		err = st.Pair(ctx, tok, &store.Provider{DisplayName: "mac", PublicKey: p.PublicKey, Hardware: store.ReadHardwareMark(mark)})
	}
	if err != nil {
		t.Fatal(err)
	}
	setUpAgain(t, st, id, mark)

	// The same store under a clock that goes ahead.
	var ahead time.Duration
	r := chi.NewRouter()
	MountGuarded(Deps{Store: st, Released: releasedHere, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return time.Now().Add(ahead) }}, svcToken)(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	speaks := func(what, cred string) {
		t.Helper()
		if code, body := call(t, http.MethodPost, srv.URL+"/api/v1/providers/"+id+"/capabilities", cred, `{}`); code != http.StatusUnauthorized || strings.Contains(body, "second") {
			t.Errorf("%s: %d %s, want 401 and nothing more", what, code, body)
		}
	}
	reads := func(what string, want bool) {
		t.Helper()
		_, body := call(t, http.MethodGet, srv.URL+"/internal/v1/programs?owner="+owner, svcToken, "")
		if strings.Contains(body, "old_key_seen_at") != want {
			t.Errorf("%s: the owner reads of it: %v, want %v: %s", what, !want, want, body)
		}
	}
	speaks("the program from before while it ends", cred)
	reads("while it ends", false)
	ahead = 3 * time.Minute
	stranger, _ := newKey(t)
	forged, err := providerauth.Token(id, stranger)
	if err != nil {
		t.Fatal(err)
	}
	speaks("a key that it never had", forged)
	speaks("no credential", "iogridp1."+id+".00")
	reads("after a forged one", false)
	speaks("the second computer", cred)
	reads("after the second computer", true)
}

func TestOwnerReadsOfASecondComputerForADay(t *testing.T) {
	now := time.Now()
	for ago, want := range map[time.Duration]bool{0: true, 23 * time.Hour: true, 25 * time.Hour: false} {
		if got := viewOf(nil, store.Program{OldKeySeenAt: now.Add(-ago)}, now).OldKeySeenAt != nil; got != want {
			t.Errorf("%v later: %v, want %v", ago, got, want)
		}
	}
	if viewOf(nil, store.Program{}, now).OldKeySeenAt != nil {
		t.Error("there never was one")
	}
}

func TestOwnerIsAskedWhetherItIsTheSame(t *testing.T) {
	base, st := startGuarded(t, svcToken)
	old, _ := pair(t, base, st, "studio")
	p, err := st.GetProvider(context.Background(), old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateLastSeen(context.Background(), old, p.PublicKey, time.Now().UTC().Add(-time.Hour), false); err != nil {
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
	if _, err := st.UpdateLastSeen(context.Background(), old, p.PublicKey, time.Now().UTC(), false); err != nil {
		t.Fatal(err)
	}
	answer("it is at work", old+"/removal", svcToken, yes(owner), http.StatusConflict, "still_at_work")
	if _, err := st.UpdateLastSeen(context.Background(), old, p.PublicKey, time.Now().UTC().Add(-time.Hour), false); err != nil {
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

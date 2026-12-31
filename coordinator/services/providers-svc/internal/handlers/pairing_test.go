package handlers

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

// issueFor returns a fresh token of owner and its pairing id.
func issueFor(t *testing.T, h *RegistrationHandler, owner string) (token, id string) {
	t.Helper()
	resp, err := h.IssuePairingToken(context.Background(), connect.NewRequest(&providersv1.IssuePairingTokenRequest{
		OwnerUserId: &commonv1.UUID{Value: owner},
	}))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return resp.Msg.GetPairingToken(), resp.Msg.GetPairingId()
}

func pairWith(h *RegistrationHandler, token string, key []byte, name string) (*providersv1.Provider, error) {
	resp, err := h.PairDaemon(context.Background(), connect.NewRequest(&providersv1.PairDaemonRequest{
		PairingToken: token, DaemonPublicKey: key, DisplayName: name,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetProvider(), nil
}

func getPairing(h *RegistrationHandler, owner, id string) (*providersv1.GetPairingResponse, error) {
	resp, err := h.GetPairing(context.Background(), connect.NewRequest(&providersv1.GetPairingRequest{
		OwnerUserId: &commonv1.UUID{Value: owner}, PairingId: id,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// What the page that shows the command asks for: unused, used by a machine,
// that machine is online. With a machine that is new and with one that was
// online a moment ago.
func TestGetPairing_FollowsTheToken(t *testing.T) {
	h := newTestHandler(t)
	key := newDaemonPubKey(t)
	for _, name := range []string{"a new machine", "a machine that is online"} {
		t.Run(name, func(t *testing.T) {
			token, id := issueFor(t, h, "owner-1")
			if id == "" || id == token {
				t.Fatalf("pairing id %q", id)
			}
			got, err := getPairing(h, "owner-1", id)
			if err != nil || got.GetProvider() != nil || got.GetOnline() || !got.GetExpiresAt().AsTime().After(time.Now()) {
				t.Fatalf("unused: %v, %v", got, err)
			}

			p, err := pairWith(h, token, key, "laptop")
			if err != nil {
				t.Fatal(err)
			}
			got, err = getPairing(h, "owner-1", id)
			if err != nil || got.GetProvider().GetId().GetValue() != p.GetId().GetValue() || got.GetOnline() {
				t.Fatalf("paired: %v, %v", got, err)
			}

			stored, err := h.Store.GetProvider(context.Background(), p.GetId().GetValue())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.Store.UpdateLastSeen(context.Background(), stored.ID, stored.PublicKey, time.Now().Add(time.Second), false); err != nil {
				t.Fatal(err)
			}
			if got, err = getPairing(h, "owner-1", id); err != nil || !got.GetOnline() {
				t.Fatalf("after a heartbeat: %v, %v", got, err)
			}
		})
	}
}

func TestGetPairing_Refusals(t *testing.T) {
	h := newTestHandler(t)
	_, id := issueFor(t, h, "owner-1")
	for name, c := range map[string]struct {
		owner, id string
		want      connect.Code
	}{
		"somebody else's": {"owner-2", id, connect.CodeNotFound},
		"unknown":         {"owner-1", "no-such-id", connect.CodeNotFound},
		"no owner":        {"", id, connect.CodeInvalidArgument},
		"no id":           {"owner-1", "", connect.CodeInvalidArgument},
	} {
		if _, err := getPairing(h, c.owner, c.id); connect.CodeOf(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
}

// Two machines with one host name are two machines (#327 took the second for a
// reinstall of the first and overwrote its key). The key is the identity: the
// same key under another host name is the same machine (#502).
func TestPairDaemon_TheKeyIsTheMachine(t *testing.T) {
	h := newTestHandler(t)
	pair := func(key []byte, name string) *providersv1.Provider {
		t.Helper()
		token, _ := issueFor(t, h, "owner-1")
		p, err := pairWith(h, token, key, name)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	keyA, keyB := newDaemonPubKey(t), newDaemonPubKey(t)
	a, b := pair(keyA, "raspberrypi"), pair(keyB, "raspberrypi")
	if a.GetId().GetValue() == b.GetId().GetValue() {
		t.Fatal("the second machine took the place of the first")
	}
	if a.GetDisplayName() != "raspberrypi" || b.GetDisplayName() != "raspberrypi (2)" {
		t.Errorf("names %q and %q", a.GetDisplayName(), b.GetDisplayName())
	}
	stored, err := h.Store.GetProvider(context.Background(), a.GetId().GetValue())
	if err != nil || string(stored.PublicKey) != string(keyA) {
		t.Errorf("the key of the first machine has changed (%v)", err)
	}

	renamed := pair(keyA, "attic")
	if renamed.GetId().GetValue() != a.GetId().GetValue() || renamed.GetDisplayName() != "attic" {
		t.Errorf("the first machine under a new name: %v", renamed)
	}
	if noName := pair(newDaemonPubKey(t), ""); noName.GetDisplayName() != "provider-owner-1" {
		t.Errorf("without a host name it is called %q", noName.GetDisplayName())
	}
	rows, _, err := h.Store.ListProviders(context.Background(), store.ListOptions{OwnerUserID: "owner-1"})
	if err != nil || len(rows) != 3 {
		t.Errorf("%d machines, want 3 (%v)", len(rows), err)
	}
}

// Pairing again must not lift a suspension.
func TestPairDaemon_RefusesABlockedMachine(t *testing.T) {
	h := newTestHandler(t)
	key := newDaemonPubKey(t)
	token, _ := issueFor(t, h, "owner-1")
	p, err := pairWith(h, token, key, "laptop")
	if err != nil {
		t.Fatal(err)
	}
	id := p.GetId().GetValue()
	if err := h.Store.DeactivateProvider(context.Background(), id, "test"); err != nil {
		t.Fatal(err)
	}
	token, pairingID := issueFor(t, h, "owner-1")
	if _, err := pairWith(h, token, key, "laptop"); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("%v, want FailedPrecondition", err)
	}
	if got, err := h.Store.GetProvider(context.Background(), id); err != nil || got.Status != store.StatusDeactivated {
		t.Errorf("the machine is %s now (%v)", got.Status, err)
	}
	if got, err := getPairing(h, "owner-1", pairingID); err != nil || got.GetProvider() != nil {
		t.Errorf("the token counts as used: %v, %v", got, err)
	}
}

func TestPairDaemon_ABadKeyLeavesTheToken(t *testing.T) {
	h := newTestHandler(t)
	token, _ := issueFor(t, h, "owner-1")
	if _, err := pairWith(h, token, []byte("no key"), "laptop"); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("%v, want InvalidArgument", err)
	}
	if _, err := pairWith(h, token, newDaemonPubKey(t), "laptop"); err != nil {
		t.Errorf("the token after that: %v", err)
	}
}

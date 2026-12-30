// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

func TestBell(t *testing.T) {
	b, id := newBell(), uuid.New()
	if b.ring(id) {
		t.Error("nobody waits, and the bell says that somebody did")
	}
	one, stopOne := b.listen(id)
	two, stopTwo := b.listen(id)
	other, stopOther := b.listen(uuid.New())
	stopTwo()
	if !b.ring(id) {
		t.Error("somebody waits, and the bell says that nobody did")
	}
	select {
	case <-one:
	default:
		t.Error("whoever waits was not woken")
	}
	select {
	case <-two:
		t.Error("whoever had gone was woken")
	case <-other:
		t.Error("whoever waits for somebody else was woken")
	default:
	}
	stopOne()
	stopOther()
	if len(b.waiting) != 0 {
		t.Errorf("%d are left behind", len(b.waiting))
	}
}

func TestWaitHasAnEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if wait(t.Context(), make(chan struct{}), newPhoneHold) || time.Since(start) != newPhoneHold {
			t.Errorf("waited %v, want %v", time.Since(start), newPhoneHold)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start = time.Now()
		if wait(ctx, make(chan struct{}), newPhoneHold) || time.Since(start) != time.Second {
			t.Errorf("waited %v for a caller who had gone after a second", time.Since(start))
		}
	})
}

// The question of a provider is open when a phone comes: it hears of the phone at once, and the phone hears where to
// knock only when the provider has let it in.
func TestNewPhoneIsHeardAtOnce(t *testing.T) {
	st := store.NewMemory()
	srv := mountMobile(t, st, nil)
	provider := seedReadyProvider(t, st, "us-east-1")

	letIn := make(chan time.Time, 1)
	go func() {
		defer close(letIn)
		resp, err := http.Get(srv.URL + "/v1/vpn/providers/" + provider.String() + "/assigned-sessions")
		if err != nil {
			return
		}
		defer resp.Body.Close()
		var heard struct {
			Sessions []struct {
				ID string `json:"session_id"`
			} `json:"sessions"`
		}
		if json.NewDecoder(resp.Body).Decode(&heard) != nil || len(heard.Sessions) != 1 {
			return
		}
		time.Sleep(200 * time.Millisecond) // the provider works
		letIn <- time.Now()
		if resp, err := http.Post(srv.URL+"/v1/vpn/sessions/"+heard.Sessions[0].ID+"/bind-provider", "application/json", strings.NewReader(`{"provider_wg_public_key":"k"}`)); err == nil {
			resp.Body.Close()
		}
	}()
	time.Sleep(200 * time.Millisecond) // the question is open

	start := time.Now()
	resp, body := postMobile(t, srv.URL, map[string]interface{}{
		"customer_id": uuid.NewString(), "region": "us-east-1", "client_public_key": "phone",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	at, ok := <-letIn
	if !ok {
		t.Fatal("the provider did not hear of the phone")
	}
	if now := time.Now(); now.Before(at) || now.Sub(start) > letInHold {
		t.Errorf("the phone had its answer after %v, the provider let it in after %v", now.Sub(start), at.Sub(start))
	}
}

// A provider that does not ask right now costs the phone no time.
func TestPhoneDoesNotWaitForAProviderThatDoesNotAsk(t *testing.T) {
	st := store.NewMemory()
	srv := mountMobile(t, st, nil)
	seedReadyProvider(t, st, "us-east-1")
	start := time.Now()
	resp, body := postMobile(t, srv.URL, map[string]interface{}{
		"customer_id": uuid.NewString(), "region": "us-east-1", "client_public_key": "phone",
	}, nil)
	if resp.StatusCode != http.StatusCreated || time.Since(start) > letInHold/2 {
		t.Errorf("status %d after %v: %s", resp.StatusCode, time.Since(start), body)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later
package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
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
		"customer_id": uuid.NewString(), "region": "us-east-1", "client_public_key": "cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=",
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
		"customer_id": uuid.NewString(), "region": "us-east-1", "client_public_key": "cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=",
	}, nil)
	if resp.StatusCode != http.StatusCreated || time.Since(start) > letInHold/2 {
		t.Errorf("status %d after %v: %s", resp.StatusCode, time.Since(start), body)
	}
}

// The second key of a connection (ADR 0025): the question of the phone goes to the provider and the answer comes back
// within the same call. A provider that knows none, or that is late, costs a moment and nothing else.
func TestTheSecondKeyGoesThroughOnce(t *testing.T) {
	ask := base64.StdEncoding.EncodeToString(make([]byte, 1184))
	answer := base64.StdEncoding.EncodeToString(make([]byte, 1088))
	for _, c := range []struct {
		name, answer string
		late         time.Duration
		bound        int
		want         string
	}{
		{"a provider that answers", answer, 0, 200, answer},
		{"one that has no second key", "", 0, 200, ""},
		{"one that is late", answer, secondKeyHold + 300*time.Millisecond, 500, ""},
		{"one that answers with something else", "bm90aGluZw==", 0, 400, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			st := store.NewMemory()
			srv := mountMobile(t, st, nil)
			provider := seedReadyProvider(t, st, "us-east-1")
			heard := make(chan string, 1)
			go func() {
				defer close(heard)
				resp, err := http.Get(srv.URL + "/v1/vpn/providers/" + provider.String() + "/assigned-sessions")
				if err != nil {
					return
				}
				defer resp.Body.Close()
				var list struct {
					Sessions []struct {
						ID  string `json:"session_id"`
						Ask string `json:"mlkem768_key"`
					} `json:"sessions"`
				}
				if json.NewDecoder(resp.Body).Decode(&list) != nil || len(list.Sessions) != 1 {
					return
				}
				time.Sleep(c.late)
				body := `{"provider_wg_public_key":"k","mlkem768_answer":"` + c.answer + `"}`
				resp, err = http.Post(srv.URL+"/v1/vpn/sessions/"+list.Sessions[0].ID+"/bind-provider", "application/json", strings.NewReader(body))
				if err != nil {
					return
				}
				resp.Body.Close()
				if resp.StatusCode/100 == c.bound/100 || (c.bound == 500 && resp.StatusCode >= 400) {
					heard <- list.Sessions[0].Ask
				}
			}()
			time.Sleep(200 * time.Millisecond) // the question is open
			resp, body := postMobile(t, srv.URL, map[string]interface{}{
				"customer_id": uuid.NewString(), "region": "us-east-1", "client_public_key": "cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=", "mlkem768_key": ask,
			}, nil)
			var way struct {
				Answer *string `json:"mlkem768_answer"`
			}
			if err := json.Unmarshal(body, &way); err != nil || resp.StatusCode != http.StatusCreated || way.Answer == nil || *way.Answer != c.want {
				t.Errorf("the phone has %d %s, %v", resp.StatusCode, body, err)
			}
			if got := <-heard; got != ask {
				t.Errorf("the provider had the question %.20q, or another end than %d", got, c.bound)
			}
		})
	}
	st := store.NewMemory()
	srv := mountMobile(t, st, nil)
	seedReadyProvider(t, st, "us-east-1")
	if resp, body := postMobile(t, srv.URL, map[string]interface{}{
		"customer_id": uuid.NewString(), "region": "us-east-1", "client_public_key": "cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=", "mlkem768_key": "bm90aGluZw==",
	}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a key that is none: %d %s", resp.StatusCode, body)
	}
}

// Two computers of one way (ADR 0026) compare what they have heard: nothing in it says that they have the same phone.
func TestAComputerDoesNotHearWhoItIs(t *testing.T) {
	st := store.NewMemory()
	srv := mountMobile(t, st, nil)
	customer := uuid.NewString()
	heard := map[string]string{}
	for region, key := range map[string]string{"us-east-1": "cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4=", "eu-west-1": "b3RoZXIuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4="} {
		provider := seedReadyProvider(t, st, region)
		resp, body := postMobile(t, srv.URL, map[string]interface{}{"customer_id": customer, "region": region, "client_public_key": key}, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("status %d: %s", resp.StatusCode, body)
		}
		for _, list := range []string{"assigned-sessions", "bound-sessions"} {
			answer, err := http.Get(srv.URL + "/v1/vpn/providers/" + provider.String() + "/" + list)
			if err != nil {
				t.Fatal(err)
			}
			text, err := io.ReadAll(answer.Body)
			answer.Body.Close()
			if err != nil || !strings.Contains(string(text), key) || strings.Contains(string(text), customer) {
				t.Errorf("%s of %s (%v): %s", list, region, err, text)
			}
			var rows struct {
				Sessions []struct {
					Customer string `json:"customer_id"`
				} `json:"sessions"`
			}
			if err := json.Unmarshal(text, &rows); err != nil || len(rows.Sessions) != 1 || rows.Sessions[0].Customer == "" {
				t.Fatalf("%v: a computer needs the field, also an older one: %s", err, text)
			}
			heard[rows.Sessions[0].Customer] = region
		}
	}
	if len(heard) != 2 {
		t.Errorf("both computers have heard %v", heard)
	}
}

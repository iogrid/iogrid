package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// written is the table of the stops, or an outage of it.
type written struct {
	all  map[uuid.UUID][]store.KeptStop
	down error
}

func (s *written) Of(_ context.Context, customer uuid.UUID) (*store.Stop, error) {
	if all := s.all[customer]; s.down == nil && len(all) > 0 && all[0].Ended == nil {
		return &all[0].Stop, nil
	}
	return nil, s.down
}

func (s *written) All(_ context.Context, customer uuid.UUID) ([]store.KeptStop, error) {
	return s.all[customer], s.down
}

func (s *written) Stop(ctx context.Context, customer, by uuid.UUID, reason string) (bool, error) {
	before, err := s.Lift(ctx, customer, by)
	if err == nil {
		s.all[customer] = slices.Insert(s.all[customer], 0, store.KeptStop{Stop: store.Stop{Reason: reason, At: time.Now()}, By: by})
	}
	return before, err
}

func (s *written) Lift(ctx context.Context, customer, by uuid.UUID) (bool, error) {
	is, err := s.Of(ctx, customer)
	if err != nil || is == nil {
		return false, err
	}
	now := time.Now()
	s.all[customer][0].Ended, s.all[customer][0].EndedBy = &now, &by
	return true, nil
}

const aPhoneKey = "cGhvbmUuLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4uLi4="

type door struct {
	name, method, path, header, key, body string
}

// doors are all ways in which a customer gets a connection, keeps one or adds to one. The session is from before the stop.
func (g guardedVPN) doors(key string) []door {
	const inBody, inHeader = "", "X-API-Key"
	return []door{
		{"a session", "POST", "/v1/vpn/sessions", inBody, "", `{"customer_id":"{customerID}","region":"us-east-1","api_key":"` + key + `"}`},
		{"a session of a phone", "POST", "/v1/vpn/sessions/mobile", inBody, "", `{"customer_id":"{customerID}","client_public_key":"` + aPhoneKey + `","api_key":"` + key + `"}`},
		{"a paid month", "POST", "/v1/vpn/months", inBody, "", `{"api_key":"` + key + `","secret":"` + aSecret + `"}`},
		{"an older session goes on", "POST", "/v1/vpn/sessions/{sessionID}/refresh", inHeader, key, `{"bytes_in":1}`},
		{"an older session gets another computer", "POST", "/v1/vpn/sessions/{sessionID}/failover", inHeader, key, `{}`},
		{"an older session gets a new key", "POST", "/v1/vpn/sessions/{sessionID}/bind-customer-wg-key", inHeader, key, `{"customer_wg_public_key":"` + aPhoneKey + `"}`},
		{"an older session gets an address", "PUT", "/v1/vpn/sessions/{sessionID}/confirm", inHeader, key, `{}`},
		{"an older session says that it lives", "POST", "/v1/vpn/sessions/{sessionID}/heartbeat", inHeader, key, `{}`},
	}
}

func (g guardedVPN) through(t *testing.T, d door) (int, map[string]any) {
	t.Helper()
	code, body := g.call(t, d.method, g.path(d.path), d.header, d.key, g.path(d.body))
	var said map[string]any
	_ = json.Unmarshal([]byte(body), &said)
	return code, said
}

func TestStopped_IsRefusedAtEveryDoorWithTheReason(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	const bearer, ada, bob = "Bearer " + svcToken, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	at := g.path("/v1/vpn/operator/stops/{customer}")
	if code, body := g.call(t, "PUT", at, "Authorization", bearer, `{"stopped":true,"by":"`+ada+`","reason":" Somebody sent spam with it. "}`); code != http.StatusOK || !strings.Contains(body, `"before":false`) {
		t.Fatalf("the stop: %d %s", code, body)
	}
	for _, d := range g.doors(keyOne) {
		code, said := g.through(t, d)
		if code != http.StatusForbidden || said["code"] != CodeStopped || said["message"] != "We have stopped this VPN: Somebody sent spam with it." {
			t.Errorf("%s: %d %v", d.name, code, said)
		}
	}
	if s, err := g.st.GetSession(t.Context(), g.session); err != nil || s.BytesIn != 0 || s.CustomerWgPublicKey != "customer-key" {
		t.Errorf("a refused call changed the session: %+v, %v", s, err)
	}
	if all, err := g.st.ListSessionsByCustomer(t.Context(), g.one); err != nil || len(all) != 1 {
		t.Errorf("%d sessions, %v: a refused call made one", len(all), err)
	}

	// He still reads what he has, with the reason, and can end his session.
	if code, body := g.call(t, "GET", g.path("/v1/vpn/customers/{customerID}/plan"), "X-API-Key", keyOne, ""); code != http.StatusOK || !strings.Contains(body, `"stopped":{"reason":"Somebody sent spam with it."`) {
		t.Errorf("the plan: %d %s", code, body)
	}
	if code, body := g.call(t, "POST", g.path("/v1/vpn/sessions/{sessionID}/terminate"), "X-API-Key", keyOne, `{}`); code >= 300 {
		t.Errorf("ending the session: %d %s", code, body)
	}

	// Nobody else is stopped.
	if code, body := g.call(t, "POST", "/v1/vpn/sessions", "", "", `{"customer_id":"`+g.two.String()+`","region":"us-east-1","api_key":"`+keyTwo+`"}`); code >= 300 {
		t.Errorf("another customer: %d %s", code, body)
	}

	if code, body := g.call(t, "GET", at, "Authorization", bearer, ""); code != http.StatusOK || !strings.Contains(body, `"stopped":true`) || !strings.Contains(body, `"stopped_by":"`+ada) {
		t.Errorf("how it stands: %d %s", code, body)
	}
	if code, body := g.call(t, "PUT", at, "Authorization", bearer, `{"stopped":false,"by":"`+bob+`"}`); code != http.StatusOK || !strings.Contains(body, `"before":true`) {
		t.Fatalf("lifting it: %d %s", code, body)
	}
	if code, body := g.call(t, "GET", at, "Authorization", bearer, ""); code != http.StatusOK || !strings.Contains(body, `"stopped":false`) ||
		!strings.Contains(body, `"earlier":[{"reason":"Somebody sent spam with it."`) || !strings.Contains(body, `"stopped_by":"`+ada) || !strings.Contains(body, `"ended_by":"`+bob) {
		t.Errorf("who did what, and why: %d %s", code, body)
	}
	if code, said := g.through(t, g.doors(keyOne)[0]); code >= 300 {
		t.Errorf("after it is lifted: %d %v", code, said)
	}
	if code, body := g.call(t, "GET", g.path("/v1/vpn/customers/{customerID}/plan"), "X-API-Key", keyOne, ""); code != http.StatusOK || strings.Contains(body, "stopped") {
		t.Errorf("the plan after it is lifted: %d %s", code, body)
	}
}

// Everybody who works in a workspace has its keys, so none of them reads there why it was stopped. And whoever we have
// stopped gets no further with a key that they have made for a workspace that is not stopped.
func TestStopped_TheKeyOfAWorkspaceDoesNotSayWhy(t *testing.T) {
	for name, who := range map[string]func(guardedVPN) uuid.UUID{
		"the workspace is stopped":       func(g guardedVPN) uuid.UUID { return g.two },
		"whoever has made it is stopped": func(g guardedVPN) uuid.UUID { return g.maker },
	} {
		t.Run(name, func(t *testing.T) {
			g := bootGuarded(t, twoKeys{}, svcToken)
			if _, err := g.stops.Stop(t.Context(), who(g), uuid.New(), "Somebody sent spam with it."); err != nil {
				t.Fatal(err)
			}
			for _, d := range g.doors(keyTwo) {
				code, said := g.through(t, d)
				if code != http.StatusForbidden || said["code"] != CodeStopped || said["message"] != "We have stopped this VPN: "+whyIsOnTheWebsite {
					t.Errorf("%s: %d %v", d.name, code, said)
				}
			}
			code, body := g.call(t, "GET", "/v1/vpn/customers/"+g.two.String()+"/plan", "X-API-Key", keyTwo, "")
			if code != http.StatusOK || strings.Contains(body, "spam") || strings.Contains(body, whyIsOnTheWebsite) != (who(g) == g.two) {
				t.Errorf("the plan: %d %s", code, body)
			}
		})
	}
}

// When nobody can read who is stopped, nobody gets a new connection and nobody is told that he is stopped.
func TestStopped_AnOutageLetsNobodyInAndStopsNobody(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	g.stops.down = errors.New("the database is away")
	for _, d := range g.doors(keyOne) {
		code, said := g.through(t, d)
		if words, _ := said["message"].(string); code < 500 || said["code"] == CodeStopped || said["code"] == "no_provider" || !strings.Contains(words, "try again") {
			t.Errorf("%s: %d %v, want a fault of ours and to try again", d.name, code, said)
		}
	}
	s, err := g.st.GetSession(t.Context(), g.session)
	if err != nil || s.TerminatedAt != nil {
		t.Errorf("the open session ended: %+v, %v", s, err)
	}
}

func TestStopped_NeedsAReasonAndSomebodyWhoDoesIt(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	at := g.path("/v1/vpn/operator/stops/{customer}")
	const by = `"by":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",`
	for _, body := range []string{
		``, `{}`, `{` + by + `"stopped":true}`, `{` + by + `"stopped":true,"reason":"  "}`, `{` + by + `"reason":"x"}`, `{` + by + `"stopped":true,"reason":"` + strings.Repeat("ä", mostReason+1) + `"}`,
		`{"stopped":true,"reason":"x"}`, `{"stopped":false}`, `{"by":"ada","stopped":false}`, // nobody has done it
	} {
		if code, _ := g.call(t, "PUT", at, "Authorization", "Bearer "+svcToken, body); code != http.StatusBadRequest {
			t.Errorf("%.40s: %d", body, code)
		}
	}
	if len(g.stops.all) != 0 {
		t.Error("somebody is stopped without a reason")
	}
	if code, _ := g.call(t, "PUT", at, "Authorization", "Bearer "+svcToken, `{`+by+`"stopped":true,"reason":"`+strings.Repeat("ä", mostReason)+`"}`); code != http.StatusOK {
		t.Error("the longest reason is refused")
	}
}

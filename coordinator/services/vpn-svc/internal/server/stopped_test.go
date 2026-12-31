package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// written is the table of the stops, or an outage of it.
type written struct {
	all  map[uuid.UUID]store.Stop
	down error
}

func (s *written) Of(_ context.Context, customer uuid.UUID) (*store.Stop, error) {
	if is, ok := s.all[customer]; ok && s.down == nil {
		return &is, nil
	}
	return nil, s.down
}

func (s *written) Stop(_ context.Context, customer uuid.UUID, reason string) (bool, error) {
	_, before := s.all[customer]
	if s.down == nil {
		s.all[customer] = store.Stop{Reason: reason, At: time.Now()}
	}
	return before, s.down
}

func (s *written) Lift(_ context.Context, customer uuid.UUID) (bool, error) {
	_, before := s.all[customer]
	if s.down == nil {
		delete(s.all, customer)
	}
	return before, s.down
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
	const bearer = "Bearer " + svcToken
	at := g.path("/v1/vpn/operator/stops/{customer}")
	if code, body := g.call(t, "PUT", at, "Authorization", bearer, `{"stopped":true,"reason":" Somebody sent spam with it. "}`); code != http.StatusOK || !strings.Contains(body, `"before":false`) {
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

	if code, body := g.call(t, "GET", at, "Authorization", bearer, ""); code != http.StatusOK || !strings.Contains(body, `"stopped":true`) {
		t.Errorf("how it stands: %d %s", code, body)
	}
	if code, body := g.call(t, "PUT", at, "Authorization", bearer, `{"stopped":false}`); code != http.StatusOK || !strings.Contains(body, `"before":true`) {
		t.Fatalf("lifting it: %d %s", code, body)
	}
	if code, said := g.through(t, g.doors(keyOne)[0]); code >= 300 {
		t.Errorf("after it is lifted: %d %v", code, said)
	}
	if code, body := g.call(t, "GET", g.path("/v1/vpn/customers/{customerID}/plan"), "X-API-Key", keyOne, ""); code != http.StatusOK || strings.Contains(body, "stopped") {
		t.Errorf("the plan after it is lifted: %d %s", code, body)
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

func TestStopped_NeedsAReason(t *testing.T) {
	g := bootGuarded(t, twoKeys{}, svcToken)
	at := g.path("/v1/vpn/operator/stops/{customer}")
	for _, body := range []string{``, `{}`, `{"stopped":true}`, `{"stopped":true,"reason":"  "}`, `{"reason":"x"}`, `{"stopped":true,"reason":"` + strings.Repeat("ä", mostReason+1) + `"}`} {
		if code, _ := g.call(t, "PUT", at, "Authorization", "Bearer "+svcToken, body); code != http.StatusBadRequest {
			t.Errorf("%.40s: %d", body, code)
		}
	}
	if len(g.stops.all) != 0 {
		t.Error("somebody is stopped without a reason")
	}
	if code, _ := g.call(t, "PUT", at, "Authorization", "Bearer "+svcToken, `{"stopped":true,"reason":"`+strings.Repeat("ä", mostReason)+`"}`); code != http.StatusOK {
		t.Error("the longest reason is refused")
	}
}

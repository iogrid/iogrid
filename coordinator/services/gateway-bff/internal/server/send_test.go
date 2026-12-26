package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
)

// Only an owner or admin sends from the balance of a workspace, and to nobody but himself: who he
// is billing-svc hears from the login, never from the call.
func TestWhoMaySendToHisWallet(t *testing.T) {
	const (
		id    = "33333333-3333-4333-8333-333333333333"
		path  = "/api/v1/customer/billing/sends"
		order = `{"id":"` + id + `","workspace_id":"` + team + `","amount":"1500000000","wallet":7}`
	)
	for _, c := range []struct {
		name      string
		m         member
		get, send int
	}{
		{"owner", member{role: identityv1.Role_ROLE_OWNER}, 200, 200},
		{"admin", member{role: identityv1.Role_ROLE_ADMIN}, 200, 403}, // what the owner has earned is in there
		{"who reads the bills", member{role: identityv1.Role_ROLE_BILLING_ONLY}, 200, 403},
		{"who reads", member{role: identityv1.Role_ROLE_READ_ONLY}, 200, 403},
		{"no role that we know", member{}, 200, 403},
		{"identity-svc is away", member{err: connect.NewError(connect.CodeUnavailable, errors.New("away"))}, 503, 503},
	} {
		h, got := till(t, c.m, 200)
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path+"?workspace_id="+team, nil)
		r.Header.Set("Authorization", "Bearer a login")
		h.ServeHTTP(w, r)
		sent := send(h, "POST", path, "a login", order)
		if w.Code != c.get || sent != c.send {
			t.Errorf("%s: %d and %d, want %d and %d", c.name, w.Code, sent, c.get, c.send)
		}
		if c.send != 200 {
			if len(*got) != 0 {
				t.Errorf("%s: billing-svc heard %+v", c.name, *got)
			}
			hears := "{\"offered\":false}\n"
			if c.m.role == identityv1.Role_ROLE_ADMIN {
				hears = "{\"offered\":false,\"owner_only\":true}\n"
			}
			if c.get == 200 && w.Body.String() != hears {
				t.Errorf("%s: %s", c.name, w.Body)
			}
			continue
		}
		if len(*got) != 2 || (*got)[0].line != "GET /v1/credit/accounts/"+team+"/sends?by="+buyer || (*got)[1].line != "POST /v1/credit/sends" ||
			(*got)[1].body != `{"amount":"1500000000","by":"`+buyer+`","id":"`+id+`","wallet":7,"workspace_id":"`+team+`"}` {
			t.Errorf("%s: billing-svc heard %+v", c.name, *got)
		}
	}

	h, got := till(t, member{role: identityv1.Role_ROLE_OWNER}, 200)
	for name, c := range map[string]struct {
		method, query, login, body string
		want                       int
	}{
		"not signed in":            {"POST", "", "", order, 401},
		"another workspace":        {"POST", "", "a login", strings.ReplaceAll(order, team, id), 403},
		"no workspace":             {"POST", "", "a login", `{"id":"` + id + `","amount":"1","wallet":7}`, 403},
		"he says who he is":        {"POST", "", "a login", strings.Replace(order, "{", `{"by":"`+id+`",`, 1), 400},
		"he says where it goes":    {"POST", "", "a login", strings.Replace(order, "{", `{"address":"x",`, 1), 400},
		"a part of the smallest":   {"POST", "", "a login", strings.Replace(order, "1500000000", "1.5", 1), 400},
		"an amount without quotes": {"POST", "", "a login", strings.Replace(order, `"1500000000"`, "1500000000", 1), 400},
		"more than there can be":   {"POST", "", "a login", strings.Replace(order, "1500000000", "99999999999999999999", 1), 400},
		"nothing":                  {"POST", "", "a login", "", 400},
		"to read another":          {"GET", "?workspace_id=" + id, "a login", "", 403},
		"to read none":             {"GET", "?workspace_id=../../x", "a login", "", 400},
	} {
		if code := send(h, c.method, path+c.query, c.login, c.body); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	if len(*got) != 0 {
		t.Errorf("billing-svc heard %+v", *got)
	}

	h, _ = till(t, member{role: identityv1.Role_ROLE_OWNER}, http.StatusConflict)
	if code := send(h, "POST", path, "a login", order); code != http.StatusConflict {
		t.Errorf("a refusal of billing-svc arrives as %d", code)
	}
}

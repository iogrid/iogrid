package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	identityv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/identity/v1"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"
)

const (
	olderTeam = "aaaaaaaa-0000-4000-8000-000000000001"
	ownFirst  = "aaaaaaaa-0000-4000-8000-000000000002"
	ownLater  = "aaaaaaaa-0000-4000-8000-000000000003"
)

// vpnDesk is the calls of an app before services that say what a test wants.
type vpnDesk struct {
	t               *testing.T
	api             *API
	routes          http.Handler
	identity        *stubWorkspaceClient
	calls           []string
	noteIs, billing int
	balance         string
}

func newVPNDesk(t *testing.T) *vpnDesk {
	d := &vpnDesk{t: t, noteIs: http.StatusNoContent, billing: http.StatusOK,
		balance: `{"available":"2000000000","price_per_gb":"1000000000","gift":"given","empty":true}`}
	says := func(name string) clients.IdentityRawForwarder {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			d.calls = append(d.calls, name+" "+r.Method+" "+r.URL.Path+" "+string(body))
			if name == "identity" {
				w.WriteHeader(d.noteIs)
				return
			}
			w.WriteHeader(d.billing)
			_, _ = io.WriteString(w, d.balance)
		}))
		t.Cleanup(s.Close)
		return clients.IdentityRawForwarder{BaseURL: s.URL, ServiceToken: "s3cret", HTTPClient: s.Client()}
	}
	d.api = New(&clients.Set{IdentityRaw: says("identity"), BillingRaw: says("billing")}, NewMemoryAPIKeyStore(), slog.New(slog.DiscardHandler))
	workspace := func(id, owner string, day int) *identityv1.Workspace {
		return &identityv1.Workspace{Id: &commonv1.UUID{Value: id}, OwnerUserId: &commonv1.UUID{Value: owner},
			CreatedAt: timestamppb.New(time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC))}
	}
	d.identity = &stubWorkspaceClient{listResp: &identityv1.ListWorkspacesResponse{Workspaces: []*identityv1.Workspace{
		workspace(ownLater, fakeUserID, 9), workspace(ownFirst, fakeUserID, 5), workspace(olderTeam, uuid.NewString(), 1)}}}
	d.api.Workspaces = d.identity
	r := chi.NewRouter()
	d.api.MountVPNAccount(r, func(next http.Handler) http.Handler { return next })
	r.Get("/keys", d.api.ListAPIKeys)
	d.routes = r
	return d
}

func (d *vpnDesk) ask(method, path, body string) (int, string) {
	d.t.Helper()
	r := withAuth(httptest.NewRequest(method, path, strings.NewReader(body)))
	rec := httptest.NewRecorder()
	d.routes.ServeHTTP(rec, r)
	if rec.Code/100 == 2 && rec.Code != http.StatusNoContent && path != "/keys?workspace_id="+ownFirst && rec.Header().Get("Cache-Control") != "no-store" {
		d.t.Errorf("%s %s may be kept by a browser", method, path)
	}
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func TestSomebodySignsInTheirDevices(t *testing.T) {
	d := newVPNDesk(t)
	type made struct{ ID, Name, Key, Customer_id, Created_at string } //nolint:revive // as the answer spells it
	add := func(name string) (m made) {
		t.Helper()
		code, body := d.ask("POST", "/devices", `{"name":"`+name+`"}`)
		if err := json.Unmarshal([]byte(body), &m); err != nil || code != 201 {
			t.Fatalf("%d %s", code, body)
		}
		return m
	}
	laptop, phone := add(" My laptop "), add("My phone")
	if laptop.Name != "My laptop" || laptop.Customer_id != ownFirst || !strings.HasPrefix(laptop.Key, "iog_") || laptop.Key == phone.Key || laptop.Created_at == "" {
		t.Errorf("the answer with the key: %+v", laptop)
	}
	want := []string{
		fmt.Sprintf(`identity POST /internal/v1/keys {"id":%q,"workspace_id":%q,"maker":%q}`, laptop.ID, ownFirst, fakeUserID),
		fmt.Sprintf(`billing POST /v1/credit/vpn-start {"person":%q,"workspace_id":%q}`, fakeUserID, ownFirst),
	}
	if len(d.calls) != 4 || !slices.Equal(d.calls[:2], want) {
		t.Errorf("who heard of it:\n%s\nwanted\n%s", strings.Join(d.calls, "\n"), strings.Join(want, "\n"))
	}

	// Another key of the same workspace is no device, and a device is nothing that the team sees.
	work, err := d.api.APIKeyStore.Create(t.Context(), uuid.MustParse(ownFirst), uuid.New(), NewKey{Label: "for work"})
	if err != nil {
		t.Fatal(err)
	}
	code, list := d.ask("GET", "/devices", "")
	if code != 200 || !strings.Contains(list, laptop.ID) || !strings.Contains(list, `"name":"My phone"`) || strings.Contains(list, work.ID.String()) || strings.Contains(list, "iog_") {
		t.Errorf("the devices: %d %s", code, list)
	}
	if code, keys := d.ask("GET", "/keys?workspace_id="+ownFirst, ""); code != 200 || !strings.Contains(keys, "for work") || strings.Contains(keys, "My ") {
		t.Errorf("the keys of the team: %d %s", code, keys)
	}
	for _, c := range []struct {
		id   string
		want int
	}{{work.ID.String(), 404}, {uuid.NewString(), 404}, {"nothing", 400}, {laptop.ID, 204}, {laptop.ID, 404}} {
		if code, body := d.ask("DELETE", "/devices/"+c.id, ""); code != c.want {
			t.Errorf("ending %s: %d %s, wanted %d", c.id, code, body, c.want)
		}
	}
	if _, list := d.ask("GET", "/devices", ""); strings.Contains(list, laptop.ID) || !strings.Contains(list, phone.ID) {
		t.Errorf("after one was signed out: %s", list)
	}
	if left, _ := d.api.APIKeyStore.List(t.Context(), uuid.MustParse(ownFirst)); len(left) != 2 {
		t.Errorf("the key for work went too: %v", left)
	}
}

func TestADeviceWithoutAName(t *testing.T) {
	d := newVPNDesk(t)
	for _, body := range []string{``, `{}`, `{"name":"  "}`, `{"name":"a\nb"}`, `{"name":"` + strings.Repeat("ü", 61) + `"}`, `{"name":"a","workspace_id":"` + olderTeam + `"}`} {
		if code, said := d.ask("POST", "/devices", body); code != 400 || !strings.Contains(said, `"invalid_argument"`) {
			t.Errorf("%s: %d %s", body, code, said)
		}
	}
	if code, said := d.ask("POST", "/devices", `{"name":"`+strings.Repeat("ü", 60)+`"}`); code != 201 {
		t.Errorf("60 characters: %d %s", code, said)
	}
}

func TestTheBalanceOfTheDevices(t *testing.T) {
	for name, c := range map[string]struct {
		status     int
		says       string
		code       int
		want, lack string
	}{
		"given":          {200, `{"available":"1","price_per_gb":"2","gift":"given","empty":true}`, 200, `{"available":"1","price_per_gb":"2","gift":"given"}`, ""},
		"stopped":        {200, `{"available":"1","price_per_gb":"2","gift":"waiting","frozen":true}`, 200, `{"available":"1","price_per_gb":"2","gift":"waiting","frozen":true}`, ""},
		"billing is off": {503, `a secret of the inside`, 500, `"internal"`, "secret"},
	} {
		d := newVPNDesk(t)
		d.billing, d.balance = c.status, c.says
		code, said := d.ask("GET", "/balance", "")
		if name == "billing is off" {
			if code < 500 || strings.Contains(said, c.lack) {
				t.Errorf("%s: %d %s", name, code, said)
			}
			// The gift waits, the device does not.
			if code, said := d.ask("POST", "/devices", `{"name":"n"}`); code != 201 {
				t.Errorf("%s: a new device: %d %s", name, code, said)
			}
			continue
		}
		if code != c.code || said != c.want {
			t.Errorf("%s: %d %s", name, code, said)
		}
	}
}

// Whoever only works for others has no devices, and the workspace of the others never pays.
func TestSomebodyWithoutAWorkspaceOfTheirOwn(t *testing.T) {
	d := newVPNDesk(t)
	d.identity.listResp.Workspaces = d.identity.listResp.GetWorkspaces()[2:]
	for _, c := range []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"POST", "/devices", `{"name":"n"}`, 409, `"no_workspace"`},
		{"GET", "/balance", "", 409, `"no_workspace"`},
		{"GET", "/devices", "", 200, `{"devices":[]}`},
		{"DELETE", "/devices/" + uuid.NewString(), "", 404, `"not_found"`},
	} {
		if code, said := d.ask(c.method, c.path, c.body); code != c.code || !strings.Contains(said, c.want) {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, said)
		}
	}
	if len(d.calls) != 0 {
		t.Errorf("somebody was asked: %v", d.calls)
	}
}

// A key that nobody could be found for later ends before its text leaves.
func TestAKeyWithoutAMakerIsNotHandedOut(t *testing.T) {
	d := newVPNDesk(t)
	d.noteIs = http.StatusInternalServerError
	if code, said := d.ask("POST", "/devices", `{"name":"n"}`); code < 500 || strings.Contains(said, "iog_") {
		t.Errorf("%d %s", code, said)
	}
	if _, list := d.ask("GET", "/devices", ""); list != `{"devices":[]}` {
		t.Errorf("it is there: %s", list)
	}
}

// Identity-svc names the newest first, so behind a full page there may be an older one that pays.
func TestTooManyWorkspacesToKnowTheOldest(t *testing.T) {
	d := newVPNDesk(t)
	for range 97 {
		d.identity.listResp.Workspaces = append(d.identity.listResp.Workspaces, d.identity.listResp.Workspaces[0])
	}
	if code, said := d.ask("GET", "/balance", ""); code != 500 || d.identity.lastListReq.GetPage().GetPageSize() != 100 {
		t.Errorf("%d %s", code, said)
	}
}

func TestNobodyIsSignedIn(t *testing.T) {
	d := newVPNDesk(t)
	for _, c := range [][2]string{{"GET", "/devices"}, {"GET", "/balance"}, {"DELETE", "/devices/" + uuid.NewString()}} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(c[0], c[1], http.NoBody)
		if _, ok := auth.FromContext(r.Context()); ok {
			t.Fatal("this asks as somebody")
		}
		d.routes.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%v: %d", c, rec.Code)
		}
	}
}

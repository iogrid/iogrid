package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/providerauth"
	"github.com/iogrid/iogrid/coordinator/shared/uplink"
)

type book struct {
	asked   []string
	uplinks map[string]uplink.Uplink
	err     error
}

func (b *book) HadAddress(_ context.Context, address netip.Addr, from, to time.Time) ([]store.HadAddress, error) {
	b.asked = append(b.asked, address.String()+" "+to.Sub(from).String())
	return []store.HadAddress{{ProviderID: "a-computer", Address: address.String()}}, b.err
}

func (b *book) Uplinks(context.Context, ...string) (map[string]uplink.Uplink, error) {
	return b.uplinks, b.err
}

func (b *book) ForgetAddresses(context.Context) error { return nil }

// What we have measured reaches the other services with the key, and the owner with his computers. When it cannot be read,
// the computer still gets in.
func TestUplinkOfAComputer(t *testing.T) {
	plain := store.NewInMemory()
	b := &book{}
	r := chi.NewRouter()
	MountGuarded(Deps{Store: struct {
		store.Store
		*book
	}{plain, b}, Log: slog.New(slog.DiscardHandler)}, svcToken)(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	p := &store.Provider{OwnerUserID: "99999999-9999-4999-8999-999999999999", DisplayName: "mac", PublicKey: []byte("its key")}
	if err := plain.CreateProvider(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	changes := uplink.Uplink{Kind: uplink.Home, Address: uplink.Changing}
	says := func(when string, want uplink.Uplink, known bool) {
		t.Helper()
		remote := providerauth.NewRemote(srv.URL, svcToken, providerauth.EveryKind)
		if key, err := remote.Key(t.Context(), p.ID); err != nil || string(key) != "its key" {
			t.Errorf("%s: the key is %q, %v", when, key, err)
		}
		if got, ok := remote.Uplink(p.ID); got != want || ok != known {
			t.Errorf("%s: %+v, %v", when, got, ok)
		}
	}
	b.uplinks = map[string]uplink.Uplink{p.ID: changes}
	says("measured", changes, true)
	_, body := call(t, http.MethodGet, srv.URL+"/internal/v1/programs?owner="+p.OwnerUserID, svcToken, "")
	if !strings.Contains(body, `"uplink":{"kind":"home","address":"changing"}`) {
		t.Errorf("its owner reads %s", body)
	}
	b.uplinks = map[string]uplink.Uplink{p.ID: {Kind: "ship"}}
	says("a word of another version", uplink.Uplink{Kind: uplink.Unknown, Address: uplink.Unknown}, true)
	b.err = errors.New("the database is away")
	says("not read", uplink.Uplink{}, false)
}

func TestWhoHadAnAddress(t *testing.T) {
	b := &book{}
	ask := func(body string) (int, string) {
		w := httptest.NewRecorder()
		hadAddress(b)(w, httptest.NewRequest("POST", "/internal/v1/addresses", strings.NewReader(body)))
		return w.Code, w.Body.String()
	}
	good := `{"address":"192.0.2.7","from":"2026-12-30T10:00:00Z","to":"2026-12-30T12:00:00Z"}`
	if code, body := ask(good); code != 200 || !strings.Contains(body, `{"computers":[{"provider_id":"a-computer","address":"192.0.2.7",`) ||
		len(b.asked) != 1 || b.asked[0] != "192.0.2.7 2h0m0s" {
		t.Errorf("%d %s, asked %q", code, body, b.asked)
	}
	for _, bad := range []string{
		``, `{}`,
		strings.Replace(good, "192.0.2.7", "somewhere.example", 1),
		strings.Replace(good, "192.0.2.7", "fe80::1%eth0", 1),
		strings.Replace(good, "T10", "T13", 1),
		`{"address":"192.0.2.7"}`,
	} {
		if code, body := ask(bad); code != 400 || len(b.asked) != 1 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}
	b.err = errors.New("the database is away")
	if code, _ := ask(good); code < 500 {
		t.Errorf("a database that is away: %d", code)
	}
}

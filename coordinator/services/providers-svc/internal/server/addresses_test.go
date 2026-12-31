package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/providers-svc/internal/store"
)

type book struct {
	asked []string
	err   error
}

func (b *book) HadAddress(_ context.Context, address netip.Addr, from, to time.Time) ([]store.HadAddress, error) {
	b.asked = append(b.asked, address.String()+" "+to.Sub(from).String())
	return []store.HadAddress{{ProviderID: "a-computer", Address: address.String()}}, b.err
}

func (b *book) ForgetAddresses(context.Context) error { return nil }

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

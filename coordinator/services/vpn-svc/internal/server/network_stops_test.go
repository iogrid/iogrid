package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// stoppedNetworks is the table of the networks that are stopped, or an outage of it.
type stoppedNetworks struct {
	all  map[string]store.NetworkStop
	down error
}

func (s *stoppedNetworks) Has(_ context.Context, network string) (bool, error) {
	_, is := s.all[network]
	return is && s.down == nil, s.down
}

func (s *stoppedNetworks) All(context.Context) ([]store.NetworkStop, error) {
	all := []store.NetworkStop{}
	for _, one := range s.all {
		all = append(all, one)
	}
	return all, s.down
}

func (s *stoppedNetworks) Stop(_ context.Context, network, why string, lasts time.Duration) error {
	one := store.NetworkStop{Network: network, Why: why, At: time.Now()}
	if lasts > 0 {
		until := one.At.Add(lasts)
		one.Until = &until
	}
	if s.down == nil {
		s.all[network] = one
	}
	return s.down
}

func (s *stoppedNetworks) Lift(_ context.Context, network string) error {
	if s.down == nil {
		delete(s.all, network)
	}
	return s.down
}

type stopWorld struct {
	t       *testing.T
	r       http.Handler
	table   *stoppedNetworks
	paid    paidMonths
	numbers *ConsumerRegisteringValidator
}

func bootStopWorld(t *testing.T) stopWorld {
	t.Helper()
	v, _ := limited(100)
	s := stopWorld{t, nil, &stoppedNetworks{all: map[string]store.NetworkStop{}}, paidMonths{}, v}
	v.Stopped = s.table.Has
	st, r := store.NewMemory(), chi.NewRouter()
	st.(*store.Memory).SeedProvider(uuid.New(), "us-east-1", "healthy")
	if err := MountGuarded(r, st, slog.New(slog.DiscardHandler), v, nil,
		Access{ServiceToken: svcToken, Customers: v, IsExit: anyExit, Months: s.paid, UsedUp: v.UsedUp, NetworkStops: s.table}); err != nil {
		t.Fatal(err)
	}
	s.r = r
	return s
}

func (s stopWorld) sends(method, path, address, body string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = edge
	if address == "" {
		req.Header.Set("Authorization", "Bearer "+svcToken)
	} else {
		req.Header.Set("X-Forwarded-For", address)
	}
	w := httptest.NewRecorder()
	s.r.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func (s stopWorld) want(what string, code int, body string, status int, word string) {
	s.t.Helper()
	if code != status || !strings.Contains(body, word) {
		s.t.Errorf("%s: %d %s, want %d %s", what, code, body, status, word)
	}
}

// connects asks for a connection with the number n, from an address.
func (s stopWorld) connects(n int, address string) (int, string) {
	number := fmt.Sprintf("%016d", n)
	return s.sends("POST", "/v1/vpn/sessions", address, fmt.Sprintf(`{"customer_id":"%s","region":"us-east-1","api_key":"%s"}`, uuid.NewSHA1(uuid.Nil, []byte(number)), number))
}

func (s stopWorld) bringsAMonth(n int, address, secret string) (int, string) {
	return s.sends("POST", pathMonths, address, fmt.Sprintf(`{"api_key":"%016d","secret":"%s","kind":"android"}`, n, secret))
}

func (s stopWorld) administrator(body string) (int, string) {
	return s.sends("PUT", "/v1/vpn/operator/network-stops", "", body)
}

// Of a network that is stopped only a new free number waits. Whoever has a number or a paid month goes on, and so does
// every other network.
func TestNetworkStop_OnlyNewFreeNumbersWait(t *testing.T) {
	s := bootStopWorld(t)
	const his, other, his6, same6, other6 = "203.0.113.7", "203.0.113.8", "2001:db8:1:2::5", "2001:db8:1:2:ffff::1", "2001:db8:1:3::5"
	connects := func(what string, n int, address string, status int, word string) {
		t.Helper()
		code, body := s.connects(n, address)
		s.want(what, code, body, status, word)
	}
	connects("before the stop", 1, his, http.StatusCreated, "")
	for _, network := range []string{" " + his + " ", his6} {
		code, body := s.administrator(`{"network":"` + network + `","stopped":true,"for":"day","why":"many_new"}`)
		s.want("the stop", code, body, http.StatusOK, `{"stopped":true}`)
	}

	const words = "no new free share is open from your network"
	connects("a new number", 2, his, http.StatusForbidden, `"code":"network_stopped"`)
	connects("its words", 2, his, http.StatusForbidden, words)
	connects("another address of one IPv6 network", 2, same6, http.StatusForbidden, words)
	connects("the number from before", 1, his, http.StatusCreated, "")
	connects("another network", 3, other, http.StatusCreated, "")
	connects("another network of IPv6", 4, other6, http.StatusCreated, "")
	connects("nobody can tell the network", 5, "10.0.0.9", http.StatusCreated, "")

	s.paid[paidWith(aSecret)] = ""
	code, body := s.bringsAMonth(6, his, aSecret)
	s.want("a paid month", code, body, http.StatusOK, `"months":1`)
	connects("the device with the paid month", 6, his, http.StatusCreated, "")
	unpaid := strings.Repeat("ab", 32)
	code, body = s.bringsAMonth(7, his, unpaid)
	s.want("a code that nobody has paid", code, body, http.StatusNotFound, "this month is not paid")
	s.paid["away"] = paidWith(unpaid)
	code, body = s.bringsAMonth(7, his, unpaid)
	s.want("nobody knows whether it is paid", code, body, http.StatusInternalServerError, "try again")

	code, body = s.sends("GET", "/v1/vpn/operator/used-up", "", "")
	s.want("the list", code, body, http.StatusOK, `"network":"2001:db8:1:2::/64","why":"many_new"`)
	s.want("the list", code, body, http.StatusOK, `"network":"203.0.113.7","why":"many_new"`)
	code, body = s.administrator(`{"network":"` + his + `","stopped":false}`)
	s.want("lifting it", code, body, http.StatusOK, `{"stopped":false}`)
	connects("after that", 8, his, http.StatusCreated, "")
	code, body = s.administrator(`{"network":"2001:db8:1:2::/64","stopped":false}`)
	s.want("lifting the other as the list names it", code, body, http.StatusOK, `{"stopped":false}`)
	connects("after that", 9, same6, http.StatusCreated, "")
}

// When nobody can read whether a network is stopped, a new number hears that it should try again. Nobody else notices.
func TestNetworkStop_AnOutageLetsNoNewNumberIn(t *testing.T) {
	s := bootStopWorld(t)
	s.connects(1, "203.0.113.7")
	s.table.down = errors.New("the database is away")
	code, body := s.connects(2, "203.0.113.7")
	s.want("a new number", code, body, http.StatusInternalServerError, "try again")
	code, body = s.connects(1, "203.0.113.7")
	s.want("a known one", code, body, http.StatusCreated, "")
	for _, body := range []string{`{"network":"203.0.113.7","stopped":true,"for":"day","why":"misuse"}`, `{"network":"203.0.113.7","stopped":false}`} {
		code, answer := s.administrator(body)
		s.want(body, code, answer, http.StatusInternalServerError, "")
	}
	code, body = s.sends("GET", "/v1/vpn/operator/used-up", "", "")
	s.want("the list", code, body, http.StatusInternalServerError, "")
}

func TestNetworkStop_WhatAnAdministratorCanAsk(t *testing.T) {
	s := bootStopWorld(t)
	for _, body := range []string{
		``,
		`{"network":"203.0.113.7","for":"day","why":"many_new"}`,
		`{"stopped":true,"for":"day","why":"many_new"}`,
		`{"network":"somewhere","stopped":true,"for":"day","why":"many_new"}`,
		`{"network":"192.168.1.1","stopped":true,"for":"day","why":"many_new"}`,
		`{"network":"203.0.113.0/24","stopped":true,"for":"day","why":"many_new"}`,
		`{"network":"2001:db8::/32","stopped":true,"for":"day","why":"many_new"}`,
		`{"network":"203.0.113.7","stopped":true,"why":"many_new"}`,
		`{"network":"203.0.113.7","stopped":true,"for":"year","why":"many_new"}`,
		`{"network":"203.0.113.7","stopped":true,"for":"day"}`,
		`{"network":"203.0.113.7","stopped":true,"for":"day","why":"the home of Ann"}`,
	} {
		code, answer := s.administrator(body)
		s.want(body, code, answer, http.StatusBadRequest, "")
	}
	if len(s.table.all) > 0 {
		t.Errorf("stopped all the same: %v", s.table.all)
	}
	for lasts, want := range map[string]time.Duration{"day": 24 * time.Hour, "week": 7 * 24 * time.Hour, "until_lifted": 0} {
		code, body := s.administrator(`{"network":"203.0.113.7","stopped":true,"for":"` + lasts + `","why":"trial"}`)
		s.want(lasts, code, body, http.StatusOK, "")
		is := s.table.all["203.0.113.7"]
		var got time.Duration
		if is.Until != nil {
			got = is.Until.Sub(is.At)
		}
		if got != want || is.Why != "trial" {
			t.Errorf("%s: %v %q", lasts, got, is.Why)
		}
	}
}

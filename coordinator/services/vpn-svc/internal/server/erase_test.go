package server

import (
	"context"
	"encoding/json"
	"errors"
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

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
	"github.com/iogrid/iogrid/coordinator/shared/fault"
)

// books are both halves of a deletion, billing-svc and the database: what they were asked, in order.
type books struct {
	customer          uuid.UUID
	known, found      bool
	guests, over      []string
	noBilling, noBase error
	did               []string
}

func (b *books) Delete(_ context.Context, number string) (uuid.UUID, bool, error) {
	b.did = append(b.did, "number "+number)
	return b.customer, b.known, b.noBilling
}

func (b *books) Erase(_ context.Context, customer uuid.UUID) (bool, []string, error) {
	b.did = append(b.did, "customer "+customer.String())
	return b.found, b.guests, b.noBase
}

const aNumber = "1234567890123456"

func TestForget_ANumber(t *testing.T) {
	ann, st := uuid.New(), store.NewMemory()
	stops := &written{all: map[uuid.UUID][]store.KeptStop{}}
	var b *books
	ask := func(body string, now *books) (int, string) {
		t.Helper()
		b = now
		b.customer = ann
		r := chi.NewRouter()
		if err := MountGuarded(r, st, slog.New(slog.DiscardHandler), nil, nil, Access{ServiceToken: svcToken, Numbers: b, Eraser: b, Stops: stops, Homes: &Homes{Over: func(s []string) { b.over = append(b.over, s...) }}}); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/v1/vpn/forget", strings.NewReader(body)))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	const mine = `{"number":"` + aNumber + `"}`

	for _, bad := range []string{``, `{}`, `{"number":"123456789012345"}`, `{"number":"1234567890123456 "}`, `{"number":"12345678901234567"}`, `{"number":"iog_0123456789ab"}`} {
		if code, _ := ask(bad, &books{}); code != http.StatusBadRequest || len(b.did) != 0 {
			t.Errorf("%s: %d, and it did %v", bad, code, b.did)
		}
	}
	for _, c := range []struct {
		now  books
		want string
	}{
		{books{known: true, found: true}, `{"found":true}`}, {books{known: true}, `{"found":true}`}, {books{found: true}, `{"found":true}`}, {books{}, `{"found":false}`},
	} {
		if code, body := ask(mine, &c.now); code != http.StatusOK || body != c.want {
			t.Errorf("%+v: %d %s, want %s", c.now, code, body, c.want)
		}
		if want := []string{"number " + aNumber, "customer " + ann.String()}; !slices.Equal(b.did, want) {
			t.Errorf("it did %v, want %v", b.did, want)
		}
	}

	// He goes out through somebody's home: it has to hear that at once, also when the rest cannot be told him.
	if code, body := ask(mine, &books{known: true, found: true, guests: []string{"a", "b"}}); code != http.StatusOK || !slices.Equal(b.over, b.guests) {
		t.Errorf("a guest: %d %s, and %v are over", code, body, b.over)
	}

	// Nobody hears that it is done before both are.
	if code, body := ask(mine, &books{noBilling: errors.New("away")}); code < 500 || len(b.did) != 1 || strings.Contains(body, "away") {
		t.Errorf("without billing-svc: %d %s, and it did %v", code, body, b.did)
	}
	if code, body := ask(mine, &books{known: true, noBase: errors.New("away")}); code < 500 || strings.Contains(body, "away") {
		t.Errorf("without the database: %d %s", code, body)
	}

	// What stays is said.
	if err := st.AddMonth(t.Context(), ann, strings.Repeat("a", 64), "", "android"); err != nil {
		t.Fatal(err)
	}
	stops.all[ann] = []store.KeptStop{{Stop: store.Stop{Reason: "spam", At: time.Now()}}}
	code, body := ask(mine, &books{known: true})
	var said struct {
		Found, Stopped bool
		PaidUntil      time.Time `json:"paid_until"`
	}
	if err := json.Unmarshal([]byte(body), &said); err != nil || code != http.StatusOK || !said.Found || !said.Stopped || time.Until(said.PaidUntil) < 29*24*time.Hour {
		t.Errorf("with a month and a stop: %d %s, %v", code, body, err)
	}
	if strings.Contains(body, "spam") {
		t.Errorf("whoever knows a number reads why it is stopped: %s", body)
	}
	// Who asks twice does not hear that we have nothing, beside the month that stays.
	if code, again := ask(mine, &books{}); code != http.StatusOK || again != body {
		t.Errorf("asked again: %d %s, want %s", code, again, body)
	}
	delete(stops.all, ann)
	if code, body := ask(mine, &books{}); code != http.StatusOK || !strings.HasPrefix(body, `{"found":true,"paid_until":`) {
		t.Errorf("with a month alone: %d %s", code, body)
	}
}

func TestForget_WhatBillingSays(t *testing.T) {
	ann := uuid.New()
	for _, c := range []struct {
		status int
		body   string
		ok     bool
	}{
		{200, `{"customer":"` + ann.String() + `","known":true}`, true}, {200, `{}`, false}, {200, ``, false}, {404, "404 page not found", false}, {503, `{"code":"billing_unavailable"}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || r.URL.Path != "/v1/credit/vpn-numbers/delete" || r.Header.Get("Authorization") != "Bearer "+svcToken || string(asked) != `{"number":"`+aNumber+`"}` {
				t.Errorf("asked %s %s %s with %q", r.Method, r.URL.Path, asked, r.Header.Get("Authorization"))
			}
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		customer, known, err := NewBillingNumbers(srv.URL, svcToken).Delete(t.Context(), aNumber)
		srv.Close()
		if (err == nil) != c.ok || c.ok && (customer != ann || !known) {
			t.Errorf("%d %s: %s %v %v", c.status, c.body, customer, known, err)
		}
		if _, away := errors.AsType[fault.Away](err); away != (c.status == http.StatusServiceUnavailable) {
			t.Errorf("%d: %v", c.status, err)
		}
	}
}

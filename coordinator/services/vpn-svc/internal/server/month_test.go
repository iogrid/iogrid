package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iogrid/iogrid/coordinator/services/vpn-svc/internal/store"
)

// paidMonths is billing-svc: what is paid, and who has used it.
type paidMonths map[string]string

var paidMu sync.Mutex

func (p paidMonths) Claim(_ context.Context, open, claim string) error {
	paidMu.Lock()
	defer paidMu.Unlock()
	paid := fingerprint("paid", open)
	by, ok := p[paid]
	switch {
	case p["away"] == paid:
		return errors.New("billing-svc is away")
	case !ok:
		return errNotPaid
	case by != "" && by != claim:
		return errMonthUsed
	}
	p[paid] = claim
	return nil
}

// paidWith is what the app pays with: a fingerprint of the one that opens the month.
func paidWith(secret string) string { return fingerprint("paid", fingerprint("open", secret)) }

const aSecret = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

type months struct {
	url  string
	st   store.Store
	paid paidMonths
	one  uuid.UUID
}

// aDevice is the key of one of twenty others.
func aDevice(n int) string { return fmt.Sprintf("device-%02d", n) }

func bootMonths(t *testing.T) months {
	t.Helper()
	return bootMonthsOn(t, func(st store.Store) store.Store { return st })
}

// bootMonthsOn puts something between the service and its store.
func bootMonthsOn(t *testing.T, between func(store.Store) store.Store) months {
	t.Helper()
	m := months{st: store.NewMemory(), paid: paidMonths{}, one: uuid.New()}
	free := func(id uuid.UUID) struct{ ws, cust, tier string } {
		return struct{ ws, cust, tier string }{id.String(), id.String(), "SUBSCRIPTION_TIER_UNSPECIFIED"}
	}
	v := &fakeValidator{valid: map[string]struct{ ws, cust, tier string }{keyOne: free(m.one), keyTwo: free(uuid.New())}}
	for n := range 20 {
		v.valid[aDevice(n)] = free(uuid.New())
	}
	r := chi.NewRouter()
	if err := MountGuarded(r, between(m.st), slog.New(slog.NewTextHandler(io.Discard, nil)), v, nil,
		Access{ServiceToken: svcToken, Customers: v, IsExit: anyExit, Months: m.paid}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	m.url = srv.URL
	provider := uuid.New()
	m.st.(*store.Memory).SeedProvider(provider, "us-east-1", "healthy")
	if err := m.st.CreateSession(context.Background(), &store.Session{
		ID: uuid.New(), CustomerID: m.one, Region: "us-east-1", PrimaryProvider: provider, CurrentProvider: provider,
		BytesIn: FreeTierQuotaBytes + 1, CreatedAt: time.Now(), LastActivityAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m months) use(t *testing.T, key, secret string, want int) (out struct {
	PaidUntil *time.Time `json:"paid_until"`
	Used      uint64     `json:"used_bytes"`
	Free      uint64     `json:"free_bytes"`
}) {
	t.Helper()
	resp, body := postJSON(t, m.url+"/v1/vpn/months", map[string]string{"api_key": key, "secret": secret})
	if resp.StatusCode != want {
		t.Fatalf("a month: %d %s, want %d", resp.StatusCode, body, want)
	}
	if want == http.StatusOK {
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func (m months) connects(t *testing.T, want int) {
	t.Helper()
	resp, body := postJSON(t, m.url+"/v1/vpn/sessions", map[string]string{"customer_id": m.one.String(), "region": "us-east-1", "api_key": keyOne})
	if resp.StatusCode != want {
		t.Errorf("a connection: %d %s, want %d", resp.StatusCode, body, want)
	}
}

func TestMonth_WhoHasPaidConnectsAlthoughTheFreeShareIsUsed(t *testing.T) {
	m := bootMonths(t)
	m.connects(t, http.StatusTooManyRequests)
	m.use(t, keyOne, aSecret, http.StatusNotFound) // not paid
	m.connects(t, http.StatusTooManyRequests)

	m.paid[paidWith(aSecret)] = ""
	first := m.use(t, keyOne, aSecret, http.StatusOK)
	if first.PaidUntil == nil || first.Free != FreeTierQuotaBytes || first.Used != FreeTierQuotaBytes+1 {
		t.Fatalf("the answer is %+v", first)
	}
	if days := time.Until(*first.PaidUntil).Hours() / 24; days <= 30 || days > 31 {
		t.Errorf("a month lasts %.1f days", days)
	}
	m.connects(t, http.StatusCreated)

	// The answer was lost, and the app asks again.
	if again := m.use(t, keyOne, aSecret, http.StatusOK); !again.PaidUntil.Equal(*first.PaidUntil) {
		t.Errorf("the same month again ends on %v, not on %v", again.PaidUntil, first.PaidUntil)
	}

	another := strings.Repeat("ab", 32)
	m.paid[paidWith(another)] = ""
	if next := m.use(t, keyOne, another, http.StatusOK); !next.PaidUntil.Equal(first.PaidUntil.AddDate(0, 0, store.MonthDays)) {
		t.Errorf("the second month ends on %v, the first one on %v", next.PaidUntil, first.PaidUntil)
	}
}

func TestMonth_NeedsAKeyAndASecret(t *testing.T) {
	m := bootMonths(t)
	m.paid[paidWith(aSecret)] = ""
	m.use(t, "", aSecret, http.StatusBadRequest)
	m.use(t, "made-up", aSecret, http.StatusUnauthorized)
	m.use(t, keyOne, "", http.StatusBadRequest)
	m.use(t, keyOne, strings.ToUpper(aSecret), http.StatusBadRequest)
	if m.paid[paidWith(aSecret)] != "" {
		t.Error("a refused call has used the month")
	}
}

// The app makes what is paid itself (mobile/iphone, App/Month.swift), and billing-svc makes it of what opens the month
// (ledger.PaidWith): it has to be the same in all three.
func TestMonth_TheFingerprints(t *testing.T) {
	if got := paidWith(aSecret); got != "d40fdedcc4de33170bc70a7bcd5a92e891d6f1942990035554722bfbf4f3abd3" {
		t.Errorf("what is paid is %s", got)
	}
	seen := map[string]bool{paidWith(aSecret): true, fingerprint("open", aSecret): true, fingerprint("used", aSecret): true, fingerprint("whose", aSecret): true, fingerprint("whose", "1", aSecret): true}
	secrets := monthCode(aSecret).secrets()
	for _, places := range placesOf(secrets) {
		for _, place := range places {
			seen[place] = true
		}
	}
	for _, secret := range secrets {
		seen[secret] = true
	}
	if want := 4 + maxMonths*store.MonthPlaces + maxMonths; len(seen) != want {
		t.Errorf("%d fingerprints, want %d: one database would name what stands in the other", len(seen), want)
	}
	// Every app makes the secret of the next month itself.
	if secrets[1] != "14c2431f5693bae8583740ee9dcb30a65773c7ff3500c3b6e6ffd54a16d54cba" {
		t.Errorf("the next secret is %s", secrets[1])
	}
}

func TestMonth_WhatBillingSays(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   error // nil: any error that nobody takes for a no
	}{
		{404, `{"code":"unknown_month"}`, errNotPaid}, {409, `{"code":"month_used"}`, errMonthUsed},
		{404, "404 page not found", nil}, {409, `{"code":"other"}`, nil}, {503, `{"code":"billing_unavailable"}`, nil}, {500, "", nil},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/credit/vpn-months/claim" || r.Header.Get("Authorization") != "Bearer "+svcToken {
				t.Errorf("asked %s with %q", r.URL.Path, r.Header.Get("Authorization"))
			}
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		err := NewBillingMonths(srv.URL, svcToken).Claim(t.Context(), "a", "b")
		srv.Close()
		if err == nil || c.want != nil && err != c.want || c.want == nil && (err == errNotPaid || err == errMonthUsed) {
			t.Errorf("%d %s: %v, want %v", c.status, c.body, err, c.want)
		}
	}
}

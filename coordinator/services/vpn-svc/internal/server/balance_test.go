package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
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

const (
	keyPhone  = "iog_of_the_phone"
	keyLaptop = "iog_of_the_laptop"
	keyOfTeam = "iog_of_a_colleague"
)

// keysOf knows keys by their text.
type keysOf map[string]Key

func (k keysOf) Validate(_ context.Context, key string) (Key, error) {
	if is, ok := k[key]; ok {
		return is, nil
	}
	return Key{}, errInvalidKey
}

// madeUpBalance is one balance for every workspace, and what was told to it.
type madeUpBalance struct {
	is   Balance
	err  error
	used []store.Use
	free []bool
}

func (m *madeUpBalance) Of(context.Context, uuid.UUID) (Balance, error) { return m.is, m.err }

func (m *madeUpBalance) Use(_ context.Context, use store.Use, free bool) (Balance, error) {
	if m.err == nil {
		m.used, m.free = append(m.used, use), append(m.free, free)
	}
	return m.is, m.err
}

// person is somebody with two devices, and a number without a name beside her.
type person struct {
	url, number   string
	st            store.Store
	balance       *madeUpBalance
	workspace     uuid.UUID
	phone, laptop uuid.UUID
}

func bootPerson(t *testing.T) person {
	t.Helper()
	p := person{number: keyOne, st: store.NewMemory(), workspace: uuid.New(), phone: uuid.New(), laptop: uuid.New(),
		balance: &madeUpBalance{is: Balance{purse: purse{Available: 2_000_000_000, Price: 1_000_000_000}}}}
	of := func(device uuid.UUID) Key {
		return Key{Workspace: p.workspace.String(), Customer: p.workspace.String(), Maker: uuid.NewString(), Device: device.String()}
	}
	keys := keysOf{keyPhone: of(p.phone), keyLaptop: of(p.laptop), keyOfTeam: {Workspace: p.workspace.String(), Customer: p.workspace.String(), Maker: uuid.NewString()}, keyOne: {Workspace: uuid.NewString(), Customer: uuid.NewString()}}
	r := chi.NewRouter()
	if err := MountGuarded(r, p.st, slog.New(slog.DiscardHandler), keys, nil,
		Access{ServiceToken: svcToken, Customers: keys, IsExit: anyExit, Months: paidMonths{}, Balances: p.balance}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	p.url = srv.URL + "/v1/vpn"
	seedReadyProvider(t, p.st, "de-frankfurt")
	return p
}

// answer is what an app reads.
type answer struct {
	Session   string     `json:"session_id"`
	Code      string     `json:"code"`
	Ended     string     `json:"ended"`
	PaidUntil *time.Time `json:"paid_until"`
	Used      *uint64    `json:"used_bytes"`
	Free      *uint64    `json:"free_bytes"`
	Sessions  []answer   `json:"sessions"`
	Balance   *struct {
		Available string `json:"available"`
		Price     string `json:"price_per_gb"`
	} `json:"balance"`
}

func (p person) asks(t *testing.T, method, path, key, body string, want int) (out answer) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, p.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", key)
	if key == svcToken {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("%s %s: %d %s, want %d", method, path, resp.StatusCode, b, want)
	}
	_ = json.Unmarshal(b, &out)
	return out
}

// asksWith is what the device with this key sends. Its customer is what a device says of itself, and counts for nothing.
func asksWith(key string) string {
	public := sha256.Sum256([]byte(key))
	return `{"customer_id":"` + uuid.NewString() + `","region":"de-frankfurt","api_key":"` + key + `","client_public_key":"` + base64.StdEncoding.EncodeToString(public[:]) + `"}`
}

func (p person) connects(t *testing.T, key string, want int) answer {
	t.Helper()
	return p.asks(t, "POST", "/sessions/mobile", "", asksWith(key), want)
}

func (p person) uses(t *testing.T, session string, bytes uint64) {
	t.Helper()
	if err := p.st.UpdateSessionMetrics(t.Context(), uuid.MustParse(session), bytes, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
}

func TestBalance_LetsASignedInDeviceIn(t *testing.T) {
	p := bootPerson(t)
	got := p.connects(t, keyPhone, http.StatusCreated)
	if got.Balance == nil || got.Balance.Available != "2000000000" || got.Balance.Price != "1000000000" {
		t.Errorf("the app hears %+v", got.Balance)
	}
	s, err := p.st.GetSession(t.Context(), uuid.MustParse(got.Session))
	if err != nil || s.CustomerID != p.workspace || !s.KeyID.Valid || s.KeyID.UUID != p.phone {
		t.Errorf("written down is %+v, %v", s, err)
	}
	if number := p.connects(t, p.number, http.StatusCreated); number.Balance != nil {
		t.Errorf("a number without a name hears of a balance: %+v", number.Balance)
	}
}

func TestBalance_DecidesBeforeAConnection(t *testing.T) {
	away := fault.Away("billing-svc is away")
	for name, c := range map[string]struct {
		is    Balance
		err   error
		month bool
		want  int
		code  string
	}{
		"empty":                            {is: Balance{Empty: true}, want: http.StatusPaymentRequired, code: "balance_empty"},
		"stopped":                          {is: Balance{Frozen: true}, want: http.StatusForbidden, code: "account_frozen"},
		"nobody can look":                  {err: away, want: http.StatusServiceUnavailable},
		"empty with a paid month":          {is: Balance{Empty: true}, month: true, want: http.StatusCreated},
		"stopped with a paid month":        {is: Balance{Frozen: true}, month: true, want: http.StatusForbidden, code: "account_frozen"},
		"nobody can look and a paid month": {err: away, month: true, want: http.StatusCreated},
	} {
		t.Run(name, func(t *testing.T) {
			p := bootPerson(t)
			p.balance.is, p.balance.err = c.is, c.err
			if c.month {
				if err := p.st.AddMonth(t.Context(), p.workspace, "a month", "", ""); err != nil {
					t.Fatal(err)
				}
			}
			got := p.connects(t, keyPhone, c.want)
			if got.Code != c.code && c.code != "" {
				t.Errorf("the code is %q, not %q", got.Code, c.code)
			}
			if known := c.err == nil; c.want != http.StatusForbidden && (got.Balance != nil) != known {
				t.Errorf("the balance is %+v", got.Balance)
			}
		})
	}
}

func TestBalance_NoneIsSetUp(t *testing.T) {
	st := store.NewMemory()
	seedReadyProvider(t, st, "de-frankfurt")
	keys := keysOf{keyPhone: {Workspace: uuid.NewString(), Customer: uuid.NewString(), Device: uuid.NewString()}}
	resp, body := postJSON(t, mountMobile(t, st, keys).URL+"/v1/vpn/sessions/mobile", json.RawMessage(asksWith(keyPhone)))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}

func TestBalance_TheFreeShareIsNotForASignedInDevice(t *testing.T) {
	p := bootPerson(t)
	got := p.connects(t, keyPhone, http.StatusCreated)
	p.uses(t, got.Session, FreeTierQuotaBytes+1)
	if used, err := p.st.SumCustomerBytesThisMonth(t.Context(), p.workspace); err != nil || used != 0 {
		t.Errorf("%d bytes of the free share are used, %v", used, err)
	}
	if beat := p.asks(t, "GET", "/sessions/"+got.Session, keyPhone, "", http.StatusOK); beat.Ended != "" || beat.Balance == nil {
		t.Errorf("the app hears %+v", beat)
	}
	plan := "/customers/" + p.workspace.String() + "/plan"
	if is := p.asks(t, "GET", plan, keyPhone, "", http.StatusOK); is.Used != nil || is.Free != nil || is.PaidUntil != nil || is.Balance == nil {
		t.Errorf("its plan is %+v", is)
	}
	p.balance.err = fault.Away("billing-svc is away")
	if is := p.asks(t, "GET", plan, keyPhone, "", http.StatusOK); is.Balance != nil {
		t.Errorf("a balance that nobody could look at: %+v", is.Balance)
	}
}

func TestBalance_ADeviceSeesOnlyItsOwn(t *testing.T) {
	p := bootPerson(t)
	phone := p.connects(t, keyPhone, http.StatusCreated).Session
	p.connects(t, keyLaptop, http.StatusCreated)
	p.asks(t, "GET", "/sessions/"+phone, keyPhone, "", http.StatusOK)
	p.asks(t, "GET", "/sessions/"+phone, keyLaptop, "", http.StatusNotFound)
	p.asks(t, "POST", "/sessions/"+phone+"/terminate", keyLaptop, "{}", http.StatusNotFound)
	of := "/customers/" + p.workspace.String()
	p.asks(t, "GET", of+"/sessions", keyLaptop, "", http.StatusForbidden)
	p.asks(t, "POST", of+"/sessions/terminate-all", keyLaptop, "", http.StatusForbidden)
	p.asks(t, "GET", "/customers/"+uuid.NewString()+"/plan", keyLaptop, "", http.StatusForbidden)
	p.asks(t, "POST", "/sessions", "", asksWith(keyLaptop), http.StatusConflict)
}

// Everybody in a workspace can make a key there. That one has its own connections, and learns nothing of the devices of
// the person whose workspace it is.
func TestBalance_AKeyOfTheTeamHasNothingOfADevice(t *testing.T) {
	p := bootPerson(t)
	phone, theirs := p.connects(t, keyPhone, http.StatusCreated).Session, p.connects(t, keyOfTeam, http.StatusCreated).Session
	customer := "/customers/" + p.workspace.String()
	lists := func(key string) (ids []string) {
		t.Helper()
		for _, s := range p.asks(t, "GET", customer+"/sessions", key, "", http.StatusOK).Sessions {
			ids = append(ids, s.Session)
		}
		slices.Sort(ids)
		return ids
	}
	both := []string{phone, theirs}
	slices.Sort(both)
	if got := lists(keyOfTeam); !slices.Equal(got, []string{theirs}) {
		t.Errorf("the key of the team lists %v, its own is %s", got, theirs)
	}
	if got := lists(svcToken); !slices.Equal(got, both) {
		t.Errorf("we list %v, want %v", got, both)
	}

	p.asks(t, "GET", "/sessions/"+phone, keyOfTeam, "", http.StatusNotFound)
	for _, what := range []string{"terminate", "refresh", "failover", "confirm", "heartbeat", "settle", "bind-customer-wg-key"} {
		p.asks(t, "POST", "/sessions/"+phone+"/"+what, keyOfTeam, "{}", http.StatusNotFound)
	}
	isOpen := func(id string) bool {
		t.Helper()
		s, err := p.st.GetSession(t.Context(), uuid.MustParse(id))
		if err != nil {
			t.Fatal(err)
		}
		return s.TerminatedAt == nil
	}
	p.asks(t, "POST", customer+"/sessions/terminate-all", keyOfTeam, "{}", http.StatusOK)
	if !isOpen(phone) || isOpen(theirs) {
		t.Errorf("a key that ends all of its own: the phone is on: %v, its own: %v", isOpen(phone), isOpen(theirs))
	}
	p.asks(t, "POST", customer+"/sessions/terminate-all", svcToken, "{}", http.StatusOK)
	if isOpen(phone) {
		t.Error("we end all, and the phone is on")
	}
}

func TestBalance_IsChargedWhileItRuns(t *testing.T) {
	p := bootPerson(t)
	phone, laptop := p.connects(t, keyPhone, http.StatusCreated).Session, p.connects(t, keyLaptop, http.StatusCreated).Session
	number := p.connects(t, p.number, http.StatusCreated).Session
	p.uses(t, phone, 500)
	p.uses(t, number, 900)
	round := func() []store.Use {
		t.Helper()
		p.balance.used, p.balance.free = nil, nil
		if err := ChargeDevices(t.Context(), p.st, p.balance, nil); err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(p.balance.used, func(a, b store.Use) int { return int(b.Bytes - a.Bytes) })
		return p.balance.used
	}
	want := []store.Use{
		{Session: uuid.MustParse(phone), Customer: p.workspace, Key: p.phone, Bytes: 500},
		{Session: uuid.MustParse(laptop), Customer: p.workspace, Key: p.laptop},
	}
	if got := round(); !slices.Equal(got, want) {
		t.Errorf("billing-svc hears %+v", got)
	}
	want[0].Charged = 500
	if got := round(); !slices.Equal(got, want) {
		t.Errorf("the next minute it hears %+v", got)
	}
	// The phone says it is done, and then how much the last minute was.
	p.asks(t, "POST", "/sessions/"+phone+"/terminate", keyPhone, "{}", http.StatusOK)
	if got := round(); !slices.Equal(got, want[1:]) {
		t.Errorf("after the end of one it hears %+v", got)
	}
	p.balance.is.Empty = true
	round()
	got := p.asks(t, "GET", "/sessions/"+laptop, keyLaptop, "", http.StatusOK)
	if got.Ended != "balance_empty" {
		t.Errorf("the app hears %+v", got)
	}
	if s, err := p.st.GetSession(t.Context(), uuid.MustParse(number)); err != nil || s.TerminatedAt != nil {
		t.Errorf("a number without a name: %+v, %v", s, err)
	}
}

func TestBalance_WhyAConnectionEnds(t *testing.T) {
	for name, c := range map[string]struct {
		is      Balance
		err     error
		month   bool
		reason  string
		appRead string
	}{
		"stopped":                   {is: Balance{Frozen: true}, reason: "account_frozen", appRead: "account_frozen"},
		"stopped with a paid month": {is: Balance{Frozen: true}, month: true, reason: "account_frozen", appRead: "account_frozen"},
		"its key has ended":         {is: Balance{KeyEnded: true, Empty: true}, reason: "key_ended"},
		"empty with a paid month":   {is: Balance{Empty: true}, month: true},
		"billing-svc is away":       {is: Balance{Empty: true}, err: fault.Away("billing-svc is away")},
	} {
		t.Run(name, func(t *testing.T) {
			p := bootPerson(t)
			id := p.connects(t, keyPhone, http.StatusCreated).Session
			if c.month {
				if err := p.st.AddMonth(t.Context(), p.workspace, "a month", "", ""); err != nil {
					t.Fatal(err)
				}
			}
			p.balance.is, p.balance.err = c.is, c.err
			if err := ChargeDevices(t.Context(), p.st, p.balance, nil); (err != nil) != (c.err != nil) {
				t.Fatal(err)
			}
			if c.err == nil && p.balance.free[0] != c.month {
				t.Errorf("free is %v", p.balance.free)
			}
			s, err := p.st.GetSession(t.Context(), uuid.MustParse(id))
			if err != nil || s.ExitReason != c.reason || (s.TerminatedAt != nil) != (c.reason != "") {
				t.Errorf("it is %+v, %v", s, err)
			}
			if got := p.asks(t, "GET", "/sessions/"+id, keyPhone, "", http.StatusOK).Ended; got != c.appRead {
				t.Errorf("the app reads %q", got)
			}
		})
	}
}

// Through a home the way itself ends as well.
func TestBalance_AHomeIsToldWhoIsOver(t *testing.T) {
	st, at := store.NewMemory(), &madeUpBalance{is: Balance{Empty: true}}
	home := store.Session{ID: uuid.New(), CustomerID: uuid.New(), KeyID: uuid.NullUUID{UUID: uuid.New(), Valid: true}, ThroughHome: true}
	server := store.Session{ID: uuid.New(), CustomerID: uuid.New(), KeyID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}
	for _, s := range []store.Session{home, server} {
		if err := st.CreateSession(t.Context(), &s); err != nil {
			t.Fatal(err)
		}
	}
	var over []string
	if err := ChargeDevices(t.Context(), st, at, func(all []string) { over = all }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(over, []string{home.ID.String()}) {
		t.Errorf("over are %v", over)
	}
}

func TestBillingBalances(t *testing.T) {
	use := store.Use{Session: uuid.New(), Customer: uuid.New(), Key: uuid.New(), Bytes: 7, Charged: 3}
	status := http.StatusOK
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+svcToken {
			t.Error("it does not say who asks")
		}
		b, _ := io.ReadAll(r.Body)
		asked = r.Method + " " + r.URL.Path + " " + string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"available":"990000000","price_per_gb":"1000000000","empty":true,"key_ended":true}`)
	}))
	defer srv.Close()
	at := NewBillingBalances(srv.URL+"/", svcToken)
	want := Balance{purse: purse{990_000_000, 1_000_000_000}, Empty: true, KeyEnded: true}
	if got, err := at.Of(t.Context(), use.Customer); err != nil || got != want || asked != "GET /v1/credit/accounts/"+use.Customer.String()+"/vpn " {
		t.Errorf("%+v, %v to %s", got, err, asked)
	}
	body := `{"bytes":7,"connection":"` + use.Session.String() + `","counted":3,"free":true,"key_id":"` + use.Key.String() + `","workspace_id":"` + use.Customer.String() + `"}`
	if got, err := at.Use(t.Context(), use, true); err != nil || got != want || asked != "POST /v1/credit/vpn-use "+body {
		t.Errorf("%+v, %v to %s", got, err, asked)
	}
	status = http.StatusConflict
	if _, err := at.Of(t.Context(), use.Customer); err == nil {
		t.Error("a refusal is taken for a balance")
	}
}

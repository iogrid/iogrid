package credit_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

const (
	build     = "0123456789abcdef0123456789abcdef"
	workspace = "7b0e0c5a-3f1d-4c56-9a64-1f7a2f0f5a11"
	mac       = "1c9a4a0e-5b7e-4c0e-8a53-6d1f1f7f3b22"
	aHold     = `{"build_id":"` + build + `","state":"open","price_per_minute":"500000000","reserved_minutes":60,"reserved":"30000000000","charged_minutes":0,"charged":"0"}`
)

// asked is what billing-svc has got.
type asked struct {
	method, path string
	body         map[string]any
}

// ledger answers each request with status and body and notes it.
func ledger(t *testing.T, status int, body string, header ...string) (*credit.Client, *asked) {
	t.Helper()
	got := &asked{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		*got = asked{method: r.Method, path: r.URL.Path}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &got.body); err != nil {
				t.Errorf("the body %q: %v", raw, err)
			}
		}
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := credit.New(srv.URL+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, got
}

func order() credit.Order {
	return credit.Order{BuildID: build, WorkspaceID: workspace, APIKey: "settings:ws/user", TimeoutSecs: 3600, Platform: "ios"}
}

// billing-svc refuses a field it does not know, so each request is compared whole.
func TestRequests(t *testing.T) {
	start := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	path := "/v1/credit/holds/" + build
	want := credit.Hold{Price: credit.Grid / 2, ReservedMinutes: 60, Reserved: 30 * credit.Grid}
	for name, c := range map[string]struct {
		call   func(*credit.Client) (*credit.Hold, error)
		answer string
		want   asked
	}{
		"reserve": {
			func(c *credit.Client) (*credit.Hold, error) { return c.Reserve(context.Background(), order()) }, aHold,
			asked{"POST", path, map[string]any{"workspace_id": workspace, "api_key": "settings:ws/user", "timeout_secs": 3600., "platform": "ios"}},
		},
		"reserve for a phone of its own": {
			func(c *credit.Client) (*credit.Hold, error) {
				o := order()
				o.Renewable, o.PhoneID = true, mac
				return c.Reserve(context.Background(), o)
			}, aHold,
			asked{"POST", path, map[string]any{"workspace_id": workspace, "api_key": "settings:ws/user", "timeout_secs": 3600., "platform": "ios", "renewable": true, "phone_id": mac}},
		},
		// Only an order that goes on has slices, and with them a day.
		"reserve for a build that names a phone": {
			func(c *credit.Client) (*credit.Hold, error) {
				o := order()
				o.PhoneID = mac
				return c.Reserve(context.Background(), o)
			}, aHold,
			asked{"POST", path, map[string]any{"workspace_id": workspace, "api_key": "settings:ws/user", "timeout_secs": 3600., "platform": "ios"}},
		},
		"storage": {
			func(c *credit.Client) (*credit.Hold, error) {
				return &want, c.Storage(context.Background(), workspace, mac, "2026-12-26", 1<<30)
			}, `{"charged":"100000000"}`,
			asked{"POST", "/v1/credit/storage", map[string]any{"workspace_id": workspace, "phone_id": mac, "day": "2026-12-26", "bytes": float64(1 << 30)}},
		},
		"close with nothing": {
			func(c *credit.Client) (*credit.Hold, error) {
				return c.Close(context.Background(), build, workspace, nil)
			}, aHold,
			asked{"POST", path + "/close", map[string]any{"workspace_id": workspace}},
		},
		"charge": {
			func(c *credit.Client) (*credit.Hold, error) {
				return c.Close(context.Background(), build, workspace, &credit.Run{Started: start, Finished: start.Add(90 * time.Second), ProviderID: mac})
			}, aHold,
			asked{"POST", path + "/close", map[string]any{"workspace_id": workspace, "provider_id": mac,
				"started_at": "2026-12-26T09:00:00Z", "finished_at": "2026-12-26T09:01:30Z"}},
		},
		"charge without the time that nobody could use it": {
			func(c *credit.Client) (*credit.Hold, error) {
				return c.Close(context.Background(), build, workspace, &credit.Run{Started: start, Finished: start.Add(90 * time.Second), IdleSeconds: 40, ProviderID: mac})
			}, aHold,
			asked{"POST", path + "/close", map[string]any{"workspace_id": workspace, "provider_id": mac, "idle_seconds": 40.,
				"started_at": "2026-12-26T09:00:00Z", "finished_at": "2026-12-26T09:01:30Z"}},
		},
		"good": {
			func(c *credit.Client) (*credit.Hold, error) {
				why, err := c.Good(context.Background(), build)
				if why != "" {
					t.Errorf("not good: %q", why)
				}
				return &want, err
			}, `{"good":true,"hold":` + aHold + `}`,
			asked{"GET", path, nil},
		},
		"alarm": {
			func(c *credit.Client) (*credit.Hold, error) {
				return &want, c.Alarm(context.Background(), "build_not_closed", build, "text")
			}, `{}`,
			asked{"POST", "/v1/alarms", map[string]any{"kind": "build_not_closed", "reference": build, "text": "text"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			client, got := ledger(t, http.StatusOK, c.answer)
			hold, err := c.call(client)
			if err != nil || *hold != want {
				t.Fatalf("%+v, %v; want %+v", hold, err, want)
			}
			if !reflect.DeepEqual(*got, c.want) {
				t.Fatalf("asked %+v, want %+v", *got, c.want)
			}
		})
	}
}

// A slice says who earns what was used until then, all four fields or none.
func TestExtend(t *testing.T) {
	const owner, buyer = "0b6c1d8e-2f3a-4b5c-8d7e-9f0a1b2c3d4e", "5d4c3b2a-1f0e-4d9c-8b7a-6f5e4d3c2b1a"
	none := map[string]any{"workspace_id": workspace, "slice": 2., "minutes": 23.}
	all := map[string]any{"workspace_id": workspace, "slice": 2., "minutes": 23.,
		"used_minutes": 13., "provider_id": mac, "owner_user_id": owner, "ordered_by": buyer}
	began := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	// When its first minute was, is said also for a phone whose owner nobody knows: its day counts all the same.
	day, allAndDay := maps.Clone(none), maps.Clone(all)
	for _, m := range []map[string]any{day, allAndDay} {
		m["started_at"], m["idle_seconds"] = "2026-12-26T09:00:00Z", 40.
	}
	for name, c := range map[string]struct {
		use  *credit.Use
		want map[string]any
	}{
		"everybody known":  {&credit.Use{Minutes: 13, ProviderID: mac, OwnerID: owner, OrderedBy: buyer}, all},
		"nobody named":     {nil, none},
		"no owner":         {&credit.Use{Minutes: 13, ProviderID: mac, OrderedBy: buyer}, none},
		"ordered by a key": {&credit.Use{Minutes: 13, ProviderID: mac, OwnerID: owner, OrderedBy: "key-1"}, none},
		"no Mac": {&credit.Use{Minutes: 13, ProviderID: "00000000-0000-0000-0000-000000000000",
			OwnerID: owner, OrderedBy: buyer}, none},
		"a phone with a day": {&credit.Use{Minutes: 13, ProviderID: mac, OwnerID: owner, OrderedBy: buyer,
			Started: began, IdleSeconds: 40}, allAndDay},
		"a phone with a day, no owner": {&credit.Use{Minutes: 13, Started: began, IdleSeconds: 40}, day},
	} {
		t.Run(name, func(t *testing.T) {
			client, got := ledger(t, http.StatusOK, strings.Replace(aHold, `"charged"`, `"earned_minutes":13,"refunded_amount":"500000000","charged"`, 1))
			hold, err := client.Extend(context.Background(), build, workspace, 2, 23, c.use)
			if want := (credit.Hold{Price: credit.Grid / 2, ReservedMinutes: 60, Reserved: 30 * credit.Grid,
				EarnedMinutes: 13, RefundedAmount: credit.Grid / 2}); err != nil || *hold != want {
				t.Fatalf("%+v, %v; want %+v", hold, err, want)
			}
			if want := (asked{"POST", "/v1/credit/holds/" + build + "/extend", c.want}); !reflect.DeepEqual(*got, want) {
				t.Fatalf("asked %+v, want %+v", *got, want)
			}
		})
	}
}

// The release of billing-svc before the earnings per slice refuses a field that it does not know.
// A phone goes on beside it, and only its end is charged, as before.
func TestExtend_BesideAnOlderBillingSvc(t *testing.T) {
	use := &credit.Use{Minutes: 13, ProviderID: mac, OwnerID: workspace, OrderedBy: mac}
	for name, c := range map[string]struct {
		knows []string // the fields
		asked int
		good  bool
	}{
		"older":          {[]string{"workspace_id", "slice", "minutes"}, 2, true},
		"knows them":     {[]string{"workspace_id", "slice", "minutes", "used_minutes", "provider_id", "owner_user_id", "ordered_by"}, 1, true},
		"another reason": {nil, 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			asked := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked++
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				for field := range body {
					if !slices.Contains(c.knows, field) {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, `{"code":"bad_request","message":"json: unknown field"}`)
						return
					}
				}
				_, _ = io.WriteString(w, aHold)
			}))
			t.Cleanup(srv.Close)
			client, err := credit.New(srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			hold, err := client.Extend(context.Background(), build, workspace, 2, 23, use)
			if asked != c.asked || (err == nil) != c.good || c.good && hold.ReservedMinutes != 60 {
				t.Fatalf("asked %d times: %+v, %v", asked, hold, err)
			}
			if no := (*credit.Refusal)(nil); errors.As(err, &no) {
				t.Errorf("a request that is wrong is no refusal: %v", err)
			}
		})
	}
}

// The release of billing-svc before the price by the day does not know phone_id. A phone opens
// beside it all the same, and costs the same each minute, as before.
func TestReserve_BesideAnOlderBillingSvc(t *testing.T) {
	for name, c := range map[string]struct {
		status, asked int
	}{
		"older":           {http.StatusBadRequest, 2},
		"no answer":       {http.StatusServiceUnavailable, 1}, // perhaps it did reserve: the same is asked again later
		"too little":      {http.StatusPaymentRequired, 1},
		"another content": {http.StatusConflict, 1},
	} {
		t.Run(name, func(t *testing.T) {
			asked := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked++
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["phone_id"] != nil {
					w.WriteHeader(c.status)
					_, _ = io.WriteString(w, `{"code":"no","message":"no"}`)
					return
				}
				_, _ = io.WriteString(w, aHold)
			}))
			t.Cleanup(srv.Close)
			client, err := credit.New(srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			o := order()
			o.Renewable, o.PhoneID = true, mac
			hold, err := client.Reserve(context.Background(), o)
			if asked != c.asked || (err == nil) != (c.asked == 2) || err == nil && (hold.LowPrice != 0 || hold.ReservedMinutes != 60) {
				t.Fatalf("asked %d times: %+v, %v", asked, hold, err)
			}
		})
	}
}

// 20 minutes of a phone's day have the full price and the rest the low one.
func TestHold_TwoPrices(t *testing.T) {
	const full, low = credit.Grid / 2, credit.Grid / 100
	began := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	// 23 minutes are charged, 3 of them at the low price, and 11 more are held.
	first := credit.Hold{PhoneID: mac, Price: full, LowPrice: low, ReservedMinutes: 34, ReservedLow: 14, EarnedMinutes: 23, EarnedLow: 3}
	day := phoneday.Days{{Begins: began, Full: 20}}
	for name, c := range map[string]struct {
		hold         credit.Hold
		began        time.Time
		days         phoneday.Days
		minutes      int
		used, charge credit.Amount
	}{
		"each minute the same":     {credit.Hold{Price: full, ReservedMinutes: 60}, began, day, 30, 30 * full, 30 * full},
		"nothing":                  {credit.Hold{Price: full, LowPrice: low, ReservedMinutes: 10}, began, nil, 0, 0, 0},
		"its first minutes":        {credit.Hold{Price: full, LowPrice: low, ReservedMinutes: 10}, began, nil, 7, 7 * full, 7 * full},
		"as far as it is charged":  {first, began, day, 23, 20*full + 3*low, 20*full + 3*low},
		"on from there":            {first, began, day, 30, 20*full + 10*low, 20*full + 10*low},
		"opened later in the day":  {credit.Hold{Price: full, LowPrice: low, ReservedMinutes: 10, ReservedLow: 5}, began.Add(time.Hour), phoneday.Days{{Begins: began, Full: 15}}, 8, 5*full + 3*low, 5*full + 3*low},
		"opened when all is there": {credit.Hold{Price: full, LowPrice: low, ReservedMinutes: 10, ReservedLow: 10}, began.Add(time.Hour), day, 8, 8 * low, 8 * low},
		// Its day ends after 5 of the 10 minutes ahead: 5 low ones, then a new day. Who does not know
		// the day takes the full ones to be the next.
		"over the end of its day": {credit.Hold{Price: full, LowPrice: low, ReservedMinutes: 10, ReservedLow: 5}, began.Add(24*time.Hour - 5*time.Minute), day, 7, 2*full + 5*low, 5*full + 2*low},
	} {
		t.Run(name, func(t *testing.T) {
			if got, _ := c.hold.Used(c.minutes, c.began, c.days); got != c.used {
				t.Errorf("used %s, want %s", got, c.used)
			}
			if got := c.hold.Charge(c.minutes); got != c.charge {
				t.Errorf("charge %s, want %s", got, c.charge)
			}
		})
	}
}

func TestAccount(t *testing.T) {
	client, got := ledger(t, http.StatusOK, `{"workspace_id":"`+workspace+`","available":"1500000000","reserved":"5000000000","frozen":true}`)
	a, err := client.Account(context.Background(), workspace)
	if want := (credit.Account{Available: 3 * credit.Grid / 2, Reserved: 5 * credit.Grid, Frozen: true}); err != nil || !reflect.DeepEqual(a, want) {
		t.Errorf("%+v, %v; want %+v", a, err, want)
	}
	if want := (asked{"GET", "/v1/credit/accounts/" + workspace, nil}); !reflect.DeepEqual(*got, want) {
		t.Errorf("asked %+v, want %+v", *got, want)
	}
	if _, err := client.Account(context.Background(), "../alarms"); err == nil || got.path != "/v1/credit/accounts/"+workspace {
		t.Errorf("a workspace that is none: %v, asked %+v", err, *got)
	}
}

func TestAccount_DaysOfItsPhones(t *testing.T) {
	client, _ := ledger(t, http.StatusOK, `{"available":"1","reserved":"0","phones":{"low_price_per_minute":"10000000","gb_day":"100000000","first_minutes":20,"day_seconds":86400,
		"days":[{"phone_id":"b","begins_at":"2026-12-26T09:00:00Z","minutes":20},{"phone_id":"a","begins_at":"2026-12-26T08:00:00Z","minutes":3},{"phone_id":"b","begins_at":"2026-12-25T09:00:00Z","minutes":7}]}}`)
	a, err := client.Account(context.Background(), workspace)
	if err != nil || a.Phones.LowPrice != credit.Grid/100 || a.Phones.GBDay != credit.Grid/10 {
		t.Fatalf("%+v, %v", a, err)
	}
	at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	want := phoneday.Days{{Begins: at.Add(-24 * time.Hour), Full: 7}, {Begins: at, Full: 20}}
	if got := a.Phones.Of("b"); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
	if got := a.Phones.Of("c"); got != nil {
		t.Errorf("a phone without a day: %+v", got)
	}
}

// Only the ledger's own "no" ends an order. Anything else means that nobody knows.
func TestRefusals(t *testing.T) {
	minute := time.Minute
	for _, c := range []struct {
		status     int
		body       string
		retryAfter string
		want       *credit.Refusal
	}{
		{402, `{"code":"insufficient_credit","message":"not enough credit","needed":"30000000000","available":"1500000000"}`, "",
			&credit.Refusal{Code: credit.Insufficient, Message: "not enough credit", Needed: 30 * credit.Grid, Available: 3 * credit.Grid / 2}},
		{403, `{"code":"account_frozen","message":"m","needed":"0","available":"0"}`, "", &credit.Refusal{Code: credit.Frozen, Message: "m"}},
		{403, `{"code":"daily_limit_reached","message":"m","needed":"0","available":"0"}`, "", &credit.Refusal{Code: credit.DailyLimit, Message: "m"}},
		{429, `{"code":"try_again_later","message":"m","reason":"minutes","needed":"0","available":"0"}`, "90",
			&credit.Refusal{Code: credit.TryLater, Message: "m", Reason: "minutes", RetryAfter: 90 * time.Second}},
		{429, `{"code":"try_again_later","message":"m","reason":"credit","needed":"0","available":"0"}`, "", &credit.Refusal{Code: credit.TryLater, Message: "m", Reason: "credit", RetryAfter: minute}},
		{429, `{"code":"try_again_later","message":"m","needed":"0","available":"0"}`, "-4", &credit.Refusal{Code: credit.TryLater, Message: "m", RetryAfter: minute}},
		{409, `{"code":"hold_closed","message":"m","needed":"0","available":"0"}`, "", &credit.Refusal{Code: credit.Closed, Message: "m"}},
		{409, `{"code":"other_content","message":"m","needed":"0","available":"0"}`, "", &credit.Refusal{Code: credit.OtherContent, Message: "m"}},
		{404, `{"code":"unknown_build","message":"m","needed":"0","available":"0"}`, "", &credit.Refusal{Code: credit.UnknownBuild, Message: "m"}},

		{503, `{"code":"billing_unavailable","message":"m"}`, "10", nil},
		{401, `{"code":"unauthenticated","message":"m"}`, "", nil},
		{400, `{"code":"invalid_argument","message":"m"}`, "", nil},
		{429, `{"code":"rate_limited","message":"from something in between"}`, "", nil},
		{404, "404 page not found", "", nil},
		{402, "", "", nil},
		{402, `{"needed":"30000000000"}`, "", nil},
		{503, `{"code":"insufficient_credit","message":"with another status"}`, "", nil},
		{202, aHold, "", nil},
		{200, "<html>", "", nil},
		{200, "", "", nil},
		{200, `{"reserved":30.5}`, "", nil},
	} {
		client, _ := ledger(t, c.status, c.body, "Retry-After", c.retryAfter)
		_, err := client.Reserve(context.Background(), order())
		if err == nil {
			t.Errorf("%d %s: accepted", c.status, c.body)
			continue
		}
		var got *credit.Refusal
		if errors.As(err, &got); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%d %s: %+v (%v), want %+v", c.status, c.body, got, err, c.want)
		}
	}
}

func TestGood(t *testing.T) {
	for body, want := range map[string]string{
		`{"good":false,"reason":"account_frozen"}`: "account_frozen",
		`{"good":false}`:            "not_good",
		`{"good":true,"reason":""}`: "",
	} {
		client, _ := ledger(t, http.StatusOK, body)
		if why, err := client.Good(context.Background(), build); err != nil || why != want {
			t.Errorf("%s: %q, %v; want %q", body, why, err, want)
		}
	}
	for _, body := range []string{`{}`, `{"reason":"account_frozen"}`, `[]`, ``} {
		client, _ := ledger(t, http.StatusOK, body)
		if why, err := client.Good(context.Background(), build); err == nil {
			t.Errorf("%s: %q without an error: nobody said it is good", body, why)
		}
	}
}

// Without an address the program must not start, and without an account nobody is asked.
func TestAddressAndWorkspace(t *testing.T) {
	if _, err := credit.New("", nil); err == nil {
		t.Error("no address, and no error")
	}
	for id, ok := range map[string]bool{workspace: true, "": false, "default-workspace": false, "00000000-0000-0000-0000-000000000000": false} {
		client, got := ledger(t, http.StatusOK, aHold)
		o := order()
		o.WorkspaceID = id
		if _, err := client.Reserve(context.Background(), o); (err == nil) != ok || (got.path != "") != ok {
			t.Errorf("workspace %q: %v, asked %+v", id, err, *got)
		}
	}
}

// A connection that breaks off in the middle of the answer is no answer.
func TestAnswerBreaksOff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "500")
		_, _ = io.WriteString(w, aHold)
	}))
	defer srv.Close()
	c, err := credit.New(srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Reserve(context.Background(), order()); err == nil || !strings.Contains(err.Error(), "broke off") {
		t.Errorf("err = %v", err)
	}
}

func TestAmount(t *testing.T) {
	for a, want := range map[credit.Amount]string{
		0: "0 GRID", credit.Grid / 2: "0.5 GRID", 30 * credit.Grid: "30 GRID", 1: "0.000000001 GRID", -credit.Grid - 1: "-1.000000001 GRID",
	} {
		if got := a.String(); got != want {
			t.Errorf("%d: %q, want %q", int64(a), got, want)
		}
	}
}

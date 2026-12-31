package server_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit/credittest"
)

// What POST /v1/builds answers an order that gets no credit: the table of
// docs/adr/0004-paying-for-builds.md, section 6.
func TestSubmit_NoCredit(t *testing.T) {
	const hour = `,"timeout_secs":3600}`
	body := strings.TrimSuffix(strings.TrimSpace(validBody()), "}") + hour
	ts, hooks := newTestServer(t)
	submit := func(headers map[string]string) (*http.Response, map[string]string) {
		t.Helper()
		resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", body, headers)
		return resp, decodeBody[map[string]string](t, resp)
	}
	none := func() {
		t.Helper()
		resp := doReq(t, ts, http.MethodGet, "/v1/builds", "api-key-pro", "", nil)
		if raw, err := io.ReadAll(resp.Body); err != nil || strings.Contains(string(raw), "build_id") {
			t.Errorf("a refused order is listed as a build: %s, %v", raw, err)
		}
	}

	// 60 minutes of 0.5 GRID, and there are 29.
	hooks.credit.Grant("ws-pro", 29*credit.Grid)
	key := map[string]string{"Idempotency-Key": "k-1"}
	resp, got := submit(key)
	if resp.StatusCode != http.StatusPaymentRequired || got["error"] != "insufficient_credit" ||
		got["needed"] != "30000000000" || got["available"] != "29000000000" ||
		!strings.Contains(got["message"], "30 GRID") || !strings.Contains(got["message"], "29 GRID") {
		t.Errorf("%d %v", resp.StatusCode, got)
	}
	none()

	for _, c := range []struct {
		no         *credit.Refusal
		status     int
		retryAfter string
		reason     string
	}{
		{&credit.Refusal{Code: credit.Frozen, Message: "an operator has frozen this workspace"}, http.StatusForbidden, "", ""},
		{&credit.Refusal{Code: credit.DailyLimit, Message: "this key has used up its minutes for 24 hours"}, http.StatusTooManyRequests, "3600", ""},
		{&credit.Refusal{Code: credit.TryLater, Message: "wait for a build", Reason: "open_builds", RetryAfter: time.Minute}, http.StatusTooManyRequests, "60", "open_builds"},
		{&credit.Refusal{Code: credit.TryLater, Message: "wait for a build", Reason: "submissions"}, http.StatusTooManyRequests, "1", "submissions"},
	} {
		hooks.credit.Refuse("ws-pro", c.no)
		resp, got := submit(key)
		if resp.StatusCode != c.status || got["error"] != c.no.Code || got["message"] == "" || got["reason"] != c.reason ||
			resp.Header.Get("Retry-After") != c.retryAfter {
			t.Errorf("%s: %d %v, after %q", c.no.Code, resp.StatusCode, got, resp.Header.Get("Retry-After"))
		}
		if strings.Contains(got["message"], "operator") {
			t.Errorf("a customer reads %q", got["message"])
		}
		none()
	}
	hooks.credit.Refuse("ws-pro", nil)

	// Nobody knows if there is credit. The same key goes on with the same build.
	hooks.credit.Grant("ws-pro", 30*credit.Grid)
	hooks.credit.Lose(func(step, _ string, done bool) error {
		if step == credittest.Reserve && done {
			return errors.New("the answer is lost")
		}
		return nil
	})
	resp, got = submit(key)
	if resp.StatusCode != http.StatusServiceUnavailable || got["error"] != "billing_unavailable" || resp.Header.Get("Retry-After") == "" ||
		!strings.Contains(got["message"], "nothing was charged") {
		t.Errorf("%d %v", resp.StatusCode, got)
	}
	hooks.credit.Lose(nil)
	resp = doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", body, key)
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("%d %s, %v", resp.StatusCode, raw, err)
	}
	if left := hooks.credit.Available("ws-pro"); left != 0 {
		t.Errorf("reserved twice, or not at all: %s left", left)
	}
}

// The customer reads on the build what it costs; the name of his key is ours.
// What is left, 70 GRID, is a phone that is never closed for 2 days at 24.2 GRID, and for 20 and 1160 minutes of the third.
func TestCredit_OfTheCustomer(t *testing.T) {
	ts, hooks := newTestServer(t)
	hooks.credit.Grant("ws-pro", 100*credit.Grid)
	doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", validBody(), nil)
	reserved := 100*credit.Grid - hooks.credit.Available("ws-pro")
	resp := doReq(t, ts, http.MethodGet, "/v1/builds/credit", "api-key-pro", "", nil)
	raw, err := io.ReadAll(resp.Body)
	want := fmt.Sprintf(`{"balance":"100000000000","available":"%d","reserved":"%d","used":"0","frozen":false,"prices_per_minute":{"ios":"500000000","android":"500000000"},"minutes":{"phone":4060}}`, 100*credit.Grid-reserved, reserved)
	if err != nil || resp.StatusCode != http.StatusOK || strings.TrimSpace(string(raw)) != want || resp.Header.Get("Cache-Control") != "no-store" || reserved == 0 {
		t.Errorf("%d %s, %v; want %s", resp.StatusCode, raw, err, want)
	}
	if resp := doReq(t, ts, http.MethodGet, "/v1/builds/credit", "", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without a key: %d", resp.StatusCode)
	}
	hooks.credit.Away(true)
	if resp := doReq(t, ts, http.MethodGet, "/v1/builds/credit", "api-key-pro", "", nil); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("billing-svc away: %d", resp.StatusCode)
	}
}

func TestBuild_ShowsItsCredit(t *testing.T) {
	ts, hooks := newTestServer(t)
	resp := doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", validBody(), nil)
	id := decodeBody[map[string]any](t, resp)["build_id"].(string)
	if h := hooks.credit.Hold(id); h == nil || h.APIKey != "settings:ws-pro/me" || h.WorkspaceID != "ws-pro" {
		t.Fatalf("the credit is reserved for %+v", h)
	}
	resp = doReq(t, ts, http.MethodGet, "/v1/builds/"+id, "api-key-pro", "", nil)
	raw, err := io.ReadAll(resp.Body)
	if err != nil || !strings.Contains(string(raw), `"credit":{"open":true,"price_per_minute":"500000000","reserved":"`) ||
		!strings.Contains(string(raw), `"charged":"0","charged_minutes":0}`) || strings.Contains(string(raw), "settings:") {
		t.Errorf("%s, %v", raw, err)
	}
}

// workloads-svc asks for the job before each hand-over. A build whose credit is gone is not
// given out; one that nobody can answer for stays in its queue.
func TestJob_AsksForTheCredit(t *testing.T) {
	ts, hooks := newTestServer(t)
	job := func(id string) (int, string) {
		t.Helper()
		resp := doReq(t, ts, http.MethodGet, "/internal/v1/builds/"+id+"/job", "", "", map[string]string{"X-Iogrid-Dispatch-Token": "secret-dispatch-token"})
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(raw)
	}
	id := decodeBody[map[string]any](t, doReq(t, ts, http.MethodPost, "/v1/builds", "api-key-pro", validBody(), nil))["build_id"].(string)
	hooks.credit.Away(true)
	if code, body := job(id); code != http.StatusServiceUnavailable || !strings.Contains(body, "billing_unavailable") {
		t.Errorf("nobody knows: %d %s", code, body)
	}
	hooks.credit.Away(false)
	if code, body := job(id); code != http.StatusOK || !strings.Contains(body, id) {
		t.Errorf("good: %d %s", code, body)
	}
	hooks.credit.Freeze("ws-pro", true)
	if code, body := job(id); code != http.StatusConflict || strings.Contains(body, "timeout_secs") {
		t.Errorf("frozen: %d %s", code, body)
	}
}

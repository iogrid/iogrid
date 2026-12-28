package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/config"
	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/incidents"
	"github.com/iogrid/iogrid/coordinator/services/telemetry-svc/internal/slo"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

func newRouter(t *testing.T, deps Deps) http.Handler {
	t.Helper()
	r := chi.NewRouter()
	MountFunc(deps)(r)
	return r
}

func TestIndex(t *testing.T) {
	r := newRouter(t, Deps{Cfg: config.Config{}, Cat: &slo.Catalogue{}})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	var got map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got["service"] != "telemetry-svc" {
		t.Errorf("service = %q", got["service"])
	}
	if got["status"] != "ready" {
		t.Errorf("status = %q", got["status"])
	}
}

func TestSLOsHandler(t *testing.T) {
	cat := &slo.Catalogue{SLOs: []slo.SLO{{
		Service: "proxy-gateway", Name: "availability",
		Objective: 99.9, TimeWindow: "30d",
		SLI: slo.SLI{Good: "g", Total: "t"},
	}}}
	r := newRouter(t, Deps{Cfg: config.Config{}, Cat: cat})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/slos", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "proxy-gateway") {
		t.Errorf("body missing proxy-gateway: %s", rec.Body.String())
	}
}

func TestStatusRoute(t *testing.T) {
	r := newRouter(t, Deps{Cfg: config.Config{ClusterID: "c", Region: "r"}, Cat: &slo.Catalogue{}})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"cluster_id":"c"`) {
		t.Errorf("status response missing cluster_id: %s", rec.Body.String())
	}
}

// admin is a call to /admin with a credential.
func admin(method, path, credential string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Authorization", "Bearer "+credential)
	return r
}

func TestAdminTakesTheServiceTokenOnly(t *testing.T) {
	const token = "the-service-token"
	cfg := config.Config{CollectorConfigPath: filepath.Join(t.TempDir(), "otelcol.yaml")}
	outside := func(r *http.Request) *http.Request {
		r.Header.Set(svcauth.OutsideHeader, "1")
		return r
	}
	const get, reload = "/admin/collector-config", "/admin/reload"
	for name, c := range map[string]struct {
		configured string
		r          *http.Request
		want       int
	}{
		"no credential":           {token, httptest.NewRequest("GET", get, nil), 401},
		"another credential":      {token, admin("GET", get, "x"), 401},
		"from outside":            {token, outside(admin("GET", get, token)), 401},
		"no token configured":     {"", admin("GET", get, ""), 503},
		"reload, no credential":   {token, httptest.NewRequest("POST", reload, nil), 401},
		"the token":               {token, admin("GET", get, token), 200},
		"reload with the token":   {token, admin("POST", reload, token), 204},
		"the status page is open": {token, httptest.NewRequest("GET", "/status/posture", nil), 200},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newRouter(t, Deps{Cfg: cfg, Cat: &slo.Catalogue{}, ServiceToken: c.configured}).ServeHTTP(rec, c.r)
			if rec.Code != c.want {
				t.Errorf("answered %d, want %d", rec.Code, c.want)
			}
		})
	}
}

// Whoever deletes the account gets no more mails about incidents, whichever way the address was written.
func TestForget(t *testing.T) {
	const token = "the-service-token"
	store := incidents.NewInMemory()
	r := newRouter(t, Deps{Cat: &slo.Catalogue{}, ServiceToken: token, Store: store})
	first := map[string]string{}
	for _, mail := range []string{"zoe@example.org", "max@example.org"} {
		s, err := store.UpsertSubscription(t.Context(), incidents.SubscribeInput{Email: mail})
		if err != nil {
			t.Fatal(err)
		}
		first[mail] = s.ID.String()
	}
	for _, c := range []struct {
		credential, body string
		want             int
	}{
		{"x", `{"mails":["max@example.org"]}`, 401},
		{token, `{}`, 400},
		{token, `{"mails":["max@example.org"`, 400},
		{token, `{"mails":[" Zoe@Example.org ","nobody@example.org"]}`, 204},
		{token, `{"mails":["zoe@example.org"]}`, 204},
	} {
		req := httptest.NewRequest("POST", "/internal/v1/people/forget", strings.NewReader(c.body))
		req.Header.Set("Authorization", "Bearer "+c.credential)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.body, rec.Code, rec.Body, c.want)
		}
	}
	for mail, id := range first {
		s, err := store.UpsertSubscription(t.Context(), incidents.SubscribeInput{Email: mail})
		if err != nil || (s.ID.String() == id) != (mail == "max@example.org") {
			t.Errorf("%s: it was %s, and is %s now, %v", mail, id, s.ID, err)
		}
	}
}

func TestCollectorConfigHandler(t *testing.T) {
	r := newRouter(t, Deps{Cfg: config.Config{
		ClusterID: "c", Region: "r",
		CollectorGRPCAddr: "0.0.0.0:4317", CollectorHTTPAddr: "0.0.0.0:4318",
	}, Cat: &slo.Catalogue{}, ServiceToken: "t"})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, admin(http.MethodGet, "/admin/collector-config", "t"))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "receivers:") {
		t.Errorf("collector-config response missing receivers block")
	}
}

func TestLoginsAreInTheFileOnly(t *testing.T) {
	const metrics, logs = "iogrid:of-the-metrics", "iogrid:of-the-logs"
	cfg := config.Config{
		CollectorConfigPath: filepath.Join(t.TempDir(), "otelcol.yaml"),
		MimirURL:            "http://mimir.invalid", MimirBasicAuth: metrics,
		LokiURL: "http://loki.invalid", LokiBasicAuth: logs,
	}
	r := newRouter(t, Deps{Cfg: cfg, Cat: &slo.Catalogue{}, ServiceToken: "t"})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, admin(http.MethodGet, "/admin/collector-config", "t"))
	answer := rec.Body.String()
	if strings.Contains(answer, metrics) || strings.Contains(answer, logs) {
		t.Error("a login is in the answer")
	}
	if n := strings.Count(answer, "BASE64:masked"); n != 2 {
		t.Errorf("%d masked logins in the answer, want 2", n)
	}
	r.ServeHTTP(httptest.NewRecorder(), admin(http.MethodPost, "/admin/reload", "t"))
	file, err := os.ReadFile(cfg.CollectorConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(file), metrics) || !strings.Contains(string(file), logs) {
		t.Error("the collector does not get its logins")
	}
}

func TestReloadHandler(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		ClusterID:           "c",
		Region:              "r",
		CollectorGRPCAddr:   "0.0.0.0:4317",
		CollectorHTTPAddr:   "0.0.0.0:4318",
		CollectorConfigPath: filepath.Join(dir, "otelcol.yaml"),
	}
	r := newRouter(t, Deps{Cfg: cfg, Cat: &slo.Catalogue{}, ServiceToken: "t"})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, admin(http.MethodPost, "/admin/reload", "t"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(cfg.CollectorConfigPath); err != nil {
		t.Errorf("reload did not write collector config: %v", err)
	}
}

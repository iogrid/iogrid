package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/ai"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/auth"
	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

type noLines struct{}

func (noLines) Do(context.Context, string, string, *http.Request) (*http.Response, error) {
	panic("nobody asks")
}
func (noLines) Help(context.Context, string, string, []byte) (*http.Response, error) {
	panic("nobody asks")
}
func (noLines) Alive(string) bool { return false }
func (noLines) Helps(string) bool { return false }

func (noLines) ForOthers() []string { return nil }

func (noLines) Await(context.Context, ...string) bool { return false }

func TestBuildAI(t *testing.T) {
	var log strings.Builder
	p := parts{logger: slog.New(slog.NewTextHandler(&log, nil)), settings: auth.NewStaticValidator(), closed: func(context.Context, string) (bool, error) { return false, nil }}
	ask := func(mount func(chi.Router)) (int, string) {
		r := chi.NewRouter()
		mount(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/ai/chat/completions", strings.NewReader("{}")))
		return w.Code, w.Body.String()
	}
	mount, door, err := buildAI(t.Context(), p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := ask(mount); status != http.StatusServiceUnavailable || door != nil {
		t.Errorf("off: %d", status)
	}

	good := map[string]string{"PROGRAM_GATEWAY_AI": "on", "BILLING_SVC_URL": "http://billing-svc:8080", svcauth.EnvVar: "t",
		"PROGRAM_GATEWAY_AI_WORKSPACE": "22222222-2222-4222-8222-222222222222", "PROGRAM_GATEWAY_AI_MODELS": "piper=" + strings.Repeat("a", 32)}
	for name, value := range good {
		t.Setenv(name, value)
	}
	if mount, door, err = buildAI(t.Context(), p, noLines{}); err != nil || door == nil {
		t.Fatal(err)
	}
	if status, body := ask(mount); status != http.StatusUnauthorized || !strings.Contains(body, "invalid_api_key") {
		t.Errorf("on, without a key: %d %s", status, body)
	}
	if _, _, err := buildAI(t.Context(), p, nil); err == nil || !strings.Contains(err.Error(), "PROGRAM_GATEWAY_LINE") {
		t.Errorf("without the line: %v", err)
	}
	for _, name := range []string{"BILLING_SVC_URL", "PROGRAM_GATEWAY_AI_WORKSPACE", "PROGRAM_GATEWAY_AI_MODELS"} {
		t.Setenv(name, "")
		if _, _, err := buildAI(t.Context(), p, noLines{}); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("without %s: %v", name, err)
		}
		t.Setenv(name, good[name])
	}
	// Without a rule it opens, and nobody gets an answer: TestAWorkspaceWithoutComputersReachesNone.
	if !strings.Contains(log.String(), "PROGRAM_GATEWAY_AI_ONLY_ON names no workspace") {
		t.Errorf("without a rule about computers: %s", log.String())
	}
	t.Setenv("PROGRAM_GATEWAY_AI_ONLY_ON", "a workspace")
	if _, _, err := buildAI(t.Context(), p, noLines{}); err == nil || !strings.Contains(err.Error(), "PROGRAM_GATEWAY_AI_ONLY_ON") {
		t.Errorf("a wrong rule about computers: %v", err)
	}
}

func TestTheLineNeedsBilling(t *testing.T) {
	t.Setenv("PROGRAM_GATEWAY_LINE", "on")
	t.Setenv("BILLING_SVC_URL", "")
	if _, _, err := buildLine(t.Context(), parts{logger: slog.New(slog.DiscardHandler), settings: auth.NewStaticValidator()}); err == nil || !strings.Contains(err.Error(), "BILLING_SVC_URL") {
		t.Errorf("without billing-svc no key of the website could ever be let in: %v", err)
	}
}

func TestAskForComputers(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		says := map[string]string{
			"pc-1": `{"trusted":true,"owner_user_id":"u","programs":true}`,
			"pc-3": `{"trusted":true,"owner_user_id":"u","programs":false}`,
			"pc-4": `{"trusted":true,"owner_user_id":"u"}`, // from before the question
			"pc-5": `{"trusted":false,"owner_user_id":"u","programs":true}`,
		}[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/internal/v1/providers/"), "/build-trust")]
		if says == "" || r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(says))
	}))
	defer s.Close()
	computer := askForComputers(s.URL+"/", "t")
	if got, err := computer(t.Context(), "pc-1"); err != nil || got != (ai.Computer{Owner: "u", Checked: true}) {
		t.Errorf("%+v, %v", got, err)
	}
	if got, err := computer(t.Context(), "pc-2"); err == nil || got.Checked {
		t.Errorf("one that nobody knows: %+v, %v", got, err)
	}
	for _, id := range []string{"pc-3", "pc-4", "pc-5"} {
		if got, err := computer(t.Context(), id); err != nil || got.Checked {
			t.Errorf("%s gets the words of customers: %+v, %v", id, got, err)
		}
	}
}

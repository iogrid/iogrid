package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iogrid/iogrid/coordinator/shared/svcauth"
)

func TestTheVPNIsOffUntilItIsSwitchedOn(t *testing.T) {
	const token = "a-service-token-that-is-long-enough"
	t.Setenv(svcauth.EnvVar, token)
	mount, err := buildVPN(t.Context(), parts{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	mount(r)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/internal/v1/owners/0f9a1c2e-7d1b-4b7e-8f55-1f0f6f3b2a10/vpn", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var is struct {
		On bool `json:"on"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &is); err != nil || w.Code != http.StatusOK || is.On {
		t.Errorf("%d %s, %v", w.Code, w.Body, err)
	}
	for _, wrong := range []struct{ name, value, says string }{
		{"PROGRAM_GATEWAY_VPN", "yes", "neither on nor off"},
		{"PROGRAM_GATEWAY_VPN", "on", "the line is not"},
		{"VPN_NOT_OFFERED_IN", "France", "no country code"},
	} {
		t.Setenv(wrong.name, wrong.value)
		if _, err := buildVPN(t.Context(), parts{}, nil); err == nil || !strings.Contains(err.Error(), wrong.says) {
			t.Errorf("%s=%s: %v", wrong.name, wrong.value, err)
		}
	}
	if got := domains(" iogrid.example., ,WWW.Other.example"); !slices.Equal(got, []string{"iogrid.example", "www.other.example"}) {
		t.Error(got)
	}
}

package handlers

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/auth"
	"github.com/iogrid/iogrid/coordinator/services/gateway-bff/internal/clients"

	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	providersv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/providers/v1"
)

const otherUserID = "99999999-9999-4999-8999-999999999999"

// issuePairing sends the request with a body that names another owner, and
// returns the answer, what providers-svc was asked, and everything logged.
func issuePairing(t *testing.T, userID string, answer error) (*httptest.ResponseRecorder, []*providersv1.IssuePairingTokenRequest, string) {
	t.Helper()
	var (
		asked []*providersv1.IssuePairingTokenRequest
		log   bytes.Buffer
	)
	api := newAPI(t, &clients.Set{ProvidersRegistration: &mockRegistration{
		issuePairingToken: func(_ context.Context, req *providersv1.IssuePairingTokenRequest) (*providersv1.IssuePairingTokenResponse, error) {
			asked = append(asked, req)
			if answer != nil {
				return nil, answer
			}
			return &providersv1.IssuePairingTokenResponse{
				PairingToken: "the-token",
				ExpiresAt:    timestamppb.New(time.Now().Add(30 * time.Minute)),
			}, nil
		},
	}})
	api.Logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))

	r := httptest.NewRequest(http.MethodPost, "/api/v1/provide/pairing-tokens?owner_user_id="+otherUserID,
		strings.NewReader(`{"owner_user_id":{"value":"`+otherUserID+`"},"ttl_seconds":3600}`))
	if userID != "" {
		c := &auth.Claims{}
		c.Subject = userID
		r = r.WithContext(withClaimsForTest(r.Context(), c))
	}
	w := httptest.NewRecorder()
	api.IssuePairingToken(w, r)
	return w, asked, log.String()
}

func TestIssuePairingToken_ForTheSignedInUserOnly(t *testing.T) {
	w, asked, log := issuePairing(t, fakeUserID, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control %q", got)
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
		ExpiresIn int       `json:"expires_in"`
	}
	mustReadJSON(t, w.Body, &out)
	if out.Token != "the-token" || time.Until(out.ExpiresAt) < 29*time.Minute ||
		out.ExpiresIn < 29*60 || out.ExpiresIn > 30*60 {
		t.Errorf("answer %+v", out)
	}
	if len(asked) != 1 || asked[0].GetOwnerUserId().GetValue() != fakeUserID || asked[0].GetTtlSeconds() != 1800 {
		t.Errorf("providers-svc was asked %v", asked)
	}
	if !strings.Contains(log, fakeUserID) || strings.Contains(log, "the-token") {
		t.Errorf("the log must name the owner and not the token: %s", log)
	}
}

func TestIssuePairingToken_NeedsAUser(t *testing.T) {
	for user, want := range map[string]int{"": http.StatusUnauthorized, "not-a-uuid": http.StatusForbidden} {
		w, asked, _ := issuePairing(t, user, nil)
		if w.Code != want || len(asked) != 0 {
			t.Errorf("user %q: %d, %d calls", user, w.Code, len(asked))
		}
	}
}

func TestIssuePairingToken_ProvidersSvcDown(t *testing.T) {
	w, asked, _ := issuePairing(t, fakeUserID, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if w.Code != http.StatusServiceUnavailable || len(asked) != 1 {
		t.Errorf("status %d after %d calls: %s", w.Code, len(asked), w.Body)
	}
	if strings.Contains(w.Body.String(), "token\":") {
		t.Errorf("a token in an error: %s", w.Body)
	}
	w = httptest.NewRecorder()
	newAPI(t, &clients.Set{}).IssuePairingToken(w, withAuth(httptest.NewRequest(http.MethodPost, "/", nil)))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("no client: %d", w.Code)
	}
}

// TestMachineListShape pins what /onboard reads to find the new machine: names
// in camelCase, enum names, RFC 3339 times, as in /provide/dashboard.
func TestMachineListShape(t *testing.T) {
	api := newAPI(t, &clients.Set{
		ProvidersScheduling: &mockScheduling{
			getConfig: func(context.Context, *providersv1.GetSchedulingConfigRequest) (*providersv1.GetSchedulingConfigResponse, error) {
				return &providersv1.GetSchedulingConfigResponse{}, nil
			},
		},
		ProvidersRegistration: staticRegistration(&providersv1.Provider{
			Id:          &commonv1.UUID{Value: otherUserID},
			DisplayName: "Studio Mac",
			Status:      providersv1.ProviderStatus_PROVIDER_STATUS_ACTIVE,
			LastSeenAt:  timestamppb.New(time.Date(2026, 12, 23, 10, 0, 5, 0, time.UTC)),
		}),
	})
	w := httptest.NewRecorder()
	api.GetProviderSchedule(w, withAuth(httptest.NewRequest(http.MethodGet, "/api/v1/provide/schedule", nil)))
	var out struct {
		Providers []map[string]any `json:"providers"`
	}
	mustReadJSON(t, w.Body, &out)
	if len(out.Providers) != 1 {
		t.Fatalf("status %d, providers %v", w.Code, out.Providers)
	}
	for name, want := range map[string]any{
		"displayName": "Studio Mac",
		"status":      "PROVIDER_STATUS_ACTIVE",
		"lastSeenAt":  "2026-12-23T10:00:05Z",
	} {
		if got := out.Providers[0][name]; got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
}

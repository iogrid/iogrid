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
	return issuePairingWith(t, userID, `{"owner_user_id":{"value":"`+otherUserID+`"},"ttl_seconds":3600}`, answer)
}

func issuePairingWith(t *testing.T, userID, body string, answer error) (*httptest.ResponseRecorder, []*providersv1.IssuePairingTokenRequest, string) {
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
				PairingId:    "the-id",
				ExpiresAt:    timestamppb.New(time.Now().Add(35 * time.Minute)),
			}, nil
		},
	}})
	api.Logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))

	r := httptest.NewRequest(http.MethodPost, "/api/v1/provide/pairing-tokens?owner_user_id="+otherUserID,
		strings.NewReader(body))
	if userID != "" {
		c := &auth.Claims{PrimaryEmail: "alice@example.com"}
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
		ID        string    `json:"id"`
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
		ExpiresIn int       `json:"expires_in"`
	}
	mustReadJSON(t, w.Body, &out)
	if out.ID != "the-id" || out.Token != "the-token" || time.Until(out.ExpiresAt) < 29*time.Minute ||
		out.ExpiresIn < 29*60 || out.ExpiresIn > 30*60 {
		t.Errorf("answer %+v", out)
	}
	if len(asked) != 1 || asked[0].GetOwnerUserId().GetValue() != fakeUserID || asked[0].GetTtlSeconds() != 2100 {
		t.Errorf("providers-svc was asked %v", asked)
	}
	if !strings.Contains(log, fakeUserID) || strings.Contains(log, "the-token") {
		t.Errorf("the log must name the owner and not the token: %s", log)
	}
}

// The page says which account it has shown. Another one gets no token.
func TestIssuePairingToken_OnlyForTheAccountOnThePage(t *testing.T) {
	for body, want := range map[string]int{
		"":                                     http.StatusCreated,
		"{}":                                   http.StatusCreated,
		`{"account_id":""}`:                    http.StatusCreated,
		`{"account_id":"` + fakeUserID + `"}`:  http.StatusCreated,
		`{"account_id":"` + otherUserID + `"}`: http.StatusConflict,
		`{"account_id":`:                       http.StatusBadRequest,
	} {
		w, asked, _ := issuePairingWith(t, fakeUserID, body, nil)
		if w.Code != want || (len(asked) == 1) != (want == http.StatusCreated) {
			t.Errorf("%s: %d after %d calls: %s", body, w.Code, len(asked), w.Body)
		}
		if want == http.StatusConflict && (!strings.Contains(w.Body.String(), "another_account") || strings.Contains(w.Body.String(), "alice")) {
			t.Errorf("%s: %s", body, w.Body)
		}
		for _, req := range asked {
			if req.GetOwnerLabel() != "al…@example.com" {
				t.Errorf("the machine will show %q", req.GetOwnerLabel())
			}
		}
	}
	for mail, want := range map[string]string{
		"": "", "none": "", "@example.com": "", "bob@example.com": "b…@example.com", "ümit@example.com": "üm…@example.com",
		"alice@" + strings.Repeat("x", 100) + ".com": "",
	} {
		if got := ownerLabel(mail); got != want {
			t.Errorf("%q is shown as %q", mail, got)
		}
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

// PairingState is asked with the signed-in user and passes on what providers-svc
// knows about the token.
func TestPairingState(t *testing.T) {
	machine := &providersv1.Provider{Id: &commonv1.UUID{Value: otherUserID}, DisplayName: "attic"}
	soon, past := timestamppb.New(time.Now().Add(time.Minute)), timestamppb.New(time.Now().Add(-time.Minute))
	for want, resp := range map[string]*providersv1.GetPairingResponse{
		`{"state":"waiting"}`: {ExpiresAt: soon},
		`{"state":"expired"}`: {ExpiresAt: past},
		`{"machine":{"id":"` + otherUserID + `","name":"attic"},"state":"paired"}`: {ExpiresAt: past, Provider: machine},
		`{"machine":{"id":"` + otherUserID + `","name":"attic"},"state":"online"}`: {ExpiresAt: soon, Provider: machine, Online: true},
	} {
		var asked *providersv1.GetPairingRequest
		api := newAPI(t, &clients.Set{ProvidersRegistration: &mockRegistration{
			getPairing: func(_ context.Context, req *providersv1.GetPairingRequest) (*providersv1.GetPairingResponse, error) {
				asked = req
				return resp, nil
			},
		}})
		w := httptest.NewRecorder()
		api.PairingState(w, withAuth(httptest.NewRequest(http.MethodGet, "/?owner_user_id="+otherUserID, nil)))
		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusOK || got != want {
			t.Errorf("%d %s, want %s", w.Code, got, want)
		}
		if w.Header().Get("Cache-Control") != "no-store" || asked.GetOwnerUserId().GetValue() != fakeUserID {
			t.Errorf("Cache-Control %q, asked %v", w.Header().Get("Cache-Control"), asked)
		}
	}
}

func TestPairingState_NeedsAUser(t *testing.T) {
	w := httptest.NewRecorder()
	newAPI(t, &clients.Set{}).PairingState(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("status %d", w.Code)
	}
}

// An owner with more machines than one page holds can still open the last one.
func TestListOwnedProviders_ReadsEveryPage(t *testing.T) {
	const pages = 3
	calls := 0
	api := newAPI(t, &clients.Set{ProvidersRegistration: &mockRegistration{
		listProviders: func(_ context.Context, req *providersv1.ListProvidersRequest) (*providersv1.ListProvidersResponse, error) {
			if req.GetOwnerUserId().GetValue() != fakeUserID || req.GetPage().GetPageToken() != strings.Repeat("n", calls) {
				t.Errorf("call %d: %v", calls+1, req)
			}
			calls++
			next := strings.Repeat("n", calls)
			if calls == pages {
				next = ""
			}
			return &providersv1.ListProvidersResponse{
				Providers: []*providersv1.Provider{{DisplayName: next}},
				Page:      &commonv1.PageResponse{NextPageToken: next},
			}, nil
		},
	}})
	owned, ok := api.listOwnedProviders(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), fakeUserID)
	if !ok || len(owned) != pages || calls != pages {
		t.Errorf("%d machines after %d calls, want %d", len(owned), calls, pages)
	}
}

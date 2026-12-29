package mint

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
)

type both struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
	asked  *billingv1.CreateApiKeyRequest
	scope  func(string) string // what billing-svc makes of it
	text   string
	refuse error
	ended  []string
	noted  map[string]string
	status int
	before func()
}

func (b *both) CreateApiKey(_ context.Context, r *connect.Request[billingv1.CreateApiKeyRequest]) (*connect.Response[billingv1.CreateApiKeyResponse], error) {
	b.asked = r.Msg
	if b.refuse != nil {
		return nil, b.refuse
	}
	return connect.NewResponse(&billingv1.CreateApiKeyResponse{PlaintextKey: b.text,
		ApiKey: &billingv1.ApiKey{Id: &commonv1.UUID{Value: "key"}, Scope: b.scope(r.Msg.GetScope())}}), nil
}

func (b *both) RevokeApiKey(_ context.Context, r *connect.Request[billingv1.RevokeApiKeyRequest]) (*connect.Response[billingv1.RevokeApiKeyResponse], error) {
	b.ended = append(b.ended, r.Msg.GetId().GetValue())
	return connect.NewResponse(&billingv1.RevokeApiKeyResponse{}), nil
}

func (b *both) note(w http.ResponseWriter, r *http.Request) {
	if b.before != nil {
		b.before()
	}
	_ = json.NewDecoder(r.Body).Decode(&b.noted)
	w.WriteHeader(b.status)
}

func TestMint(t *testing.T) {
	same := func(s string) string { return s }
	for name, c := range map[string]struct {
		both  both
		want  string
		ended bool
		is    error
	}{
		"it is made and noted":               {both{scope: same, text: "the key", status: http.StatusNoContent}, "the key", false, nil},
		"its maker is in the team no more":   {both{scope: same, text: "the key", status: http.StatusForbidden}, "", true, ErrMayNot},
		"identity-svc has a fault":           {both{scope: same, text: "the key", status: http.StatusInternalServerError}, "", true, nil},
		"a billing-svc that knows no scopes": {both{scope: func(string) string { return "" }, text: "the key", status: http.StatusNoContent}, "", true, nil},
		"a key without its text":             {both{scope: same, status: http.StatusNoContent}, "", true, nil},
		"billing-svc refuses":                {both{scope: same, refuse: connect.NewError(connect.CodeUnavailable, errors.New("away"))}, "", false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			b := &c.both
			mux := http.NewServeMux()
			mux.Handle(billingv1connect.NewApiKeyServiceHandler(b))
			mux.HandleFunc("POST /internal/v1/keys", b.note)
			s := httptest.NewServer(mux)
			defer s.Close()
			m, err := New(s.URL, s.URL+"/", "token", slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			ctx, hangUp := context.WithCancel(t.Context())
			defer hangUp()
			b.before = hangUp // whoever asked is gone in the middle: the key is whole or has ended all the same
			key, err := m.Mint(ctx, "workspace", "person", "a program", "ai")
			if key != c.want || (err == nil) != (c.want != "") || c.is != nil && !errors.Is(err, c.is) {
				t.Errorf("%q, %v", key, err)
			}
			if (len(b.ended) == 1 && b.ended[0] == "key") != c.ended || len(b.ended) > 1 {
				t.Errorf("ended: %v", b.ended)
			}
			if a := b.asked; a.GetScope() != "ai" || a.GetLabel() != "a program" || a.GetWorkspaceId().GetValue() != "workspace" || a.GetUserId().GetValue() != "person" {
				t.Errorf("billing-svc was asked for %v", a)
			}
			if c.want != "" && (b.noted["id"] != "key" || b.noted["workspace_id"] != "workspace" || b.noted["maker"] != "person") {
				t.Errorf("identity-svc was told %v", b.noted)
			}
		})
	}
}

func TestMintNeedsAll(t *testing.T) {
	if _, err := New("http://billing", "", "token", nil); err == nil {
		t.Error("without identity-svc nobody could end a key with its maker")
	}
	m, err := New("http://127.0.0.1:1", "http://127.0.0.1:1", "token", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range [][3]string{{"", "person", "ai"}, {"workspace", "", "ai"}, {"workspace", "person", ""}} {
		if key, err := m.Mint(t.Context(), a[0], a[1], "a program", a[2]); err == nil || key != "" {
			t.Errorf("%v: %q, %v", a, key, err)
		}
	}
}

// What is left behind when an answer is lost: whoever asks again must know that there may be a key already.
func TestMintSaysWhenThereMayBeAKey(t *testing.T) {
	gone := func(w http.ResponseWriter) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = c.Close()
		}
	}
	for name, c := range map[string]struct {
		both  both
		lost  string // the call whose answer does not arrive
		maybe bool
	}{
		"billing-svc says no":                       {both{refuse: connect.NewError(connect.CodePermissionDenied, errors.New("no"))}, "", false},
		"billing-svc has a fault":                   {both{refuse: connect.NewError(connect.CodeInternal, errors.New("read it again"))}, "", true},
		"its database goes away":                    {both{refuse: connect.NewError(connect.CodeUnavailable, errors.New("away"))}, "", true},
		"the answer with the key is lost":           {both{text: "the key", status: http.StatusNoContent}, "CreateApiKey", true},
		"it is not noted, and ends":                 {both{text: "the key", status: http.StatusInternalServerError}, "", false},
		"it is not noted, and nobody knows its end": {both{text: "the key", status: http.StatusInternalServerError}, "RevokeApiKey", true},
	} {
		t.Run(name, func(t *testing.T) {
			b := &c.both
			b.scope = func(s string) string { return s }
			mux := http.NewServeMux()
			path, h := billingv1connect.NewApiKeyServiceHandler(b)
			mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
				if c.lost != "" && strings.HasSuffix(r.URL.Path, c.lost) {
					h.ServeHTTP(httptest.NewRecorder(), r)
					gone(w)
					return
				}
				h.ServeHTTP(w, r)
			})
			mux.HandleFunc("POST /internal/v1/keys", b.note)
			s := httptest.NewServer(mux)
			defer s.Close()
			m, err := New(s.URL, s.URL, "token", slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			if key, err := m.Mint(t.Context(), "workspace", "person", "a program", "ai"); key != "" || err == nil || errors.Is(err, ErrMaybe) != c.maybe {
				t.Errorf("%q, %v", key, err)
			}
		})
	}
	m, err := New("http://127.0.0.1:1", "http://127.0.0.1:1", "token", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Mint(t.Context(), "workspace", "person", "a program", "ai"); err == nil || errors.Is(err, ErrMaybe) {
		t.Errorf("nobody is there: %v", err)
	}
}

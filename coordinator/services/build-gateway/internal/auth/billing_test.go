package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
)

type ledgerOfKeys struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
	answer *billingv1.ValidateApiKeyResponse
	err    error
	asked  []*billingv1.ValidateApiKeyRequest
}

func (l *ledgerOfKeys) ValidateApiKey(_ context.Context, r *connect.Request[billingv1.ValidateApiKeyRequest]) (*connect.Response[billingv1.ValidateApiKeyResponse], error) {
	l.asked = append(l.asked, r.Msg)
	if l.err != nil {
		return nil, l.err
	}
	return connect.NewResponse(l.answer), nil
}

func TestBilling(t *testing.T) {
	key := "iog_" + strings.Repeat("a", 64)
	id := func(v string) *commonv1.UUID { return &commonv1.UUID{Value: v} }
	good := func() *billingv1.ValidateApiKeyResponse {
		return &billingv1.ValidateApiKeyResponse{Valid: true, WorkspaceId: id("ws"), KeyId: id("key"), UserId: id("person"), Tier: billingv1.SubscriptionTier_SUBSCRIPTION_TIER_GROWTH}
	}
	l := &ledgerOfKeys{}
	mux := http.NewServeMux()
	mux.Handle(billingv1connect.NewApiKeyServiceHandler(l))
	s := httptest.NewServer(mux)
	defer s.Close()
	settings := NewStaticValidator()
	settings.Add("a key of the settings", Identity{WorkspaceID: "ours", KeyName: "settings:ours/"})
	v := Beside(settings, Billing(s.URL, "ai", nil))

	l.answer = good()
	if got, err := v.Validate(t.Context(), key); err != nil || got != (Identity{WorkspaceID: "ws", UserID: "person", KeyName: "key", Plan: "pro"}) {
		t.Errorf("a key from the website: %+v, %v", got, err)
	}
	if len(l.asked) != 1 || l.asked[0].GetScope() != "ai" || l.asked[0].GetApiKey() != key {
		t.Errorf("billing-svc was asked %v", l.asked)
	}

	// Whoever is no key from the website is not asked about.
	for _, other := range []string{"", "1234567890123456", "iog_" + strings.Repeat("A", 64), key + "a", " " + key, "iogk_" + strings.Repeat("a", 64)} {
		if _, err := v.Validate(t.Context(), other); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("%q: %v", other, err)
		}
	}
	if len(l.asked) != 1 {
		t.Errorf("billing-svc was asked about something that is no key: %v", l.asked[1:])
	}

	for name, change := range map[string]func(*billingv1.ValidateApiKeyResponse){
		"not valid":                              func(a *billingv1.ValidateApiKeyResponse) { a.Valid = false },
		"suspended":                              func(a *billingv1.ValidateApiKeyResponse) { a.Suspended = true },
		"from before its maker was written down": func(a *billingv1.ValidateApiKeyResponse) { a.UserId = nil },
	} {
		l.answer = good()
		change(l.answer)
		if got, err := v.Validate(t.Context(), key); !errors.Is(err, ErrInvalidKey) || got != (Identity{}) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}

	// Nobody passes, and nobody is told that the key is wrong, while billing-svc does not say it or is older.
	var unsure cannotTell
	for name, change := range map[string]func(*billingv1.ValidateApiKeyResponse){
		"without the id of the key": func(a *billingv1.ValidateApiKeyResponse) { a.KeyId = nil },
		"without a workspace":       func(a *billingv1.ValidateApiKeyResponse) { a.WorkspaceId = nil },
	} {
		l.answer = good()
		change(l.answer)
		if got, err := v.Validate(t.Context(), key); !errors.As(err, &unsure) || errors.Is(err, ErrInvalidKey) || got != (Identity{}) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	l.err = connect.NewError(connect.CodeUnavailable, errors.New("away"))
	if _, err := v.Validate(t.Context(), key); !errors.As(err, &unsure) || errors.Is(err, ErrInvalidKey) {
		t.Errorf("billing-svc is away: %v", err)
	}
	asked := len(l.asked)
	if got, err := v.Validate(t.Context(), "a key of the settings"); err != nil || got.WorkspaceID != "ours" || len(l.asked) != asked {
		t.Errorf("a key of the settings needs nobody: %+v, %v", got, err)
	}
}

type busy struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
	now, most atomic.Int64
}

func (b *busy) ValidateApiKey(context.Context, *connect.Request[billingv1.ValidateApiKeyRequest]) (*connect.Response[billingv1.ValidateApiKeyResponse], error) {
	n := b.now.Add(1)
	defer b.now.Add(-1)
	for was := b.most.Load(); n > was && !b.most.CompareAndSwap(was, n); was = b.most.Load() {
	}
	time.Sleep(2 * time.Millisecond)
	return connect.NewResponse(&billingv1.ValidateApiKeyResponse{}), nil
}

// Keys that somebody makes up do not fill billing-svc, and each gets its answer.
func TestMadeUpKeysWaitForTheirTurn(t *testing.T) {
	b := &busy{}
	mux := http.NewServeMux()
	mux.Handle(billingv1connect.NewApiKeyServiceHandler(b))
	s := httptest.NewServer(mux)
	defer s.Close()
	v := Billing(s.URL, "ai", nil)
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			if _, err := v.Validate(t.Context(), fmt.Sprintf("iog_%064x", i)); !errors.Is(err, ErrInvalidKey) {
				t.Errorf("made up: %v", err)
			}
		})
	}
	wg.Wait()
	if most := b.most.Load(); most > atOnce || most < 2 {
		t.Errorf("%d questions at once", most)
	}
}

package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	billingv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1"
	"github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/billing/v1/billingv1connect"
	commonv1 "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/common/v1"
	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/limit"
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

// forOne lets each key in for one scope alone.
type forOne struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
	scope string
}

func (f forOne) ValidateApiKey(_ context.Context, r *connect.Request[billingv1.ValidateApiKeyRequest]) (*connect.Response[billingv1.ValidateApiKeyResponse], error) {
	id := func(v string) *commonv1.UUID { return &commonv1.UUID{Value: v} }
	return connect.NewResponse(&billingv1.ValidateApiKeyResponse{Valid: r.Msg.GetScope() == f.scope, WorkspaceId: id("ws"), KeyId: id("key"), UserId: id("person")}), nil
}

// What one door has let in and remembers opens no other, and a workspace that is over has no key at any.
func TestCustomers(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle(billingv1connect.NewApiKeyServiceHandler(forOne{scope: "ai"}))
	s := httptest.NewServer(mux)
	defer s.Close()
	var over bool
	closed := func(context.Context, string) (bool, error) { return over, nil }
	settings := NewStaticValidator()
	settings.Add("a key of the settings", Identity{WorkspaceID: "ours", KeyName: "settings:ours/"})
	ai, programs := Customers(settings, s.URL, "ai", nil, closed), Customers(settings, s.URL, "programs", nil, closed)
	key := "iog_" + strings.Repeat("a", 64)
	for range 2 {
		if got, err := ai.Validate(t.Context(), key); err != nil || got.WorkspaceID != "ws" {
			t.Errorf("a key for the AI at the AI: %+v, %v", got, err)
		}
		if got, err := programs.Validate(t.Context(), key); !errors.Is(err, ErrInvalidKey) || got != (Identity{}) {
			t.Errorf("a key for the AI at the programs: %+v, %v", got, err)
		}
	}
	for _, door := range []Validator{ai, programs} {
		if got, err := door.Validate(t.Context(), "a key of the settings"); err != nil || got.WorkspaceID != "ours" {
			t.Errorf("a key of the settings: %+v, %v", got, err)
		}
	}
	over = true
	for _, k := range []string{key, "a key of the settings"} {
		if _, err := ai.Validate(t.Context(), k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("the workspace is over: %v", err)
		}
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

// slow knows one good key and answers it at once. For any other it takes its time.
type slow struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
	good  string
	takes time.Duration
	asked atomic.Int64
}

func (s *slow) ValidateApiKey(ctx context.Context, r *connect.Request[billingv1.ValidateApiKeyRequest]) (*connect.Response[billingv1.ValidateApiKeyResponse], error) {
	s.asked.Add(1)
	if r.Msg.GetApiKey() == s.good {
		return forOne{}.ValidateApiKey(ctx, r)
	}
	select {
	case <-time.After(s.takes):
		return connect.NewResponse(&billingv1.ValidateApiKeyResponse{}), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// inside reaches a server without a network, so that the clock of synctest goes for both ends.
type inside struct{ http.Handler }

func (i inside) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	i.ServeHTTP(w, r)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return w.Result(), nil
}

// Whoever sends made-up keys, from however many addresses, keeps no good one out.
func TestMadeUpKeysKeepNoGoodOneOut(t *testing.T) {
	good := "iog_" + strings.Repeat("a", 64)
	door := func(takes time.Duration) (*slow, Validator) {
		s := &slow{good: good, takes: takes}
		mux := http.NewServeMux()
		mux.Handle(billingv1connect.NewApiKeyServiceHandler(s))
		return s, Billing("http://billing-svc", "", inside{mux})
	}
	from := func(t *testing.T, address string) context.Context {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		r.Header.Set("X-Forwarded-For", address)
		return From(r)
	}
	// comes sends many made-up keys at once from each of the addresses, and returns when all of them wait.
	comes := func(t *testing.T, v Validator, addresses, each int) {
		for i := range addresses * each {
			go func() {
				if id, err := v.Validate(from(t, fmt.Sprintf("203.0.113.%d", i%addresses)), fmt.Sprintf("iog_%064x", i)); err == nil {
					t.Errorf("a made-up key is good: %+v", id)
				}
			}()
		}
		synctest.Wait()
	}

	t.Run("one that was good before waits for nobody", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, v := door(time.Hour)
			me := from(t, "198.51.100.1")
			if _, err := v.Validate(me, good); err != nil {
				t.Fatal(err)
			}
			comes(t, v, 200, 20)
			began := time.Now()
			if _, err := v.Validate(me, good); err != nil || time.Since(began) != 0 {
				t.Errorf("after %v: %v", time.Since(began), err)
			}
		})
	})
	t.Run("a new one gets its turn", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, v := door(20 * time.Millisecond) // 3,000 of them would take 7 seconds
			comes(t, v, 20, 150)
			began := time.Now()
			if _, err := v.Validate(from(t, "198.51.100.1"), good); err != nil {
				t.Errorf("after %v: %v", time.Since(began), err)
			}
			if most := int64(20 * (limit.OfOne + atOnce) * 2); s.asked.Load() > most {
				t.Errorf("billing-svc was asked %d times, want at most %d", s.asked.Load(), most)
			}
		})
	})
	t.Run("a new one from the same address too", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, v := door(20 * time.Millisecond)
			me := from(t, "203.0.113.0")
			for i := range 2 * limit.OfOne {
				if _, err := v.Validate(me, fmt.Sprintf("iog_%064x", i)); !errors.Is(err, ErrInvalidKey) {
					t.Fatalf("wrong key %d hears %v", i+1, err)
				}
			}
			if _, err := v.Validate(me, good); err != nil {
				t.Error(err)
			}
		})
	})
	t.Run("one that has ended is no good one any more", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s, v := door(20 * time.Millisecond)
			me := from(t, "198.51.100.1")
			if _, err := v.Validate(me, good); err != nil {
				t.Fatal(err)
			}
			s.good = "" // it is ended
			if _, err := v.Validate(me, good); !errors.Is(err, ErrInvalidKey) {
				t.Fatal(err)
			}
			if _, known := v.(*billing).good.Load(sha256.Sum256([]byte(good))); known {
				t.Error("it still waits for nobody")
			}
		})
	})
}

// each calls every key valid and says scope of it, as a billing-svc from before the keys for builds does with "".
type each struct {
	billingv1connect.UnimplementedApiKeyServiceHandler
	scope string
}

func (e each) ValidateApiKey(context.Context, *connect.Request[billingv1.ValidateApiKeyRequest]) (*connect.Response[billingv1.ValidateApiKeyResponse], error) {
	id := func(v string) *commonv1.UUID { return &commonv1.UUID{Value: v} }
	return connect.NewResponse(&billingv1.ValidateApiKeyResponse{Valid: true, WorkspaceId: id("ws"), KeyId: id("key"), UserId: id("person"), Scope: e.scope}), nil
}

// A key orders builds only when billing-svc says that it is for builds. From an older one, which cannot say it, no key
// opens this door, and none counts as a wrong one.
func TestAKeyForBuildsIsNamedSo(t *testing.T) {
	for said, good := range map[string]bool{"builds": true, "": false, "ai": false} {
		mux := http.NewServeMux()
		mux.Handle(billingv1connect.NewApiKeyServiceHandler(each{scope: said}))
		s := httptest.NewServer(mux)
		got, err := Billing(s.URL, "builds", nil).Validate(t.Context(), "iog_"+strings.Repeat("a", 64))
		var unsure cannotTell
		if (err == nil) != good || (got.WorkspaceID == "ws") != good || !good && !errors.As(err, &unsure) {
			t.Errorf("billing-svc says %q: %+v, %v", said, got, err)
		}
		if _, err := Billing(s.URL, "ai", nil).Validate(t.Context(), "iog_"+strings.Repeat("a", 64)); err != nil {
			t.Errorf("the door of the AI, billing-svc says %q: %v", said, err)
		}
		s.Close()
	}
}
